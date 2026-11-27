package analysis

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Matches credentials embedded in URLs, such as https://user:token@host.
var urlCredentials = regexp.MustCompile(`(://)[^/@\s]+@`)

// runGit runs git in dir and returns trimmed stdout. Stderr is included in
// errors with URL credentials removed.
func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	command := exec.CommandContext(ctx, "git", args...)
	command.Dir = dir
	command.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")

	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr

	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}

		detail := urlCredentials.ReplaceAllString(
			strings.TrimSpace(stderr.String()), "${1}***@",
		)
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, detail)
	}

	return strings.TrimSpace(stdout.String()), nil
}

func isShallow(ctx context.Context, dir string) (bool, error) {
	output, err := runGit(ctx, dir, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return false, err
	}
	return output == "true", nil
}

// ensureFullHistory deepens a shallow checkout to the full history of ref
// and returns the number of commits reachable from HEAD.
func ensureFullHistory(ctx context.Context, dir, ref string) (int, error) {
	if ref == "" {
		ref = "HEAD"
	}

	shallow, err := isShallow(ctx, dir)
	if err != nil {
		return 0, err
	}

	if shallow {
		slog.Info("fetching full history", "ref", ref)

		// Fetching an explicit ref avoids depending on how the cache was cloned.
		if _, err := runGit(ctx, dir, "fetch", "--unshallow", "--quiet", "origin", ref); err != nil {
			return 0, err
		}

		still, err := isShallow(ctx, dir)
		if err != nil {
			return 0, err
		}
		if still {
			return 0, errors.New("repository is still shallow after fetching full history")
		}
	}

	output, err := runGit(ctx, dir, "rev-list", "--count", "HEAD")
	if err != nil {
		return 0, err
	}

	count, err := strconv.Atoi(output)
	if err != nil {
		return 0, fmt.Errorf("parse commit count %q: %w", output, err)
	}

	return count, nil
}

// withIsolatedRepo creates a throwaway bare repository whose only reference
// points at commit, with objects borrowed from the checkout through git
// alternates. The checkout itself is never modified.
func withIsolatedRepo(
	ctx context.Context,
	checkoutDir string,
	commit string,
	fn func(repoDir string) error,
) (err error) {
	gitDir, err := runGit(ctx, checkoutDir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}

	repoDir, err := os.MkdirTemp("", "gitintel-sizer-*")
	if err != nil {
		return fmt.Errorf("create temporary repository: %w", err)
	}

	defer func() {
		if removeErr := os.RemoveAll(repoDir); removeErr != nil {
			err = errors.Join(err, fmt.Errorf("remove temporary repository: %w", removeErr))
		}
	}()

	if _, err := runGit(ctx, repoDir, "init", "--bare", "--quiet"); err != nil {
		return err
	}

	alternates := filepath.Join(repoDir, "objects", "info", "alternates")
	objects := filepath.Join(gitDir, "objects")

	if err := os.WriteFile(alternates, []byte(objects+"\n"), 0o600); err != nil {
		return fmt.Errorf("link checkout objects: %w", err)
	}

	if _, err := runGit(ctx, repoDir, "update-ref", "refs/heads/main", commit); err != nil {
		return err
	}

	return fn(repoDir)
}
