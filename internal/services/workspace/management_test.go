package workspace

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/gofrs/flock"
)

func makeID(prefix string, fill rune) string {
	return prefix + strings.Repeat(string(fill), 64-len(prefix))
}

var (
	idA = makeID("abcdef12", '0') // shares an 8-character prefix with idB
	idB = makeID("abcdef12", '1')
	idC = makeID("12345678", 'c')
)

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// seedEntry writes metadata for id and, optionally, a checkout directory
// containing a file, a nested directory, and a .git directory.
func seedEntry(t *testing.T, s *Service, id string, withCheckout bool) string {
	t.Helper()

	if err := s.writeEntry(validEntry(id)); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(s.root, id)
	if withCheckout {
		if err := os.MkdirAll(filepath.Join(path, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(path, "sub", "dir"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "sub", "dir", "file.txt"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "hello.txt"), []byte("hi"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

// holdLock takes the workspace lock the way another process would.
func holdLock(t *testing.T, s *Service, id string) (release func()) {
	t.Helper()

	lockDir := filepath.Join(s.root, ".locks")
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		t.Fatal(err)
	}

	lock := flock.New(filepath.Join(lockDir, id+".lock"))
	locked, err := lock.TryLock()
	if err != nil || !locked {
		t.Fatalf("could not take lock: locked=%v err=%v", locked, err)
	}

	released := false
	release = func() {
		if !released {
			released = true
			_ = lock.Unlock()
		}
	}
	t.Cleanup(release)
	return release
}

// ---------------------------------------------------------------------------
// List
// ---------------------------------------------------------------------------

func TestListEmpty(t *testing.T) {
	t.Run("no metadata directory", func(t *testing.T) {
		s := newMetadataService(t)

		got, err := s.List(context.Background())
		if err != nil || got == nil || len(got) != 0 {
			t.Fatalf("got %#v err=%v, want an empty non-nil slice", got, err)
		}
	})

	t.Run("empty metadata directory", func(t *testing.T) {
		s := newMetadataService(t)
		if err := os.MkdirAll(filepath.Join(s.root, ".metadata"), 0o700); err != nil {
			t.Fatal(err)
		}

		got, err := s.List(context.Background())
		if err != nil || got == nil || len(got) != 0 {
			t.Fatalf("got %#v err=%v", got, err)
		}
	})
}

func TestListSortsByID(t *testing.T) {
	s := newMetadataService(t)
	for _, id := range []string{idB, idC, idA} {
		seedEntry(t, s, id, false)
	}

	got, err := s.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	want := []string{idC, idA, idB}
	if len(got) != len(want) {
		t.Fatalf("got %d entries, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].ID != want[i] {
			t.Errorf("position %d: got %s, want %s", i, got[i].ID, want[i])
		}
	}
}

func TestListIgnoresNonJSONFiles(t *testing.T) {
	s := newMetadataService(t)
	seedEntry(t, s, idC, false)

	dir := filepath.Join(s.root, ".metadata")
	for _, name := range []string{".entry-123456", "notes.txt", "README"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("junk"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.List(context.Background())
	if err != nil || len(got) != 1 {
		t.Fatalf("got %d entries, err=%v", len(got), err)
	}
}

func TestListShowsEntriesWhoseCheckoutIsMissing(t *testing.T) {
	s := newMetadataService(t)
	seedEntry(t, s, idC, false)

	got, err := s.List(context.Background())
	if err != nil || len(got) != 1 || got[0].ID != idC {
		t.Fatalf("got %+v err=%v; entries without a checkout must stay visible so they can be removed", got, err)
	}
}

func TestListRejectsInvalidFilenames(t *testing.T) {
	for _, name := range []string{"foo.json", strings.ToUpper(testID) + ".json", testID[:63] + ".json"} {
		t.Run(name, func(t *testing.T) {
			s := newMetadataService(t)
			dir := filepath.Join(s.root, ".metadata")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}

			_, err := s.List(context.Background())
			if err == nil || !strings.Contains(err.Error(), "invalid metadata filename") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestListHonorsCancelledContext(t *testing.T) {
	s := newMetadataService(t)
	seedEntry(t, s, idC, false)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := s.List(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

// Documents CURRENT behavior: a single corrupt metadata file makes List, and
// therefore every prefix lookup, fail, and the corrupt entry itself cannot be
// removed through the service. If you make List skip or flag bad entries,
// update this test.
func TestCorruptMetadataBreaksListingAndPrefixLookups(t *testing.T) {
	s := newMetadataService(t)
	seedEntry(t, s, idC, true)
	writeRawMetadata(t, s, idA, "{corrupt")

	ctx := context.Background()

	if _, err := s.List(ctx); err == nil || !strings.Contains(err.Error(), "decode metadata") {
		t.Errorf("List err = %v", err)
	}

	if _, err := s.Get(ctx, idC[:8]); err == nil {
		t.Error("prefix lookup unexpectedly succeeded while another entry is corrupt")
	}

	// A full ID skips the scan, so healthy entries remain reachable.
	if _, err := s.Get(ctx, idC); err != nil {
		t.Errorf("full-ID lookup of a healthy entry failed: %v", err)
	}

	// The corrupt entry cannot be removed through the service.
	if err := s.Remove(ctx, idA); err == nil {
		t.Error("removing a corrupt entry unexpectedly succeeded")
	}
	if !exists(s.metadataPath(idA)) {
		t.Error("corrupt metadata file should still exist")
	}
}

// ---------------------------------------------------------------------------
// resolve / Get
// ---------------------------------------------------------------------------

func TestResolve(t *testing.T) {
	s := newMetadataService(t)
	for _, id := range []string{idA, idB, idC} {
		seedEntry(t, s, id, false)
	}

	const invalid = "lowercase hexadecimal"

	cases := []struct {
		name    string
		prefix  string
		want    string // expected ID on success
		wantErr string
	}{
		{"unique 8-char prefix", idC[:8], idC, ""},
		{"longer unique prefix", idC[:20], idC, ""},
		{"full id", idC, idC, ""},
		{"prefix disambiguated by one more character (a)", "abcdef120", idA, ""},
		{"prefix disambiguated by one more character (b)", "abcdef121", idB, ""},
		{"ambiguous prefix", "abcdef12", "", "ambiguous"},
		{"no match", "ffffffff", "", "workspace not found"},

		{"too short", idC[:7], "", invalid},
		{"empty", "", "", invalid},
		{"uppercase", strings.ToUpper(idA[:8]), "", invalid},
		{"non-hex", "1234567g", "", invalid},
		{"too long", idC + "0", "", invalid},
		{"path traversal", "../../etc", "", invalid},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := s.resolve(context.Background(), tc.prefix)

			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tc.wantErr == "" && got.ID != tc.want:
				t.Fatalf("resolved %s, want %s", got.ID, tc.want)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
			}
		})
	}
}

// Documents CURRENT behavior: a missing full-length ID reports the underlying
// file error, while a missing prefix reports "workspace not found".
func TestResolveMissingFullIDReportsFileError(t *testing.T) {
	s := newMetadataService(t)
	seedEntry(t, s, idC, false)

	_, err := s.resolve(context.Background(), strings.Repeat("e", 64))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v, want it to wrap os.ErrNotExist", err)
	}
}

func TestResolveHonorsCancelledContext(t *testing.T) {
	s := newMetadataService(t)
	seedEntry(t, s, idC, false)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := s.resolve(ctx, idC); !errors.Is(err, context.Canceled) {
		t.Errorf("full id: err = %v", err)
	}
	if _, err := s.resolve(ctx, idC[:8]); !errors.Is(err, context.Canceled) {
		t.Errorf("prefix: err = %v", err)
	}
}

func TestGetReturnsDetailsWithPath(t *testing.T) {
	s := newMetadataService(t)
	seedEntry(t, s, idC, true)

	got, err := s.Get(context.Background(), idC[:12])
	if err != nil {
		t.Fatal(err)
	}

	if got.ID != idC || got.Commit != "abc123" {
		t.Errorf("entry wrong: %+v", got.Entry)
	}
	if want := filepath.Join(s.root, idC); got.Path != want {
		t.Errorf("path = %q, want %q", got.Path, want)
	}
}

// ---------------------------------------------------------------------------
// Remove
// ---------------------------------------------------------------------------

func TestRemoveDeletesCheckoutAndMetadata(t *testing.T) {
	s := newMetadataService(t)
	checkout := seedEntry(t, s, idC, true)

	if err := s.Remove(context.Background(), idC[:8]); err != nil {
		t.Fatal(err)
	}

	if exists(checkout) {
		t.Error("checkout directory still exists")
	}
	if exists(s.metadataPath(idC)) {
		t.Error("metadata file still exists")
	}

	got, err := s.List(context.Background())
	if err != nil || len(got) != 0 {
		t.Errorf("List after removal: %v err=%v", got, err)
	}
}

func TestRemoveLeavesOtherEntriesAlone(t *testing.T) {
	s := newMetadataService(t)
	removed := seedEntry(t, s, idC, true)
	kept := seedEntry(t, s, idA, true)

	if err := s.Remove(context.Background(), idC); err != nil {
		t.Fatal(err)
	}

	if exists(removed) {
		t.Error("target checkout still exists")
	}
	if !exists(kept) || !exists(s.metadataPath(idA)) {
		t.Error("an unrelated entry was damaged")
	}
}

func TestRemoveEntryWhoseCheckoutIsAlreadyGone(t *testing.T) {
	s := newMetadataService(t)
	seedEntry(t, s, idC, false)

	if err := s.Remove(context.Background(), idC); err != nil {
		t.Fatalf("a missing checkout must not block removing its metadata: %v", err)
	}
	if exists(s.metadataPath(idC)) {
		t.Error("metadata file still exists")
	}
}

func TestRemoveTwiceFailsSecondTime(t *testing.T) {
	s := newMetadataService(t)
	seedEntry(t, s, idC, true)

	if err := s.Remove(context.Background(), idC); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove(context.Background(), idC); err == nil {
		t.Fatal("second removal should report that the workspace is gone")
	}
}

func TestRemoveRefusesNonDirectoryCheckout(t *testing.T) {
	s := newMetadataService(t)
	seedEntry(t, s, idC, false)

	path := filepath.Join(s.root, idC)
	if err := os.WriteFile(path, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}

	err := s.Remove(context.Background(), idC)
	if err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("err = %v", err)
	}
	if !exists(path) || !exists(s.metadataPath(idC)) {
		t.Error("nothing should be removed when the checkout path is not a directory")
	}
}

func TestRemoveDoesNotFollowSymlinkedCheckout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on windows")
	}

	s := newMetadataService(t)
	seedEntry(t, s, idC, false)

	outside := t.TempDir()
	precious := filepath.Join(outside, "precious.txt")
	if err := os.WriteFile(precious, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(outside, filepath.Join(s.root, idC)); err != nil {
		t.Fatal(err)
	}

	err := s.Remove(context.Background(), idC)
	if err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("err = %v", err)
	}
	if !exists(precious) {
		t.Fatal("Remove followed a symlink and deleted files outside the workspace root")
	}
	if !exists(s.metadataPath(idC)) {
		t.Error("metadata should be kept when removal is refused")
	}
}

func TestRemoveErrors(t *testing.T) {
	t.Run("ambiguous prefix removes nothing", func(t *testing.T) {
		s := newMetadataService(t)
		a := seedEntry(t, s, idA, true)
		b := seedEntry(t, s, idB, true)

		err := s.Remove(context.Background(), "abcdef12")
		if err == nil || !strings.Contains(err.Error(), "ambiguous") {
			t.Fatalf("err = %v", err)
		}
		if !exists(a) || !exists(b) {
			t.Error("an ambiguous prefix must not remove anything")
		}
	})

	t.Run("unknown prefix", func(t *testing.T) {
		s := newMetadataService(t)
		seedEntry(t, s, idC, true)

		err := s.Remove(context.Background(), "ffffffff")
		if err == nil || !strings.Contains(err.Error(), "not found") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("cancelled context removes nothing", func(t *testing.T) {
		s := newMetadataService(t)
		checkout := seedEntry(t, s, idC, true)

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		if err := s.Remove(ctx, idC); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
		if !exists(checkout) || !exists(s.metadataPath(idC)) {
			t.Error("a cancelled removal must not delete anything")
		}
	})
}

func TestRemoveRespectsWorkspaceLock(t *testing.T) {
	s := newMetadataService(t)
	checkout := seedEntry(t, s, idC, true)

	release := holdLock(t, s, idC)

	err := s.Remove(context.Background(), idC)
	if err == nil || !strings.Contains(err.Error(), "already in use") {
		t.Fatalf("err = %v, want an in-use error", err)
	}
	if !exists(checkout) || !exists(s.metadataPath(idC)) {
		t.Fatal("a locked workspace must not be modified")
	}

	release()

	if err := s.Remove(context.Background(), idC); err != nil {
		t.Fatalf("removal should succeed once the lock is released: %v", err)
	}
}

// A lock on one workspace must not block operations on another.
func TestLocksAreIndependentPerWorkspace(t *testing.T) {
	s := newMetadataService(t)
	seedEntry(t, s, idC, true)
	other := seedEntry(t, s, idA, true)

	holdLock(t, s, idC)

	if err := s.Remove(context.Background(), idA); err != nil {
		t.Fatalf("removing %s was blocked by a lock on a different workspace: %v", idA[:8], err)
	}
	if exists(other) {
		t.Error("unlocked workspace was not removed")
	}
}

// ---------------------------------------------------------------------------
// validateCheckout
// ---------------------------------------------------------------------------

func TestValidateCheckout(t *testing.T) {
	s := &Service{}

	t.Run("valid checkout", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := s.validateCheckout(dir); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("missing checkout", func(t *testing.T) {
		err := s.validateCheckout(filepath.Join(t.TempDir(), "missing"))
		if err == nil || !strings.Contains(err.Error(), "inspect cached checkout") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("missing .git", func(t *testing.T) {
		err := s.validateCheckout(t.TempDir())
		if err == nil || !strings.Contains(err.Error(), "inspect cached checkout") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("checkout is a file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}

		err := s.validateCheckout(path)
		if err == nil || !strings.Contains(err.Error(), "not a directory") {
			t.Fatalf("err = %v", err)
		}
	})

	// A .git *file* redirects git to another directory ("gitdir: ...").
	t.Run(".git is a file", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: /elsewhere\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		err := s.validateCheckout(dir)
		if err == nil || !strings.Contains(err.Error(), "not a directory") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("symlinked checkout", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks need privileges on windows")
		}

		real := t.TempDir()
		if err := os.Mkdir(filepath.Join(real, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}

		if err := s.validateCheckout(link); err == nil {
			t.Fatal("a symlinked checkout must be rejected")
		}
	})

	t.Run("symlinked .git", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks need privileges on windows")
		}

		dir := t.TempDir()
		elsewhere := t.TempDir()
		if err := os.Symlink(elsewhere, filepath.Join(dir, ".git")); err != nil {
			t.Fatal(err)
		}

		if err := s.validateCheckout(dir); err == nil {
			t.Fatal("a symlinked .git must be rejected")
		}
	})
}

func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	os.Exit(m.Run())
}
