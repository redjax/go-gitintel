package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// prepareAndRelease creates a cache entry and returns its key and path.
func prepareAndRelease(t *testing.T, s *Service, source, ref string) (key, path string) {
	t.Helper()

	checkout := mustPrepare(t, s, source, ref)
	path = checkout.Path
	closeCheckout(t, checkout)
	return cacheKey(source, ref), path
}

func TestRefreshUpdatesCheckoutAndMetadata(t *testing.T) {
	s, _ := newFileService(t)
	r := newRemote(t)
	r.commit("one", map[string]string{"a.txt": "one"})

	key, path := prepareAndRelease(t, s, r.url(), "HEAD")

	before, err := s.readEntry(key)
	if err != nil {
		t.Fatal(err)
	}

	c2 := r.commit("two", map[string]string{"a.txt": "two"})

	got, err := s.Refresh(context.Background(), key[:8])
	if err != nil {
		t.Fatal(err)
	}

	if got.Commit != c2 || got.Path != path || got.ID != key {
		t.Errorf("details wrong: %+v", got)
	}
	if text := readFile(t, filepath.Join(path, "a.txt")); text != "two" {
		t.Errorf("a.txt = %q", text)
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
		t.Errorf("refreshed_at was not advanced")
	}
}

func TestRefreshFollowsTheEntrysRef(t *testing.T) {
	s, _ := newFileService(t)
	r := newRemote(t)
	r.commit("one", map[string]string{"a.txt": "one"})
	r.git("checkout", "-q", "-b", "dev")
	r.commit("dev one", map[string]string{"dev.txt": "1"})
	r.git("checkout", "-q", "main")

	key, path := prepareAndRelease(t, s, r.url(), "refs/heads/dev")

	r.git("checkout", "-q", "dev")
	devTip := r.commit("dev two", map[string]string{"dev.txt": "2"})
	r.git("checkout", "-q", "main")
	r.commit("main moved on", map[string]string{"a.txt": "main"})

	got, err := s.Refresh(context.Background(), key[:8])
	if err != nil {
		t.Fatal(err)
	}

	if got.Commit != devTip {
		t.Errorf("Commit = %s, want the dev tip %s", got.Commit, devTip)
	}
	if text := readFile(t, filepath.Join(path, "dev.txt")); text != "2" {
		t.Errorf("dev.txt = %q", text)
	}
}

func TestRefreshDiscardsLocalChanges(t *testing.T) {
	s, _ := newFileService(t)
	r := newRemote(t)
	r.commit("one", map[string]string{"a.txt": "original"})

	key, path := prepareAndRelease(t, s, r.url(), "HEAD")

	if err := os.WriteFile(filepath.Join(path, "a.txt"), []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "junk.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Refresh(context.Background(), key[:8]); err != nil {
		t.Fatal(err)
	}

	if text := readFile(t, filepath.Join(path, "a.txt")); text != "original" {
		t.Errorf("a.txt = %q", text)
	}
	if exists(filepath.Join(path, "junk.txt")) {
		t.Error("untracked file survived Refresh")
	}
}

func TestRefreshProblems(t *testing.T) {
	t.Run("unknown workspace", func(t *testing.T) {
		s, _ := newFileService(t)

		_, err := s.Refresh(context.Background(), "ffffffff")
		if err == nil || !strings.Contains(err.Error(), "not found") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("checkout directory is gone", func(t *testing.T) {
		s, _ := newFileService(t)
		r := newRemote(t)
		r.commit("one", map[string]string{"a.txt": "one"})

		key, path := prepareAndRelease(t, s, r.url(), "HEAD")
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}

		_, err := s.Refresh(context.Background(), key[:8])
		if err == nil || !strings.Contains(err.Error(), "inspect cached checkout") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run(".git was replaced by a file", func(t *testing.T) {
		s, _ := newFileService(t)
		r := newRemote(t)
		r.commit("one", map[string]string{"a.txt": "one"})

		key, path := prepareAndRelease(t, s, r.url(), "HEAD")
		if err := os.RemoveAll(filepath.Join(path, ".git")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, ".git"), []byte("gitdir: /elsewhere\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		_, err := s.Refresh(context.Background(), key[:8])
		if err == nil || !strings.Contains(err.Error(), "not a directory") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("upstream ref vanished", func(t *testing.T) {
		s, _ := newFileService(t)
		r := newRemote(t)
		r.commit("one", map[string]string{"a.txt": "one"})
		r.git("checkout", "-q", "-b", "dev")
		dev := r.commit("dev", map[string]string{"dev.txt": "d"})
		r.git("checkout", "-q", "main")

		key, path := prepareAndRelease(t, s, r.url(), "refs/heads/dev")
		r.git("branch", "-D", "dev")

		_, err := s.Refresh(context.Background(), key[:8])
		if err == nil || !strings.Contains(err.Error(), "fetch repository") {
			t.Fatalf("err = %v", err)
		}

		if !exists(filepath.Join(path, "dev.txt")) {
			t.Error("a failed refresh damaged the checkout")
		}
		entry, err := s.readEntry(key)
		if err != nil || entry.Commit != dev {
			t.Errorf("metadata changed after a failed refresh: %+v err=%v", entry, err)
		}
	})
}

func TestRemoveThenPrepareRecreatesTheCache(t *testing.T) {
	s, _ := newFileService(t)
	r := newRemote(t)
	r.commit("one", map[string]string{"a.txt": "one"})

	key, path := prepareAndRelease(t, s, r.url(), "HEAD")

	if err := s.Remove(context.Background(), key[:8]); err != nil {
		t.Fatal(err)
	}
	if exists(path) || exists(s.metadataPath(key)) {
		t.Fatal("Remove left files behind")
	}

	entries, err := s.List(context.Background())
	if err != nil || len(entries) != 0 {
		t.Fatalf("List after Remove: %v err=%v", entries, err)
	}

	again := mustPrepare(t, s, r.url(), "HEAD")
	defer closeCheckout(t, again)

	if again.Path != path || !exists(filepath.Join(path, "a.txt")) {
		t.Errorf("cache was not recreated at %s", path)
	}
	if _, err := s.readEntry(key); err != nil {
		t.Errorf("metadata was not recreated: %v", err)
	}
}
