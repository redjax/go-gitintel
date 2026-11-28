package analysis

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTrivyArgsWithScanOptions(t *testing.T) {
	opts, err := normalizeTrivyOptions(TrivyOptions{
		FailOnFindings: true,
		IgnoreUnfixed:  true,
		IncludeDevDeps: true,
		IgnoreStatus:   []string{"WILL_NOT_FIX", " end_of_life ", "will_not_fix"},
		SkipDirs:       []string{" vendor ", "testdata", "vendor"},
		SkipFiles:      []string{"*.lock"},
		Offline:        true,
		Timeout:        90 * time.Second,
	})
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
		"--timeout", "1m30s",
		"--exit-code", "10",
		".",
	}

	if got := trivyArgs(opts, "."); !slices.Equal(got, want) {
		t.Fatalf("args = %v\nwant   %v", got, want)
	}
}

func TestTrivyArgsOmitUnsetScanOptions(t *testing.T) {
	opts, err := normalizeTrivyOptions(TrivyOptions{})
	if err != nil {
		t.Fatal(err)
	}

	for _, arg := range trivyArgs(opts, ".") {
		switch arg {
		case "--ignore-unfixed", "--include-dev-deps", "--ignore-status",
			"--skip-dirs", "--skip-files", "--skip-db-update",
			"--skip-check-update", "--timeout", "--exit-code":
			t.Errorf("unexpected default argument %q", arg)
		}
	}
}

func TestNormalizeTrivyOptionsRejectsBadScanOptions(t *testing.T) {
	tests := []struct {
		name string
		opts TrivyOptions
		want string
	}{
		{"ignore status", TrivyOptions{IgnoreStatus: []string{"nope"}}, "unknown trivy ignore status"},
		{"negative timeout", TrivyOptions{Timeout: -time.Second}, "timeout must not be negative"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := normalizeTrivyOptions(test.opts)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("got %v, want an error containing %q", err, test.want)
			}
		})
	}
}

func TestNormalizeTrivyOptionsCleansPatterns(t *testing.T) {
	got, err := normalizeTrivyOptions(TrivyOptions{
		SkipDirs:  []string{" a ", "", "b", "a"},
		SkipFiles: []string{"x", " x "},
	})
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(got.SkipDirs, []string{"a", "b"}) {
		t.Errorf("skip dirs = %v", got.SkipDirs)
	}
	if !slices.Equal(got.SkipFiles, []string{"x"}) {
		t.Errorf("skip files = %v", got.SkipFiles)
	}
}
