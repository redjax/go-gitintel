package analysis

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"ingit.dev/redjax/go-gitintel/internal/services/workspace"
)

func TestRunGit(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	clone := fullClone(t, e.repo.URL())

	t.Run("returns trimmed output", func(t *testing.T) {
		got, err := runGit(ctx, clone, "rev-parse", "HEAD")
		if err != nil || got != e.head() {
			t.Fatalf("got (%q, %v), want (%q, nil)", got, err, e.head())
		}
	})

	t.Run("errors name the command and include git's explanation", func(t *testing.T) {
		_, err := runGit(ctx, t.TempDir(), "rev-parse", "HEAD")
		if err == nil || !strings.Contains(err.Error(), "git rev-parse") ||
			!strings.Contains(err.Error(), "not a git repository") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("credentials in git's output are scrubbed", func(t *testing.T) {
		_, err := runGit(ctx, clone, "fetch", "http://user:s3cret@127.0.0.1:1/x.git")
		if err == nil {
			t.Fatal("fetching from a dead address should fail")
		}
		if strings.Contains(err.Error(), "s3cret") {
			t.Errorf("a credential leaked into the error: %v", err)
		}
	})

	t.Run("a cancelled context returns the context error", func(t *testing.T) {
		cancelled, cancel := context.WithCancel(ctx)
		cancel()

		if _, err := runGit(cancelled, clone, "rev-parse", "HEAD"); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestIsShallow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	if got, err := isShallow(ctx, shallowClone(t, e.repo.URL())); err != nil || !got {
		t.Errorf("shallow clone: got (%v, %v), want (true, nil)", got, err)
	}
	if got, err := isShallow(ctx, fullClone(t, e.repo.URL())); err != nil || got {
		t.Errorf("full clone: got (%v, %v), want (false, nil)", got, err)
	}
	if _, err := isShallow(ctx, t.TempDir()); err == nil {
		t.Error("a directory that is not a repository should fail")
	}
}

func TestEnsureFullHistory(t *testing.T) {
	ctx := context.Background()

	t.Run("deepens a shallow clone of the default branch", func(t *testing.T) {
		e := newEnv(t)
		dir := shallowClone(t, e.repo.URL())

		if shallow, _ := isShallow(ctx, dir); !shallow {
			t.Fatal("fixture should start shallow")
		}

		count, err := ensureFullHistory(ctx, dir, "HEAD")
		if err != nil || count != 4 {
			t.Fatalf("got (%d, %v), want (4, nil)", count, err)
		}
		if shallow, _ := isShallow(ctx, dir); shallow {
			t.Error("the repository is still shallow")
		}
	})

	t.Run("an empty ref means HEAD", func(t *testing.T) {
		e := newEnv(t)

		count, err := ensureFullHistory(ctx, shallowClone(t, e.repo.URL()), "")
		if err != nil || count != 4 {
			t.Fatalf("got (%d, %v), want (4, nil)", count, err)
		}
	})

	t.Run("a complete clone needs no network", func(t *testing.T) {
		e := newEnv(t)
		dir := fullClone(t, e.repo.URL())
		gitIn(t, dir, "remote", "set-url", "origin", "http://127.0.0.1:1/unreachable.git")

		count, err := ensureFullHistory(ctx, dir, "HEAD")
		if err != nil || count != 4 {
			t.Fatalf("got (%d, %v), want (4, nil)", count, err)
		}
	})

	t.Run("a branch ref counts that branch's history", func(t *testing.T) {
		e := newEnv(t)
		e.repo.Git("checkout", "-q", "-b", "dev")
		e.repo.Commit("dev one", map[string]string{"dev1.txt": "1"})
		e.repo.Commit("dev two", map[string]string{"dev2.txt": "2"})
		e.repo.Git("checkout", "-q", "main")
		e.repo.Sync()

		dir := shallowClone(t, e.repo.URL(), "--branch", "dev")

		count, err := ensureFullHistory(ctx, dir, "refs/heads/dev")
		if err != nil || count != 6 {
			t.Fatalf("got (%d, %v), want (6, nil)", count, err)
		}
	})

	t.Run("a tag ref counts history up to the tag", func(t *testing.T) {
		e := newEnv(t)
		e.repo.Git("tag", "v1", e.commits[1])
		e.repo.Sync()

		dir := shallowClone(t, e.repo.URL(), "--branch", "v1")

		count, err := ensureFullHistory(ctx, dir, "refs/tags/v1")
		if err != nil || count != 2 {
			t.Fatalf("got (%d, %v), want (2, nil)", count, err)
		}
	})

	t.Run("an unreachable remote fails without leaking credentials", func(t *testing.T) {
		e := newEnv(t)
		dir := shallowClone(t, e.repo.URL())
		gitIn(t, dir, "remote", "set-url", "origin", "http://user:s3cret@127.0.0.1:1/x.git")

		_, err := ensureFullHistory(ctx, dir, "HEAD")
		if err == nil || !strings.Contains(err.Error(), "git fetch") {
			t.Fatalf("err = %v", err)
		}
		if strings.Contains(err.Error(), "s3cret") {
			t.Errorf("a credential leaked into the error: %v", err)
		}
	})

	t.Run("a ref the remote does not have", func(t *testing.T) {
		e := newEnv(t)

		_, err := ensureFullHistory(ctx, shallowClone(t, e.repo.URL()), "refs/heads/nope")
		if err == nil || !strings.Contains(err.Error(), "git fetch") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("works on a checkout prepared by the workspace service", func(t *testing.T) {
		e := newEnv(t)
		req := checkoutRequest{WorkspaceRoot: e.root, Repository: e.repo.URL(), Ref: "HEAD"}

		err := withCheckout(ctx, req, func(c *workspace.Checkout) error {
			count, err := ensureFullHistory(ctx, c.Path, req.Ref)
			if err != nil {
				return err
			}
			if count != 4 {
				t.Errorf("count = %d, want 4", count)
			}
			if head := gitIn(t, c.Path, "rev-parse", "HEAD"); head != c.Commit {
				t.Errorf("HEAD moved from %s to %s", c.Commit, head)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}

func TestWithIsolatedRepo(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	checkout := fullClone(t, e.repo.URL())
	head := e.head()

	t.Run("exposes the commit through alternates and cleans up", func(t *testing.T) {
		var repoDir string

		err := withIsolatedRepo(ctx, checkout, head, func(dir string) error {
			repoDir = dir

			if got := gitIn(t, dir, "rev-parse", "--is-bare-repository"); got != "true" {
				t.Errorf("is-bare-repository = %q", got)
			}
			if got := gitIn(t, dir, "rev-parse", "refs/heads/main"); got != head {
				t.Errorf("refs/heads/main = %s, want %s", got, head)
			}
			if got := gitIn(t, dir, "rev-list", "--count", "refs/heads/main"); got != "4" {
				t.Errorf("history depth = %s, want 4", got)
			}
			if got := gitIn(t, dir, "cat-file", "-t", e.commits[0]); got != "commit" {
				t.Errorf("the oldest commit is not reachable through alternates: %q", got)
			}

			wantObjects := filepath.Join(gitIn(t, checkout, "rev-parse", "--absolute-git-dir"), "objects") + "\n"
			if got := readFile(t, filepath.Join(dir, "objects", "info", "alternates")); got != wantObjects {
				t.Errorf("alternates = %q, want %q", got, wantObjects)
			}
			if strings.HasPrefix(dir, checkout) {
				t.Error("the temporary repository must not live inside the checkout")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}

		if exists(repoDir) {
			t.Error("the temporary repository was not removed")
		}
		if got := gitIn(t, checkout, "rev-parse", "HEAD"); got != head {
			t.Errorf("the checkout's HEAD changed to %s", got)
		}
		if exists(filepath.Join(checkout, ".git", "objects", "info", "alternates")) {
			t.Error("the checkout itself was modified")
		}
	})

	t.Run("callback errors are returned and the directory is still removed", func(t *testing.T) {
		boom := errors.New("boom")
		var repoDir string

		err := withIsolatedRepo(ctx, checkout, head, func(dir string) error {
			repoDir = dir
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v", err)
		}
		if exists(repoDir) {
			t.Error("the temporary repository was not removed after an error")
		}
	})

	t.Run("a bad commit fails and leaves nothing in the temp directory", func(t *testing.T) {
		tmp := t.TempDir()
		t.Setenv("TMPDIR", tmp)

		called := false
		err := withIsolatedRepo(ctx, checkout, strings.Repeat("a", 40), func(string) error {
			called = true
			return nil
		})
		if err == nil || !strings.Contains(err.Error(), "git update-ref") || called {
			t.Fatalf("err = %v, called = %v", err, called)
		}

		leftovers, _ := filepath.Glob(filepath.Join(tmp, "gitintel-sizer-*"))
		if len(leftovers) != 0 {
			t.Errorf("temporary repositories left behind: %v", leftovers)
		}
	})

	t.Run("a directory that is not a repository", func(t *testing.T) {
		err := withIsolatedRepo(ctx, t.TempDir(), head, func(string) error { return nil })
		if err == nil || !strings.Contains(err.Error(), "git rev-parse") {
			t.Fatalf("err = %v", err)
		}
	})
}
