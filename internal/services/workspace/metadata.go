package workspace

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const metadataVersion = 1

type Entry struct {
	Version         int       `json:"version"`
	ID              string    `json:"id"`
	RepositoryLabel string    `json:"repository_label"`
	Ref             string    `json:"ref"`
	Commit          string    `json:"commit"`
	CreatedAt       time.Time `json:"created_at"`
	RefreshedAt     time.Time `json:"refreshed_at"`
}

// Details adds the locally resolved checkout path without persisting it.
type Details struct {
	Entry
	Path string `json:"path"`
}

func validID(id string) bool {
	if len(id) != 64 || id != strings.ToLower(id) {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func (s *Service) metadataPath(id string) string {
	return filepath.Join(s.root, ".metadata", id+".json")
}

func (s *Service) readEntry(id string) (Entry, error) {
	if !validID(id) {
		return Entry{}, errors.New("invalid workspace ID")
	}

	path := s.metadataPath(id)

	info, err := os.Lstat(path)
	if err != nil {
		return Entry{}, fmt.Errorf("inspect workspace metadata: %w", err)
	}
	if !info.Mode().IsRegular() {
		return Entry{}, errors.New("workspace metadata is not a regular file")
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return Entry{}, fmt.Errorf("read workspace metadata: %w", err)
	}

	var entry Entry
	if err := json.Unmarshal(data, &entry); err != nil {
		return Entry{}, fmt.Errorf("decode metadata for %s: %w", id, err)
	}

	if entry.Version != metadataVersion || entry.ID != id {
		return Entry{}, fmt.Errorf(
			"unsupported or inconsistent metadata for workspace %s",
			id,
		)
	}

	if entry.Ref != "HEAD" &&
		!strings.HasPrefix(entry.Ref, "refs/heads/") &&
		!strings.HasPrefix(entry.Ref, "refs/tags/") {
		return Entry{}, fmt.Errorf("invalid ref in workspace metadata for %s", id)
	}

	return entry, nil
}

// writeEntry must be called while holding this workspace's lock.
func (s *Service) writeEntry(entry Entry) (err error) {
	if !validID(entry.ID) {
		return errors.New("invalid workspace ID")
	}

	dir := filepath.Join(s.root, ".metadata")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create metadata directory: %w", err)
	}

	data, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return fmt.Errorf("encode workspace metadata: %w", err)
	}
	data = append(data, '\n')

	file, err := os.CreateTemp(dir, ".entry-")
	if err != nil {
		return fmt.Errorf("create temporary metadata: %w", err)
	}

	tempPath := file.Name()
	defer func() {
		// After a successful rename, this path no longer exists.
		if removeErr := os.Remove(tempPath); removeErr != nil &&
			!errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}()

	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return fmt.Errorf("write workspace metadata: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("sync workspace metadata: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close workspace metadata: %w", err)
	}

	if err := os.Rename(tempPath, s.metadataPath(entry.ID)); err != nil {
		return fmt.Errorf("publish workspace metadata: %w", err)
	}

	return nil
}

// recordPrepared records only a successfully prepared checkout.
// The caller must hold the workspace lock.
func (s *Service) recordPrepared(
	id string,
	source string,
	ref string,
	commit string,
) error {
	entry, err := s.readEntry(id)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}

		entry = Entry{
			Version:   metadataVersion,
			ID:        id,
			CreatedAt: time.Now().UTC(),
		}
	}

	entry.RepositoryLabel = repositoryLabel(source)
	entry.Ref = ref
	entry.Commit = strings.TrimSpace(commit)
	entry.RefreshedAt = time.Now().UTC()

	return s.writeEntry(entry)
}

// repositoryLabel excludes URL userinfo, query strings, and fragments.
// Unknown source formats receive a generic label rather than being exposed.
func repositoryLabel(source string) string {
	label := "repository"

	if parsed, err := url.Parse(source); err == nil &&
		parsed.Scheme != "" && parsed.Host != "" {
		label = parsed.Host + parsed.EscapedPath()
	} else if !strings.Contains(source, "://") {
		// SCP-style: git@host:team/repository.git
		if at := strings.LastIndex(source, "@"); at >= 0 {
			source = source[at+1:]
		}

		if host, path, ok := strings.Cut(source, ":"); ok &&
			host != "" && path != "" &&
			!strings.ContainsAny(host, `/\`) {
			path, _, _ = strings.Cut(path, "?")
			path, _, _ = strings.Cut(path, "#")
			label = host + "/" + path
		}
	}

	// Keep default terminal/table output on one line.
	return strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, label)
}
