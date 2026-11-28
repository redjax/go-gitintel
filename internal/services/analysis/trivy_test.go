package analysis

import (
	"context"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var trivyNoRepoConfig = []string{"--config=", "--ignorefile=", "--secret-config="}

func TestNormalizeTrivyOptionsDefaults(t *testing.T) {
	got, err := normalizeTrivyOptions(TrivyOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if got.Format != TrivyFormatTable {
		t.Errorf("format = %q", got.Format)
	}
	if !slices.Equal(got.Scanners, []string{"vuln", "secret", "misconfig"}) {
		t.Errorf("scanners = %v", got.Scanners)
	}
	if len(got.Severity) != 0 {
		t.Errorf("severity = %v", got.Severity)
	}
}

func TestNormalizeTrivyOptionsDoesNotShareDefaults(t *testing.T) {
	first, _ := normalizeTrivyOptions(TrivyOptions{})
	first.Scanners[0] = "changed"

	second, _ := normalizeTrivyOptions(TrivyOptions{})
	if second.Scanners[0] != "vuln" {
		t.Fatalf("defaults were mutated: %v", second.Scanners)
	}
}

func TestNormalizeTrivyOptionsIsIdempotent(t *testing.T) {
	once, err := normalizeTrivyOptions(TrivyOptions{
		Scanners: []string{"VULN"},
		Severity: []string{"high"},
	})
	if err != nil {
		t.Fatal(err)
	}

	twice, err := normalizeTrivyOptions(once)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(once.Scanners, twice.Scanners) ||
		!slices.Equal(once.Severity, twice.Severity) ||
		once.Format != twice.Format {
		t.Fatalf("once = %+v, twice = %+v", once, twice)
	}
}

func TestNormalizeTrivyOptionsCleansLists(t *testing.T) {
	got, err := normalizeTrivyOptions(TrivyOptions{
		Format:   TrivyFormatJSON,
		Scanners: []string{" VULN ", "secret", "vuln", ""},
		Severity: []string{"high", " Critical", "HIGH"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !slices.Equal(got.Scanners, []string{"vuln", "secret"}) {
		t.Errorf("scanners = %v", got.Scanners)
	}
	if !slices.Equal(got.Severity, []string{"HIGH", "CRITICAL"}) {
		t.Errorf("severity = %v", got.Severity)
	}
}

func TestNormalizeTrivyOptionsRejectsInvalidValues(t *testing.T) {
	tests := []struct {
		name string
		opts TrivyOptions
		want string
	}{
		{"format", TrivyOptions{Format: "xml"}, "trivy format must be"},
		{"scanner", TrivyOptions{Scanners: []string{"nope"}}, "unknown trivy scanner"},
		{"severity", TrivyOptions{Severity: []string{"SEVERE"}}, "unknown trivy severity"},
		{
			"config conflict",
			TrivyOptions{ConfigFile: "a.yaml", UseRepoConfig: true},
			"cannot be used together",
		},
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

func TestTrivyArgsIgnoreRepositoryConfigByDefault(t *testing.T) {
	opts, err := normalizeTrivyOptions(TrivyOptions{})
	if err != nil {
		t.Fatal(err)
	}

	want := append([]string{"fs", "--no-progress"}, trivyNoRepoConfig...)
	want = append(want,
		"--format", "table",
		"--scanners", "vuln,secret,misconfig",
		".",
	)

	if got := trivyArgs(opts, "."); !slices.Equal(got, want) {
		t.Fatalf("args = %v, want %v", got, want)
	}
}

func TestTrivyArgsWithSeverityAndJSON(t *testing.T) {
	opts, err := normalizeTrivyOptions(TrivyOptions{
		Format:   TrivyFormatJSON,
		Scanners: []string{"vuln"},
		Severity: []string{"high", "critical"},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := append([]string{"fs", "--no-progress"}, trivyNoRepoConfig...)
	want = append(want,
		"--format", "json",
		"--scanners", "vuln",
		"--severity", "HIGH,CRITICAL",
		".",
	)

	if got := trivyArgs(opts, "."); !slices.Equal(got, want) {
		t.Fatalf("args = %v, want %v", got, want)
	}
}

func TestTrivyArgsConfigModes(t *testing.T) {
	custom, err := normalizeTrivyOptions(TrivyOptions{ConfigFile: "/etc/trivy/team.yaml"})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"fs", "--no-progress", "--config", "/etc/trivy/team.yaml",
		"--ignorefile=", "--secret-config=",
		"--format", "table", "--scanners", "vuln,secret,misconfig", ".",
	}
	if got := trivyArgs(custom, "."); !slices.Equal(got, want) {
		t.Errorf("custom config: args = %v, want %v", got, want)
	}

	repo, err := normalizeTrivyOptions(TrivyOptions{UseRepoConfig: true})
	if err != nil {
		t.Fatal(err)
	}

	want = []string{
		"fs", "--no-progress",
		"--format", "table", "--scanners", "vuln,secret,misconfig", ".",
	}
	if got := trivyArgs(repo, "."); !slices.Equal(got, want) {
		t.Errorf("repo config: args = %v, want %v", got, want)
	}
}

func TestTrivyArgsIgnoreAndSecretFiles(t *testing.T) {
	tail := []string{"--format", "table", "--scanners", "vuln,secret,misconfig", "."}

	cases := []struct {
		name string
		opts TrivyOptions
		want []string
	}{
		{
			"ignore file only",
			TrivyOptions{IgnoreFile: "/etc/trivy/ignore"},
			append([]string{
				"fs", "--no-progress",
				"--config=", "--ignorefile", "/etc/trivy/ignore", "--secret-config=",
			}, tail...),
		},
		{
			"secret config only",
			TrivyOptions{SecretConfig: "/etc/trivy/secret.yaml"},
			append([]string{
				"fs", "--no-progress",
				"--config=", "--ignorefile=", "--secret-config", "/etc/trivy/secret.yaml",
			}, tail...),
		},
		{
			"all three files",
			TrivyOptions{
				ConfigFile:   "/etc/trivy/team.yaml",
				IgnoreFile:   "/etc/trivy/ignore",
				SecretConfig: "/etc/trivy/secret.yaml",
			},
			append([]string{
				"fs", "--no-progress",
				"--config", "/etc/trivy/team.yaml",
				"--ignorefile", "/etc/trivy/ignore",
				"--secret-config", "/etc/trivy/secret.yaml",
			}, tail...),
		},
		{
			"an explicit ignore file wins under repo config",
			TrivyOptions{UseRepoConfig: true, IgnoreFile: "/etc/trivy/ignore"},
			append([]string{
				"fs", "--no-progress", "--ignorefile", "/etc/trivy/ignore",
			}, tail...),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts, err := normalizeTrivyOptions(tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			if got := trivyArgs(opts, "."); !slices.Equal(got, tc.want) {
				t.Errorf("args = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRunTrivyValidatesBeforeDoingAnyWork(t *testing.T) {
	t.Run("output writers are required", func(t *testing.T) {
		_, err := RunTrivy(context.Background(), TrivyOptions{})
		if err == nil || !strings.Contains(err.Error(), "trivy output writers are required") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("an invalid format is rejected", func(t *testing.T) {
		_, err := RunTrivy(context.Background(), TrivyOptions{
			Format: "xml",
			Stdout: io.Discard,
			Stderr: io.Discard,
		})
		if err == nil || !strings.Contains(err.Error(), "trivy format must be") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("a missing config file is rejected", func(t *testing.T) {
		_, err := RunTrivy(context.Background(), TrivyOptions{
			ConfigFile: filepath.Join(t.TempDir(), "missing.yaml"),
			Stdout:     io.Discard,
			Stderr:     io.Discard,
		})
		if err == nil || !strings.Contains(err.Error(), "trivy config file") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("a config directory is rejected", func(t *testing.T) {
		_, err := RunTrivy(context.Background(), TrivyOptions{
			ConfigFile: t.TempDir(),
			Stdout:     io.Discard,
			Stderr:     io.Discard,
		})
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("a cancelled context stops immediately", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := RunTrivy(ctx, TrivyOptions{Stdout: io.Discard, Stderr: io.Discard})
		if err == nil {
			t.Fatal("expected an error")
		}
	})
}

func TestRunTrivyRejectsBadFileOptions(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing")

	cases := []struct {
		name    string
		opts    TrivyOptions
		wantErr string
	}{
		{"missing ignore file", TrivyOptions{IgnoreFile: missing}, "trivy ignore file"},
		{"missing secret config", TrivyOptions{SecretConfig: missing}, "trivy secret config"},
		{"ignore file is a directory", TrivyOptions{IgnoreFile: dir}, "not a regular file"},
		{"secret config is a directory", TrivyOptions{SecretConfig: dir}, "not a regular file"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.opts.Stdout = io.Discard
			tc.opts.Stderr = io.Discard

			_, err := RunTrivy(context.Background(), tc.opts)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
		})
	}
}
