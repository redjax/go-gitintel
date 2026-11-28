package workspace

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gofrs/flock"
)

// List returns recorded entries without contacting remotes.
// Missing checkout directories remain visible so they can be removed.
func (s *Service) List(ctx context.Context) ([]Entry, error) {
	files, err := os.ReadDir(filepath.Join(s.root, ".metadata"))
	if errors.Is(err, os.ErrNotExist) {
		return []Entry{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list workspace metadata: %w", err)
	}

	entries := make([]Entry, 0, len(files))

	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		if !strings.HasSuffix(file.Name(), ".json") {
			continue
		}

		id := strings.TrimSuffix(file.Name(), ".json")
		if !validID(id) {
			return nil, fmt.Errorf("invalid metadata filename %q", file.Name())
		}

		entry, err := s.readEntry(id)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].ID < entries[j].ID
	})

	return entries, nil
}

func (s *Service) Get(ctx context.Context, prefix string) (Details, error) {
	entry, err := s.resolve(ctx, prefix)
	if err != nil {
		return Details{}, err
	}

	return s.details(entry), nil
}

func (s *Service) Refresh(
	ctx context.Context,
	prefix string,
) (result Details, err error) {
	err = s.withEntry(ctx, prefix, func(entry Entry) error {
		path := filepath.Join(s.root, entry.ID)

		if err := s.validateCheckout(path); err != nil {
			return err
		}

		if entry.Ref != "HEAD" {
			if _, err := s.run(
				ctx, "", "check-ref-format", entry.Ref,
			); err != nil {
				return fmt.Errorf("invalid cached ref: %w", err)
			}
		}

		if err := s.refresh(ctx, path, entry.Ref); err != nil {
			return err
		}

		commit, err := s.run(ctx, path, "rev-parse", "--verify", "HEAD")
		if err != nil {
			return fmt.Errorf("resolve refreshed commit: %w", err)
		}

		entry.Commit = strings.TrimSpace(commit)
		entry.RefreshedAt = time.Now().UTC()

		if err := s.writeEntry(entry); err != nil {
			return err
		}

		result = s.details(entry)
		return nil
	})

	return result, err
}

func (s *Service) Remove(ctx context.Context, prefix string) error {
	return s.withEntry(ctx, prefix, func(entry Entry) error {
		return s.removeEntry(ctx, entry)
	})
}

// removeEntry deletes the checkout and its metadata.
// The caller must hold the workspace lock.
func (s *Service) removeEntry(ctx context.Context, entry Entry) error {
	path := filepath.Join(s.root, entry.ID)

	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		// Allow removal of metadata for an already missing checkout.
	case err != nil:
		return fmt.Errorf("inspect workspace before removal: %w", err)
	case !info.IsDir():
		return errors.New("workspace path is not a directory")
	default:
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := os.RemoveAll(path); err != nil {
			return fmt.Errorf("remove checkout: %w", err)
		}
	}

	if err := os.Remove(s.metadataPath(entry.ID)); err != nil {
		return fmt.Errorf("remove workspace metadata: %w", err)
	}

	return nil
}

func (s *Service) details(entry Entry) Details {
	return Details{
		Entry: entry,
		Path:  filepath.Join(s.root, entry.ID),
	}
}

func (s *Service) resolve(ctx context.Context, prefix string) (Entry, error) {
	// Require at least 8 hexadecimal characters.
	if len(prefix) < 8 || len(prefix) > 64 ||
		strings.Trim(prefix, "0123456789abcdef") != "" {
		return Entry{}, errors.New(
			"workspace ID must contain 8–64 lowercase hexadecimal characters",
		)
	}

	// Decode a complete ID directly without scanning unrelated entries.
	if len(prefix) == 64 {
		if _, err := hex.DecodeString(prefix); err != nil {
			return Entry{}, errors.New("invalid workspace ID")
		}
		if err := ctx.Err(); err != nil {
			return Entry{}, err
		}
		return s.readEntry(prefix)
	}

	entries, err := s.List(ctx)
	if err != nil {
		return Entry{}, err
	}

	var match Entry
	count := 0

	for _, entry := range entries {
		if strings.HasPrefix(entry.ID, prefix) {
			match = entry
			count++
		}
	}

	switch count {
	case 0:
		return Entry{}, errors.New("workspace not found")
	case 1:
		return match, nil
	default:
		return Entry{}, errors.New(
			"workspace ID is ambiguous; provide a longer prefix",
		)
	}
}

// withEntry resolves an ID, acquires the same lock used by Prepare,
// then rereads metadata in case it changed before lock acquisition.
func (s *Service) withEntry(
	ctx context.Context,
	prefix string,
	action func(Entry) error,
) (err error) {
	entry, err := s.resolve(ctx, prefix)
	if err != nil {
		return err
	}

	lockDir := filepath.Join(s.root, ".locks")
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		return fmt.Errorf("create workspace lock directory: %w", err)
	}

	lock := flock.New(filepath.Join(lockDir, entry.ID+".lock"))

	locked, err := lock.TryLock()
	if err != nil {
		return fmt.Errorf("lock workspace: %w", err)
	}
	if !locked {
		return ErrInUse
	}

	defer func() {
		if unlockErr := lock.Unlock(); unlockErr != nil {
			err = errors.Join(
				err,
				fmt.Errorf("unlock workspace: %w", unlockErr),
			)
		}
	}()

	if err := ctx.Err(); err != nil {
		return err
	}

	entry, err = s.readEntry(entry.ID)
	if err != nil {
		return err
	}

	return action(entry)
}

func (s *Service) validateCheckout(path string) error {
	for _, directory := range []string{
		path,
		filepath.Join(path, ".git"),
	} {
		info, err := os.Lstat(directory)
		if err != nil {
			return fmt.Errorf("inspect cached checkout: %w", err)
		}
		if !info.IsDir() {
			return errors.New(
				"cached checkout or .git path is not a directory",
			)
		}
	}
	return nil
}
