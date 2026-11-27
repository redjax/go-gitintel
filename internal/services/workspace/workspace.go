package workspace

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gofrs/flock"
)

var hostAndPath = regexp.MustCompile(`^[A-Za-z0-9.-]+\.[A-Za-z]{2,}/\S+$`)
var urlUserinfo = regexp.MustCompile(`(\w+://)[^/@\s]+@`)

type Service struct {
	root string
	git  string

	// allowFile permits file:// remotes. Tests set it; production never does.
	allowFile bool
}

type Checkout struct {
	Path   string
	Commit string

	lock *flock.Flock
}

func (c *Checkout) Close() error {
	return c.lock.Unlock()
}

func New(root string) (*Service, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("workspace root must not be empty")
	}

	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace root: %w", err)
	}

	git, err := exec.LookPath("git")
	if err != nil {
		return nil, errors.New("git executable was not found in PATH")
	}

	git, err = filepath.Abs(git)
	if err != nil {
		return nil, fmt.Errorf("resolve git executable: %w", err)
	}

	return &Service{
		root: absoluteRoot,
		git:  git,
	}, nil
}

// Prepare returns an exclusively locked checkout.
//
// ref must be HEAD, refs/heads/<branch>, or refs/tags/<tag>.
// HEAD means the remote's default branch, not the cached local HEAD.
func (s *Service) Prepare(
	ctx context.Context,
	source string,
	ref string,
) (_ *Checkout, err error) {
	source = normalizeSource(source)

	if strings.TrimSpace(source) == "" || strings.HasPrefix(source, "-") {
		return nil, errors.New("repository source is empty or invalid")
	}

	if ref != "HEAD" {
		if !strings.HasPrefix(ref, "refs/heads/") &&
			!strings.HasPrefix(ref, "refs/tags/") {
			return nil, errors.New(
				"ref must be HEAD, refs/heads/<branch>, or refs/tags/<tag>",
			)
		}

		if _, err := s.run(ctx, "", "check-ref-format", ref); err != nil {
			return nil, fmt.Errorf("invalid ref: %w", err)
		}
	}

	if err := os.MkdirAll(s.root, 0o700); err != nil {
		return nil, fmt.Errorf("create workspace root: %w", err)
	}

	// Use exact source spelling: SSH aliases and different credentials
	// can intentionally refer to different access contexts.
	sum := sha256.Sum256([]byte(source + "\x00" + ref))
	key := fmt.Sprintf("%x", sum)

	lockDir := filepath.Join(s.root, ".locks")
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		return nil, fmt.Errorf("create lock directory: %w", err)
	}

	lock := flock.New(filepath.Join(lockDir, key+".lock"))

	locked, err := lock.TryLock()
	if err != nil {
		return nil, fmt.Errorf("lock workspace: %w", err)
	}
	if !locked {
		return nil, errors.New("workspace is already in use by another process")
	}

	// Transfer ownership of the lock to Checkout only on success.
	defer func() {
		if err != nil {
			if unlockErr := lock.Unlock(); unlockErr != nil {
				err = errors.Join(
					err,
					fmt.Errorf("unlock workspace: %w", unlockErr),
				)
			}
		}
	}()

	destination := filepath.Join(s.root, key)

	info, statErr := os.Lstat(destination)
	switch {
	case errors.Is(statErr, os.ErrNotExist):
		slog.Info("creating repository cache entry", "cache_key", key)

		if err := s.clone(ctx, source, ref, destination); err != nil {
			return nil, err
		}

	case statErr != nil:
		return nil, fmt.Errorf("inspect workspace: %w", statErr)

	case !info.IsDir():
		return nil, errors.New("workspace path is not a directory")

	default:
		slog.Info("refreshing repository cache entry", "cache_key", key)

		// Reject a missing or redirected .git directory.
		gitInfo, err := os.Lstat(filepath.Join(destination, ".git"))
		if err != nil {
			return nil, fmt.Errorf("inspect cached Git directory: %w", err)
		}
		if !gitInfo.IsDir() {
			return nil, errors.New("cached .git path is not a directory")
		}

		if _, err := s.run(
			ctx,
			destination,
			"remote", "set-url", "origin", source,
		); err != nil {
			return nil, fmt.Errorf("configure cached remote: %w", err)
		}

		if err := s.refresh(ctx, destination, ref); err != nil {
			return nil, err
		}
	}

	commit, err := s.run(ctx, destination, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("resolve checkout commit: %w", err)
	}

	commit = strings.TrimSpace(commit)

	if err := s.recordPrepared(key, source, ref, commit); err != nil {
		return nil, fmt.Errorf("record prepared workspace: %w", err)
	}

	return &Checkout{
		Path:   destination,
		Commit: commit,
		lock:   lock,
	}, nil
}

// Clone a repository with git
func (s *Service) clone(
	ctx context.Context,
	source string,
	ref string,
	destination string,
) (err error) {
	staging, err := os.MkdirTemp(s.root, ".clone-")
	if err != nil {
		return fmt.Errorf("create staging workspace: %w", err)
	}

	defer func() {
		if cleanupErr := os.RemoveAll(staging); cleanupErr != nil {
			err = errors.Join(
				err,
				fmt.Errorf("remove staging workspace: %w", cleanupErr),
			)
		}
	}()

	repo := filepath.Join(staging, "repo")

	if _, err := s.run(
		ctx,
		"",
		"clone",
		"--depth", "1",
		"--no-checkout",
		"--no-recurse-submodules",
		"--",
		source,
		repo,
	); err != nil {
		return fmt.Errorf("clone repository: %w", err)
	}

	if err := s.refresh(ctx, repo, ref); err != nil {
		return err
	}

	if err := os.Rename(repo, destination); err != nil {
		return fmt.Errorf("publish cached checkout: %w", err)
	}

	return nil
}

func (s *Service) refresh(
	ctx context.Context,
	directory string,
	ref string,
) error {
	// Fetch the requested remote ref. This also handles a
	// changed default branch when ref is HEAD.
	if _, err := s.run(
		ctx,
		directory,
		"fetch",
		"--depth", "1",
		"--no-tags",
		"--no-recurse-submodules",
		"origin",
		ref,
	); err != nil {
		return fmt.Errorf("fetch repository: %w", err)
	}

	if _, err := s.run(
		ctx,
		directory,
		"checkout", "--detach", "--force", "FETCH_HEAD",
	); err != nil {
		return fmt.Errorf("check out fetched commit: %w", err)
	}

	if _, err := s.run(
		ctx,
		directory,
		"reset", "--hard", "FETCH_HEAD",
	); err != nil {
		return fmt.Errorf("reset cached checkout: %w", err)
	}

	if _, err := s.run(
		ctx,
		directory,
		"clean", "-ffdx",
	); err != nil {
		return fmt.Errorf("clean cached checkout: %w", err)
	}

	return nil
}

func (s *Service) run(
	ctx context.Context,
	directory string,
	args ...string,
) (string, error) {
	options := []string{
		"-c", "protocol.allow=never",
		"-c", "protocol.https.allow=always",
		"-c", "protocol.http.allow=always",
		"-c", "protocol.ssh.allow=always",
		"-c", "protocol.git.allow=always",
	}

	if s.allowFile {
		options = append(options, "-c", "protocol.file.allow=always")
	}

	command := exec.CommandContext(
		ctx,
		s.git,
		append(options, args...)...,
	)
	command.Dir = directory

	// Inherit the host environment, stdin, and Git/SSH configuration.
	command.Stdin = os.Stdin
	command.WaitDelay = 5 * time.Second

	// Do not expose Git stderr here: it can contain credential-bearing URLs.
	output, err := command.Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}

		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			slog.Debug(
				"git command failed",
				"status", exitErr.ExitCode(),
				"stderr", redact(string(exitErr.Stderr)),
			)

			return "", fmt.Errorf(
				"git exited with status %d (run with --log.level debug for details)",
				exitErr.ExitCode(),
			)
		}

		return "", errors.New("could not execute git")
	}

	return string(output), nil
}

func redact(text string) string {
	text = urlUserinfo.ReplaceAllString(text, "${1}***@")
	text = strings.TrimSpace(text)
	if len(text) > 2000 {
		text = text[:2000] + "…"
	}
	return text
}

// normalizeSource turns "host.tld/owner/repo" into an https URL.
// SCP-style (git@host:path) and URLs with a scheme are left unchanged.
func normalizeSource(source string) string {
	source = strings.TrimSpace(source)
	if hostAndPath.MatchString(source) {
		return "https://" + source
	}
	return source
}
