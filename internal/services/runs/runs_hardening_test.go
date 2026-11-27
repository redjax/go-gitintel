package runs

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A compile-time check: this only builds once StatusNoPackages is a constant.
const _ = StatusNoPackages

func TestWriteRejectsUnsafeIDs(t *testing.T) {
	root := t.TempDir()
	r := New(filepath.Join(root, "a", "runs"))

	for _, tool := range []string{"x/../../escape", "../escape", "a/b", `a\b`, "with space", "new\nline"} {
		_, err := r.Write(sample(tool, time.Now()))
		if err == nil || !strings.Contains(err.Error(), "invalid run id") {
			t.Errorf("tool %q: err = %v", tool, err)
		}
	}

	// Nothing may be written anywhere under the temporary root, inside the
	// runs directory or outside it.
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			t.Errorf("a file was written: %s", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, tool := range []string{"scc", "gitleaks", "git-sizer", "osv-scanner"} {
		if _, err := r.Write(sample(tool, time.Now())); err != nil {
			t.Errorf("real tool %q was rejected: %v", tool, err)
		}
	}
}

func TestListReturnsAnEmptySliceNotNil(t *testing.T) {
	t.Run("missing directory", func(t *testing.T) {
		got, err := New(filepath.Join(t.TempDir(), "nope")).List(0)
		if err != nil || got == nil || len(got) != 0 {
			t.Errorf("got %#v err=%v, want an empty non-nil slice", got, err)
		}
	})

	t.Run("empty directory", func(t *testing.T) {
		dir := t.TempDir()
		got, err := New(dir).List(0)
		if err != nil || got == nil || len(got) != 0 {
			t.Errorf("got %#v err=%v, want an empty non-nil slice", got, err)
		}
	})

	t.Run("a directory with nothing readable in it", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "bad.json"), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := New(dir).List(0)
		if err != nil || got == nil || len(got) != 0 {
			t.Errorf("got %#v err=%v, want an empty non-nil slice", got, err)
		}
	})
}
