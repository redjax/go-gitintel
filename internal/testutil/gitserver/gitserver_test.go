package gitserver

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestServedRepositoryCanBeCloned(t *testing.T) {
	srv := Start(t)
	repo := srv.NewRepo("widgets")
	c1 := repo.Commit("one", map[string]string{"a.txt": "one"})

	dest := filepath.Join(t.TempDir(), "clone")
	run(t, t.TempDir(), "clone", "-q", repo.URL(), dest)

	if got := run(t, dest, "rev-parse", "HEAD"); got != c1 {
		t.Errorf("cloned %s, want %s", got, c1)
	}

	// New commits become visible after a fetch.
	c2 := repo.Commit("two", map[string]string{"a.txt": "two"})
	run(t, dest, "fetch", "-q", "origin")
	if got := run(t, dest, "rev-parse", "origin/main"); got != c2 {
		t.Errorf("origin/main = %s, want %s", got, c2)
	}
}

func TestShallowClonesWork(t *testing.T) {
	srv := Start(t)
	repo := srv.NewRepo("widgets")
	for _, n := range []string{"one", "two", "three"} {
		repo.Commit(n, map[string]string{n + ".txt": n})
	}

	dest := filepath.Join(t.TempDir(), "clone")
	run(t, t.TempDir(), "clone", "-q", "--depth", "1", repo.URL(), dest)

	if got := run(t, dest, "rev-list", "--count", "HEAD"); got != "1" {
		t.Errorf("history depth = %s, want 1", got)
	}
	if got := run(t, dest, "rev-parse", "--is-shallow-repository"); got != "true" {
		t.Errorf("is-shallow-repository = %s", got)
	}
}

func TestRefsAndHeadAreMirrored(t *testing.T) {
	srv := Start(t)
	repo := srv.NewRepo("widgets")
	repo.Commit("one", map[string]string{"a.txt": "one"})

	repo.Git("tag", "v1")
	repo.Git("checkout", "-q", "-b", "dev")
	repo.Commit("dev", map[string]string{"dev.txt": "d"})
	repo.Sync()

	refs := run(t, t.TempDir(), "ls-remote", repo.URL())
	for _, want := range []string{"refs/heads/main", "refs/heads/dev", "refs/tags/v1"} {
		if !strings.Contains(refs, want) {
			t.Errorf("remote is missing %s:\n%s", want, refs)
		}
	}

	// HEAD follows the working repository's current branch.
	symref := run(t, t.TempDir(), "ls-remote", "--symref", repo.URL(), "HEAD")
	if !strings.Contains(symref, "ref: refs/heads/dev") {
		t.Errorf("remote HEAD should point at dev:\n%s", symref)
	}

	// Deleted branches disappear from the remote.
	repo.Git("checkout", "-q", "main")
	repo.Git("branch", "-D", "dev")
	repo.Sync()

	refs = run(t, t.TempDir(), "ls-remote", repo.URL())
	if strings.Contains(refs, "refs/heads/dev") {
		t.Errorf("deleted branch is still served:\n%s", refs)
	}
}

func TestRepositoriesAreIndependent(t *testing.T) {
	srv := Start(t)
	a := srv.NewRepo("a")
	b := srv.NewRepo("b")

	ca := a.Commit("a", map[string]string{"a.txt": "a"})
	cb := b.Commit("b", map[string]string{"b.txt": "b"})

	if ca == cb {
		t.Fatal("fixture produced identical commits")
	}
	if a.URL() == b.URL() {
		t.Fatal("repositories must have distinct URLs")
	}

	refs := run(t, t.TempDir(), "ls-remote", a.URL(), "HEAD")
	if !strings.Contains(refs, ca) || strings.Contains(refs, cb) {
		t.Errorf("repository a serves the wrong history:\n%s", refs)
	}
}
