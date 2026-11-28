package cmd

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ingit.dev/redjax/go-gitintel/internal/testutil/faketool"
)

func TestTrivyScanOptions(t *testing.T) {
	t.Run("every option is passed through", func(t *testing.T) {
		h := newHarness(t)
		log := h.useTool(faketool.Tool{Name: "trivy"})

		_, _, err := h.run(
			"trivy", h.url(),
			"--ignore-unfixed",
			"--include-dev-deps",
			"--ignore-status", "will_not_fix,end_of_life",
			"--skip-dirs", "vendor",
			"--skip-dirs", "testdata",
			"--skip-files", "*.lock",
			"--offline",
			"--timeout", "10m",
			"--fail-on-findings",
		)
		if err != nil {
			t.Fatal(err)
		}

		want := []string{
			"fs", "--no-progress",
			"--config=", "--ignorefile=", "--secret-config=",
			"--format", "table",
			"--scanners", "vuln,secret,misconfig",
			"--ignore-unfixed",
			"--include-dev-deps",
			"--ignore-status", "will_not_fix,end_of_life",
			"--skip-dirs", "vendor",
			"--skip-dirs", "testdata",
			"--skip-files", "*.lock",
			"--skip-db-update", "--skip-check-update",
			"--timeout", "10m0s",
			"--exit-code", "10",
			".",
		}
		if got := args(t, log); !slices.Equal(got, want) {
			t.Errorf("args = %v\nwant   %v", got, want)
		}
	})

	t.Run("invalid values are rejected before anything runs", func(t *testing.T) {
		for _, tc := range []struct {
			args    []string
			wantErr string
		}{
			{[]string{"--ignore-status", "nope"}, "unknown trivy ignore status"},
			{[]string{"--timeout=-1s"}, "timeout must not be negative"},
		} {
			h := newHarness(t)
			log := h.useTool(faketool.Tool{Name: "trivy"})

			_, _, err := h.run(append([]string{"trivy", h.url()}, tc.args...)...)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("%v: err = %v, want %q", tc.args, err, tc.wantErr)
			}
			if _, statErr := os.Stat(log); statErr == nil {
				t.Errorf("%v: the tool ran despite invalid options", tc.args)
			}
		}
	})
}

func TestTrivyFailOnFindings(t *testing.T) {
	t.Run("findings fail the command and the output is still printed", func(t *testing.T) {
		h := newHarness(t)
		h.useTool(faketool.Tool{Name: "trivy", ExitCode: 10, Stdout: "FINDINGS\n"})

		stdout, _, err := h.run("trivy", h.url(), "--fail-on-findings")
		if err == nil || !strings.Contains(err.Error(), "trivy reported findings") {
			t.Fatalf("err = %v", err)
		}
		if stdout != "FINDINGS\n" {
			t.Errorf("stdout = %q", stdout)
		}
	})

	t.Run("without the flag the findings code is an ordinary failure", func(t *testing.T) {
		h := newHarness(t)
		h.useTool(faketool.Tool{Name: "trivy", ExitCode: 10})

		_, _, err := h.run("trivy", h.url(), "--fail-on-findings=false")
		if err == nil || !strings.Contains(err.Error(), "trivy exited with status 10") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("a real trivy error is not reported as findings", func(t *testing.T) {
		h := newHarness(t)
		h.useTool(faketool.Tool{Name: "trivy", ExitCode: 1})

		_, _, err := h.run("trivy", h.url(), "--fail-on-findings")
		if err == nil || !strings.Contains(err.Error(), "trivy exited with status 1") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("the report is still written when there are findings", func(t *testing.T) {
		h := newHarness(t)
		h.useTool(faketool.Tool{Name: "trivy", ExitCode: 10, Stdout: `{"Results":[1]}`})

		_, _, err := h.run(
			"trivy", h.url(),
			"--fail-on-findings", "--format", "json", "--output", "report.json",
		)
		if err == nil || !strings.Contains(err.Error(), "trivy reported findings") {
			t.Fatalf("err = %v", err)
		}

		if got := readFile(t, filepath.Join(h.work, "report.json")); got != `{"Results":[1]}` {
			t.Errorf("report = %q", got)
		}
	})
}
