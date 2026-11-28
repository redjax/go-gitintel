package cmd

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ingit.dev/redjax/go-gitintel/internal/testutil/faketool"
)

func TestTrivyReportOutput(t *testing.T) {
	t.Run("--output writes the report and keeps stdout empty", func(t *testing.T) {
		h := newHarness(t)
		log := h.useTool(faketool.Tool{Name: "trivy", Stdout: `{"SchemaVersion":2}`})

		stdout, _, err := h.run(
			"trivy", h.url(),
			"--format", "json", "--output", filepath.Join("out", "report.json"),
		)
		if err != nil || stdout != "" {
			t.Fatalf("stdout=%q err=%v", stdout, err)
		}

		if got := readFile(t, filepath.Join(h.work, "out", "report.json")); got != `{"SchemaVersion":2}` {
			t.Errorf("report = %q", got)
		}

		// The report path is handled by gitintel, never passed to trivy.
		got := args(t, log)
		for _, arg := range got {
			if strings.HasPrefix(arg, "--output") {
				t.Errorf("trivy was given %q: %v", arg, got)
			}
		}
	})

	t.Run("sarif is accepted", func(t *testing.T) {
		h := newHarness(t)
		log := h.useTool(faketool.Tool{Name: "trivy", Stdout: `{"version":"2.1.0"}`})

		_, _, err := h.run("trivy", h.url(), "--format", "sarif", "--output", "trivy.sarif")
		if err != nil {
			t.Fatal(err)
		}

		got := args(t, log)
		if i := slices.Index(got, "--format"); i < 0 || got[i+1] != "sarif" {
			t.Errorf("args = %v", got)
		}
		if readFile(t, filepath.Join(h.work, "trivy.sarif")) != `{"version":"2.1.0"}` {
			t.Error("the SARIF report was not written")
		}
	})

	t.Run("a failure keeps an existing report and leaves no temporary file", func(t *testing.T) {
		h := newHarness(t)
		h.useTool(faketool.Tool{Name: "trivy", ExitCode: 3, Stdout: "partial"})

		report := filepath.Join(h.work, "report.json")
		if err := os.WriteFile(report, []byte("OLD"), 0o644); err != nil {
			t.Fatal(err)
		}

		_, _, err := h.run("trivy", h.url(), "--format", "json", "--output", "report.json")
		if err == nil || !strings.Contains(err.Error(), "trivy exited with status 3") {
			t.Fatalf("err = %v", err)
		}

		if got := readFile(t, report); got != "OLD" {
			t.Errorf("report = %q, want the previous content", got)
		}

		entries, err := os.ReadDir(h.work)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".trivy-report-") {
				t.Errorf("a temporary file was left behind: %s", entry.Name())
			}
		}
	})

	t.Run("an output path that is a directory is rejected before anything runs", func(t *testing.T) {
		h := newHarness(t)
		log := h.useTool(faketool.Tool{Name: "trivy"})

		_, _, err := h.run("trivy", h.url(), "--output", h.work)
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("err = %v", err)
		}
		if _, statErr := os.Stat(log); statErr == nil {
			t.Error("the tool ran despite an invalid output path")
		}
	})
}
