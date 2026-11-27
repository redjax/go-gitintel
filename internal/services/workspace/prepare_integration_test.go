package workspace

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func gitIdentity(t *testing.T) {
	t.Helper()

	for key, value := range map[string]string{
		"GIT_AUTHOR_NAME":     "Test Author",
		"GIT_AUTHOR_EMAIL":    "author@example.com",
		"GIT_COMMITTER_NAME":  "Test Committer",
		"GIT_COMMITTER_EMAIL": "committer@example.com",
	} {
		t.Setenv(key, value)
	}
}

// newFileService returns a Service allowed to clone file:// remotes.
func newFileService(t *testing.T) (*Service, string) {
	t.Helper()

	if runtime.GOOS == "windows" {
		t.Skip("integration fixtures use file:// remotes and symlinks")
	}

	s, root := newService(t)
	s.allowFile = true
	gitIdentity(t)
	return s, root
}

func tryGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir

	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			err = fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exitErr.Stderr)))
		}
	}
	return strings.TrimSpace(string(out)), err
}

func gitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()

	out, err := tryGit(dir, args...)
	if err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return out
}

func readFile(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// cacheKey mirrors how Prepare derives the cache directory name. It is
// duplicated on purpose: changing the derivation orphans every existing cache.
func cacheKey(source, ref string) string {
	sum := sha256.Sum256([]byte(source + "\x00" + ref))
	return fmt.Sprintf("%x", sum)
}

// remoteRepo is a local repository used as a remote.
type remoteRepo struct {
	t   *testing.T
	dir string
}

func newRemoteAt(t *testing.T, dir string) *remoteRepo {
	t.Helper()

	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	r := &remoteRepo{t: t, dir: dir}
	r.git("init", "-q")
	r.git("symbolic-ref", "HEAD", "refs/heads/main")
	return r
}

func newRemote(t *testing.T) *remoteRepo {
	t.Helper()
	return newRemoteAt(t, t.TempDir())
}

func (r *remoteRepo) git(args ...string) string {
	r.t.Helper()
	return gitCmd(r.t, r.dir, args...)
}

func (r *remoteRepo) url() string {
	return "file://" + filepath.ToSlash(r.dir)
}

// commit writes files, commits them, and returns the new commit ID.
func (r *remoteRepo) commit(message string, files map[string]string) string {
	r.t.Helper()

	for name, content := range files {
		path := filepath.Join(r.dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}

	r.git("add", "-A")
	r.git("commit", "-q", "--allow-empty", "-m", message)
	return r.git("rev-parse", "HEAD")
}

func mustPrepare(t *testing.T, s *Service, source, ref string) *Checkout {
	t.Helper()

	checkout, err := s.Prepare(context.Background(), source, ref)
	if err != nil {
		t.Fatalf("Prepare(%q, %q): %v", source, ref, err)
	}
	return checkout
}

func closeCheckout(t *testing.T, checkout *Checkout) {
	t.Helper()

	if err := checkout.Close(); err != nil {
		t.Fatal(err)
	}
}

// ---------------------------------------------------------------------------
// Which commit is checked out
// ---------------------------------------------------------------------------

func TestPrepareChecksOutTheRequestedRef(t *testing.T) {
	s, _ := newFileService(t)
	r := newRemote(t)

	c1 := r.commit("one", map[string]string{"a.txt": "one"})
	r.git("tag", "v1")
	c2 := r.commit("two", map[string]string{"a.txt": "two", "b.txt": "b"})
	r.git("checkout", "-q", "-b", "dev")
	c3 := r.commit("dev", map[string]string{"dev.txt": "d"})
	r.git("checkout", "-q", "main")

	cases := []struct {
		name    string
		ref     string
		commit  string
		wantA   string
		present []string
		absent  []string
	}{
		{"default branch via HEAD", "HEAD", c2, "two", []string{"a.txt", "b.txt"}, []string{"dev.txt"}},
		{"explicit main", "refs/heads/main", c2, "two", []string{"a.txt", "b.txt"}, []string{"dev.txt"}},
		{"other branch", "refs/heads/dev", c3, "two", []string{"a.txt", "b.txt", "dev.txt"}, nil},
		{"tag", "refs/tags/v1", c1, "one", []string{"a.txt"}, []string{"b.txt", "dev.txt"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checkout := mustPrepare(t, s, r.url(), tc.ref)
			defer closeCheckout(t, checkout)

			if checkout.Commit != tc.commit {
				t.Errorf("Commit = %s, want %s", checkout.Commit, tc.commit)
			}
			if head := gitCmd(t, checkout.Path, "rev-parse", "HEAD"); head != tc.commit {
				t.Errorf("checked-out HEAD = %s, want %s", head, tc.commit)
			}
			if got := readFile(t, filepath.Join(checkout.Path, "a.txt")); got != tc.wantA {
				t.Errorf("a.txt = %q, want %q", got, tc.wantA)
			}
			for _, name := range tc.present {
				if !exists(filepath.Join(checkout.Path, name)) {
					t.Errorf("%s should exist", name)
				}
			}
			for _, name := range tc.absent {
				if exists(filepath.Join(checkout.Path, name)) {
					t.Errorf("%s should not exist", name)
				}
			}
		})
	}
}

// ---------------------------------------------------------------------------
// What the cache looks like on disk. Later stages depend on these properties:
// history deepening needs a shallow clone with an "origin" remote.
// ---------------------------------------------------------------------------

func TestPrepareCacheLayout(t *testing.T) {
	s, root := newFileService(t)
	r := newRemote(t)

	r.commit("one", map[string]string{"a.txt": "one"})
	r.commit("two", map[string]string{"a.txt": "two"})
	head := r.commit("three", map[string]string{"a.txt": "three", "sub/c.txt": "c"})

	checkout := mustPrepare(t, s, r.url(), "HEAD")
	defer closeCheckout(t, checkout)

	key := cacheKey(r.url(), "HEAD")

	if want := filepath.Join(root, key); checkout.Path != want {
		t.Errorf("Path = %q, want %q", checkout.Path, want)
	}
	if checkout.Commit != head {
		t.Errorf("Commit = %s, want %s", checkout.Commit, head)
	}

	if got := gitCmd(t, checkout.Path, "rev-parse", "--is-shallow-repository"); got != "true" {
		t.Errorf("is-shallow-repository = %q, want true", got)
	}
	if got := gitCmd(t, checkout.Path, "rev-list", "--count", "HEAD"); got != "1" {
		t.Errorf("history depth = %s, want 1", got)
	}
	if _, err := tryGit(checkout.Path, "symbolic-ref", "-q", "HEAD"); err == nil {
		t.Error("HEAD should be detached")
	}
	if got := gitCmd(t, checkout.Path, "remote", "get-url", "origin"); got != r.url() {
		t.Errorf("origin = %q, want %q", got, r.url())
	}
	if got := gitCmd(t, checkout.Path, "status", "--porcelain"); got != "" {
		t.Errorf("working tree is dirty:\n%s", got)
	}

	info, err := os.Lstat(filepath.Join(checkout.Path, ".git"))
	if err != nil || !info.IsDir() {
		t.Errorf(".git must be a real directory: %v", err)
	}
	if got := readFile(t, filepath.Join(checkout.Path, "sub", "c.txt")); got != "c" {
		t.Errorf("sub/c.txt = %q", got)
	}

	entry, err := s.readEntry(key)
	if err != nil {
		t.Fatal(err)
	}
	if entry.Version != metadataVersion || entry.ID != key || entry.Ref != "HEAD" || entry.Commit != head {
		t.Errorf("metadata wrong: %+v", entry)
	}
	if entry.RepositoryLabel != "repository" {
		t.Errorf("a file:// source should get the generic label, got %q", entry.RepositoryLabel)
	}
	if entry.CreatedAt.IsZero() || entry.RefreshedAt.IsZero() {
		t.Errorf("timestamps not set: %+v", entry)
	}
}

func TestPrepareDoesNotCloneSubmodules(t *testing.T) {
	s, _ := newFileService(t)

	sub := newRemote(t)
	sub.commit("lib", map[string]string{"lib.txt": "library"})

	r := newRemote(t)
	r.commit("base", map[string]string{"a.txt": "1"})

	if out, err := tryGit(r.dir, "-c", "protocol.file.allow=always",
		"submodule", "add", sub.url(), "deps/lib"); err != nil {
		t.Skipf("this git cannot add a local submodule: %v\n%s", err, out)
	}
	r.git("commit", "-q", "-m", "add submodule")

	checkout := mustPrepare(t, s, r.url(), "HEAD")
	defer closeCheckout(t, checkout)

	if !exists(filepath.Join(checkout.Path, ".gitmodules")) {
		t.Fatal("fixture is missing .gitmodules")
	}

	entries, err := os.ReadDir(filepath.Join(checkout.Path, "deps", "lib"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("submodule contents were fetched: %d entries", len(entries))
	}
}

// ---------------------------------------------------------------------------
// Locking
// ---------------------------------------------------------------------------

func TestPrepareLockLifecycle(t *testing.T) {
	s, _ := newFileService(t)
	r := newRemote(t)
	r.commit("one", map[string]string{"a.txt": "one"})

	ctx := context.Background()
	key := cacheKey(r.url(), "HEAD")

	first := mustPrepare(t, s, r.url(), "HEAD")

	// The same workspace cannot be prepared twice, and failed attempts
	// must not release the holder's lock.
	for range 2 {
		_, err := s.Prepare(ctx, r.url(), "HEAD")
		if err == nil || !strings.Contains(err.Error(), "already in use") {
			t.Fatalf("err = %v, want an in-use error", err)
		}
	}

	// A different ref is a different workspace and is not blocked.
	other := mustPrepare(t, s, r.url(), "refs/heads/main")
	if other.Path == first.Path {
		t.Fatal("different refs must use different cache directories")
	}

	// Management operations respect the same lock.
	if err := s.Remove(ctx, key[:8]); err == nil || !strings.Contains(err.Error(), "already in use") {
		t.Errorf("Remove err = %v", err)
	}
	if _, err := s.Refresh(ctx, key[:8]); err == nil || !strings.Contains(err.Error(), "already in use") {
		t.Errorf("Refresh err = %v", err)
	}
	if !exists(first.Path) {
		t.Fatal("a locked workspace was removed")
	}

	closeCheckout(t, first)
	closeCheckout(t, other)

	third := mustPrepare(t, s, r.url(), "HEAD")
	closeCheckout(t, third)

	if err := s.Remove(ctx, key[:8]); err != nil {
		t.Fatalf("Remove after Close: %v", err)
	}
	if exists(first.Path) {
		t.Error("checkout still exists after Remove")
	}
}

// ---------------------------------------------------------------------------
// Refreshing an existing cache
// ---------------------------------------------------------------------------

func TestPrepareRefreshesAnExistingCache(t *testing.T) {
	s, _ := newFileService(t)
	r := newRemote(t)
	r.commit("one", map[string]string{"a.txt": "one"})

	key := cacheKey(r.url(), "HEAD")

	first := mustPrepare(t, s, r.url(), "HEAD")
	path := first.Path
	closeCheckout(t, first)

	before, err := s.readEntry(key)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("picks up a new commit", func(t *testing.T) {
		c2 := r.commit("two", map[string]string{"a.txt": "two", "new.txt": "n"})

		checkout := mustPrepare(t, s, r.url(), "HEAD")
		defer closeCheckout(t, checkout)

		if checkout.Path != path || checkout.Commit != c2 {
			t.Fatalf("path=%q commit=%s, want %q %s", checkout.Path, checkout.Commit, path, c2)
		}
		if got := readFile(t, filepath.Join(path, "a.txt")); got != "two" {
			t.Errorf("a.txt = %q", got)
		}
		if !exists(filepath.Join(path, "new.txt")) {
			t.Error("new.txt is missing")
		}

		after, err := s.readEntry(key)
		if err != nil {
			t.Fatal(err)
		}
		if after.Commit != c2 {
			t.Errorf("metadata commit = %s, want %s", after.Commit, c2)
		}
		if !after.CreatedAt.Equal(before.CreatedAt) {
			t.Errorf("created_at changed: %v -> %v", before.CreatedAt, after.CreatedAt)
		}
		if !after.RefreshedAt.After(before.RefreshedAt) {
			t.Errorf("refreshed_at was not advanced: %v -> %v", before.RefreshedAt, after.RefreshedAt)
		}
	})

	t.Run("follows a rewritten history", func(t *testing.T) {
		old := r.git("rev-parse", "HEAD")
		r.git("commit", "-q", "--amend", "-m", "rewritten")
		rewritten := r.git("rev-parse", "HEAD")
		if rewritten == old {
			t.Fatal("fixture did not rewrite history")
		}

		checkout := mustPrepare(t, s, r.url(), "HEAD")
		defer closeCheckout(t, checkout)

		if checkout.Commit != rewritten {
			t.Errorf("Commit = %s, want %s", checkout.Commit, rewritten)
		}
	})

	t.Run("follows a changed default branch", func(t *testing.T) {
		r.git("checkout", "-q", "-b", "other")
		c := r.commit("other", map[string]string{"other.txt": "o"})

		checkout := mustPrepare(t, s, r.url(), "HEAD")
		defer closeCheckout(t, checkout)

		if checkout.Commit != c {
			t.Errorf("Commit = %s, want the new default branch tip %s", checkout.Commit, c)
		}
		if !exists(filepath.Join(path, "other.txt")) {
			t.Error("other.txt is missing")
		}
	})
}

func TestPrepareDiscardsEverythingLocal(t *testing.T) {
	s, _ := newFileService(t)
	r := newRemote(t)
	r.commit("base", map[string]string{
		".gitignore": "ignored.log\n",
		"a.txt":      "original",
		"b.txt":      "keep me",
	})

	first := mustPrepare(t, s, r.url(), "HEAD")
	path := first.Path
	closeCheckout(t, first)

	// Tamper in every way a scanner or a user could.
	if err := os.WriteFile(filepath.Join(path, "a.txt"), []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(path, "b.txt")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"junk.txt", "ignored.log"} {
		if err := os.WriteFile(filepath.Join(path, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	nested := filepath.Join(path, "nested")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, nested, "init", "-q")

	checkout := mustPrepare(t, s, r.url(), "HEAD")
	defer closeCheckout(t, checkout)

	if got := readFile(t, filepath.Join(path, "a.txt")); got != "original" {
		t.Errorf("a.txt = %q, tracked changes must be reverted", got)
	}
	if got := readFile(t, filepath.Join(path, "b.txt")); got != "keep me" {
		t.Errorf("b.txt = %q, deleted files must be restored", got)
	}
	for _, name := range []string{"junk.txt", "ignored.log", "nested"} {
		if exists(filepath.Join(path, name)) {
			t.Errorf("%s survived the refresh", name)
		}
	}
	if got := gitCmd(t, path, "status", "--porcelain", "--ignored"); got != "" {
		t.Errorf("checkout is not clean:\n%s", got)
	}
}

// ---------------------------------------------------------------------------
// Failure handling
// ---------------------------------------------------------------------------

func TestPrepareFailureLeavesNothingBehind(t *testing.T) {
	t.Run("remote does not exist yet", func(t *testing.T) {
		s, root := newFileService(t)

		later := filepath.Join(t.TempDir(), "later")
		source := "file://" + filepath.ToSlash(later)

		_, err := s.Prepare(context.Background(), source, "HEAD")
		if err == nil || !strings.Contains(err.Error(), "clone repository") {
			t.Fatalf("err = %v", err)
		}
		assertNoCacheState(t, root)

		// The same workspace must be usable once the remote appears,
		// proving the lock was released and no partial state remained.
		r := newRemoteAt(t, later)
		head := r.commit("one", map[string]string{"a.txt": "one"})

		checkout := mustPrepare(t, s, source, "HEAD")
		defer closeCheckout(t, checkout)
		if checkout.Commit != head {
			t.Errorf("Commit = %s, want %s", checkout.Commit, head)
		}
	})

	t.Run("requested ref does not exist", func(t *testing.T) {
		s, root := newFileService(t)
		r := newRemote(t)
		r.commit("one", map[string]string{"a.txt": "one"})

		_, err := s.Prepare(context.Background(), r.url(), "refs/heads/nope")
		if err == nil || !strings.Contains(err.Error(), "fetch repository") {
			t.Fatalf("err = %v", err)
		}
		assertNoCacheState(t, root)
	})
}

func TestPrepareFailedRefreshKeepsTheExistingCache(t *testing.T) {
	s, _ := newFileService(t)
	r := newRemote(t)
	r.commit("one", map[string]string{"a.txt": "one"})
	r.git("checkout", "-q", "-b", "dev")
	dev := r.commit("dev", map[string]string{"dev.txt": "d"})
	r.git("checkout", "-q", "main")

	key := cacheKey(r.url(), "refs/heads/dev")

	first := mustPrepare(t, s, r.url(), "refs/heads/dev")
	path := first.Path
	closeCheckout(t, first)

	// The branch disappears upstream.
	r.git("branch", "-D", "dev")

	_, err := s.Prepare(context.Background(), r.url(), "refs/heads/dev")
	if err == nil || !strings.Contains(err.Error(), "fetch repository") {
		t.Fatalf("err = %v", err)
	}

	if !exists(filepath.Join(path, "dev.txt")) {
		t.Error("a failed refresh damaged the existing checkout")
	}
	entry, err := s.readEntry(key)
	if err != nil || entry.Commit != dev {
		t.Errorf("metadata changed after a failed refresh: %+v err=%v", entry, err)
	}

	// The lock was released, so the stale cache can still be removed.
	if err := s.Remove(context.Background(), key[:8]); err != nil {
		t.Errorf("Remove after failed refresh: %v", err)
	}
}

func TestPrepareRejectsTamperedCaches(t *testing.T) {
	setup := func(t *testing.T) (*Service, *remoteRepo, string) {
		t.Helper()

		s, _ := newFileService(t)
		r := newRemote(t)
		r.commit("one", map[string]string{"a.txt": "one"})

		first := mustPrepare(t, s, r.url(), "HEAD")
		path := first.Path
		closeCheckout(t, first)
		return s, r, path
	}

	t.Run(".git replaced by a file", func(t *testing.T) {
		s, r, path := setup(t)

		if err := os.RemoveAll(filepath.Join(path, ".git")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, ".git"), []byte("gitdir: /elsewhere\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		_, err := s.Prepare(context.Background(), r.url(), "HEAD")
		if err == nil || !strings.Contains(err.Error(), "not a directory") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run(".git missing", func(t *testing.T) {
		s, r, path := setup(t)

		if err := os.RemoveAll(filepath.Join(path, ".git")); err != nil {
			t.Fatal(err)
		}

		_, err := s.Prepare(context.Background(), r.url(), "HEAD")
		if err == nil || !strings.Contains(err.Error(), "cached Git directory") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("cache path replaced by a file", func(t *testing.T) {
		s, r, path := setup(t)

		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}

		_, err := s.Prepare(context.Background(), r.url(), "HEAD")
		if err == nil || !strings.Contains(err.Error(), "not a directory") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("cache path replaced by a symlink", func(t *testing.T) {
		s, r, path := setup(t)

		outside := t.TempDir()
		marker := filepath.Join(outside, "marker.txt")
		if err := os.WriteFile(marker, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}

		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, path); err != nil {
			t.Fatal(err)
		}

		_, err := s.Prepare(context.Background(), r.url(), "HEAD")
		if err == nil || !strings.Contains(err.Error(), "not a directory") {
			t.Fatalf("err = %v", err)
		}
		if got := readFile(t, marker); got != "keep" {
			t.Errorf("a file outside the workspace root was modified: %q", got)
		}
	})
}

// ---------------------------------------------------------------------------
// Cache identity
// ---------------------------------------------------------------------------

func TestPrepareCacheIdentity(t *testing.T) {
	s, _ := newFileService(t)
	r := newRemote(t)
	r.commit("one", map[string]string{"a.txt": "one"})
	r.git("checkout", "-q", "-b", "dev")
	r.commit("dev", map[string]string{"dev.txt": "d"})
	r.git("checkout", "-q", "main")

	a := mustPrepare(t, s, r.url(), "refs/heads/main")
	defer closeCheckout(t, a)
	b := mustPrepare(t, s, r.url(), "refs/heads/dev")
	defer closeCheckout(t, b)
	// Different spelling of the same remote is a different cache entry by design.
	c := mustPrepare(t, s, r.url()+"/", "refs/heads/main")
	defer closeCheckout(t, c)

	paths := map[string]bool{a.Path: true, b.Path: true, c.Path: true}
	if len(paths) != 3 {
		t.Errorf("expected three distinct cache directories, got %v", paths)
	}
}
