package analysis

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func dirNames(t *testing.T, dir string) []string {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestWriteTrivyReport(t *testing.T) {
	t.Run("publishes the report, creates directories, and leaves nothing else", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "nested", "reports")
		path := filepath.Join(dir, "report.json")

		err := writeTrivyReport(path, func(w io.Writer) error {
			_, err := io.WriteString(w, `{"ok":true}`)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}

		data, err := os.ReadFile(path)
		if err != nil || string(data) != `{"ok":true}` {
			t.Fatalf("report = %q err=%v", data, err)
		}
		if got := dirNames(t, dir); !slices.Equal(got, []string{"report.json"}) {
			t.Errorf("directory contents = %v", got)
		}
	})

	t.Run("a failed run keeps an existing report and leaves no temporary file", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "report.json")
		if err := os.WriteFile(path, []byte("OLD"), 0o644); err != nil {
			t.Fatal(err)
		}

		boom := errors.New("boom")
		err := writeTrivyReport(path, func(w io.Writer) error {
			_, _ = io.WriteString(w, "partial")
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v, want %v", err, boom)
		}

		data, readErr := os.ReadFile(path)
		if readErr != nil || string(data) != "OLD" {
			t.Fatalf("report = %q err=%v, want the old content", data, readErr)
		}
		if got := dirNames(t, dir); !slices.Equal(got, []string{"report.json"}) {
			t.Errorf("directory contents = %v", got)
		}
	})

	t.Run("a failed first run leaves the directory empty", func(t *testing.T) {
		dir := t.TempDir()

		err := writeTrivyReport(filepath.Join(dir, "report.json"), func(io.Writer) error {
			return errors.New("boom")
		})
		if err == nil {
			t.Fatal("expected an error")
		}
		if got := dirNames(t, dir); len(got) != 0 {
			t.Errorf("directory contents = %v", got)
		}
	})
}

func TestTrivyFormatsAndOutput(t *testing.T) {
	t.Run("sarif is accepted", func(t *testing.T) {
		opts, err := normalizeTrivyOptions(TrivyOptions{Format: TrivyFormatSARIF})
		if err != nil {
			t.Fatal(err)
		}

		got := trivyArgs(opts, ".")
		i := slices.Index(got, "--format")
		if i < 0 || got[i+1] != "sarif" {
			t.Errorf("args = %v", got)
		}
	})

	t.Run("the output path is never passed to trivy", func(t *testing.T) {
		opts, err := normalizeTrivyOptions(TrivyOptions{Output: "/tmp/report.json"})
		if err != nil {
			t.Fatal(err)
		}

		for _, arg := range trivyArgs(opts, ".") {
			if strings.HasPrefix(arg, "--output") || arg == "-o" || strings.Contains(arg, "/tmp/report.json") {
				t.Fatalf("args leak the output option: %v", trivyArgs(opts, "."))
			}
		}
	})

	t.Run("an output path that is a directory is rejected", func(t *testing.T) {
		_, err := RunTrivy(context.Background(), TrivyOptions{
			Output: t.TempDir(),
			Stdout: io.Discard,
			Stderr: io.Discard,
		})
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("err = %v", err)
		}
	})
}
