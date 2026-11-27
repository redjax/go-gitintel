package analysis

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func (e *env) gitleaksOptions(exe string, stdout, stderr *bytes.Buffer) GitleaksOptions {
	return GitleaksOptions{
		WorkspaceRoot: e.root,
		Repository:    e.repo.URL(),
		Ref:           "HEAD",
		Executable:    exe,
		Format:        GitleaksFormatText,
		Stdout:        stdout,
		Stderr:        stderr,
	}
}

func TestRunGitleaksArguments(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t) // one served repository shared by every case

	base := []string{"--no-banner", "--no-color", "--exit-code", "2"}
	args := func(subcommand string, middle ...string) []string {
		out := append([]string{subcommand}, base...)
		out = append(out, middle...)
		return append(out, ".")
	}

	cases := []struct {
		name   string
		mutate func(*GitleaksOptions)
		want   []string // "<report>" stands for the absolute report path
	}{
		{"tree, text", func(*GitleaksOptions) {}, args("dir", "--verbose")},
		{"tree, text, redacted", func(o *GitleaksOptions) { o.Redact = true }, args("dir", "--redact", "--verbose")},
		{"tree, json", func(o *GitleaksOptions) { o.Format = GitleaksFormatJSON },
			args("dir", "--report-format", "json", "--report-path", "<report>")},
		{"tree, sarif", func(o *GitleaksOptions) { o.Format = GitleaksFormatSARIF },
			args("dir", "--report-format", "sarif", "--report-path", "<report>")},
		{"tree, csv", func(o *GitleaksOptions) { o.Format = GitleaksFormatCSV },
			args("dir", "--report-format", "csv", "--report-path", "<report>")},
		{"tree, junit", func(o *GitleaksOptions) { o.Format = GitleaksFormatJUnit },
			args("dir", "--report-format", "junit", "--report-path", "<report>")},
		{"history, text", func(o *GitleaksOptions) { o.History = true }, args("git", "--verbose")},
		{"history, sarif, redacted", func(o *GitleaksOptions) {
			o.History, o.Redact, o.Format = true, true, GitleaksFormatSARIF
		}, args("git", "--redact", "--report-format", "sarif", "--report-path", "<report>")},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exe, log := fakeTool{Name: "gitleaks"}.install(t)
			report := filepath.Join(t.TempDir(), "report.out")

			options := e.gitleaksOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
			tc.mutate(&options)
			if options.Format != GitleaksFormatText {
				options.ReportPath = report
			}

			if _, err := RunGitleaks(ctx, options); err != nil {
				t.Fatal(err)
			}

			want := slices.Clone(tc.want)
			for n := range want {
				if want[n] == "<report>" {
					want[n] = report
				}
			}
			if got := readInvocation(t, log).Args; !slices.Equal(got, want) {
				t.Errorf("args = %v\nwant   %v", got, want)
			}
		})
	}
}

func TestRunGitleaksExitCodes(t *testing.T) {
	e := newEnv(t) // one served repository shared by every case

	cases := []struct {
		name     string
		code     int
		findings bool
		wantErr  string
	}{
		{"no findings", 0, false, ""},
		{"findings are not an error", 2, true, ""},
		{"a failed scan", 1, false, "gitleaks exited with status 1"},
		{"an unexpected code", 7, false, "gitleaks exited with status 7"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exe, _ := fakeTool{Name: "gitleaks", ExitCode: tc.code}.install(t)

			result, err := RunGitleaks(context.Background(), e.gitleaksOptions(exe, &bytes.Buffer{}, &bytes.Buffer{}))

			switch {
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
			case tc.wantErr == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			}

			if result.Findings != tc.findings {
				t.Errorf("Findings = %v, want %v", result.Findings, tc.findings)
			}

			// Documents CURRENT behavior: the commit is still reported when the
			// tool itself fails, which keeps the run record useful.
			if result.Commit != e.head() || result.ToolPath != exe || result.ToolVersion != "v1.2.3" {
				t.Errorf("result = %+v", result)
			}
		})
	}
}

func TestRunGitleaksModes(t *testing.T) {
	ctx := context.Background()
	shallowProbe := `git rev-parse --is-shallow-repository >> "$LOG"`

	t.Run("tree mode scans the shallow checkout and downloads no history", func(t *testing.T) {
		e := newEnv(t)
		exe, log := fakeTool{Name: "gitleaks", Probe: shallowProbe}.install(t)

		result, err := RunGitleaks(ctx, e.gitleaksOptions(exe, &bytes.Buffer{}, &bytes.Buffer{}))
		if err != nil {
			t.Fatal(err)
		}

		inv := readInvocation(t, log)
		if !slices.Equal(inv.Extra, []string{"true"}) {
			t.Errorf("shallow state during the scan = %v, want [true]", inv.Extra)
		}
		if !samePath(t, inv.PWD, result.WorkspacePath) {
			t.Errorf("ran in %s, want %s", inv.PWD, result.WorkspacePath)
		}
		if result.History || result.Commits != 0 {
			t.Errorf("result = %+v", result)
		}
	})

	t.Run("history mode deepens the checkout before scanning", func(t *testing.T) {
		e := newEnv(t)
		exe, log := fakeTool{Name: "gitleaks", Probe: shallowProbe}.install(t)

		options := e.gitleaksOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
		options.History = true

		result, err := RunGitleaks(ctx, options)
		if err != nil {
			t.Fatal(err)
		}

		inv := readInvocation(t, log)
		if inv.Args[0] != "git" {
			t.Errorf("subcommand = %q, want git", inv.Args[0])
		}
		if !slices.Equal(inv.Extra, []string{"false"}) {
			t.Errorf("shallow state during the scan = %v, want [false]", inv.Extra)
		}
		if !result.History || result.Commits != 4 {
			t.Errorf("result = %+v, want History with 4 commits", result)
		}
	})

	t.Run("history of a branch counts that branch", func(t *testing.T) {
		e := newEnv(t)
		e.repo.Git("checkout", "-q", "-b", "dev")
		e.repo.Commit("dev one", map[string]string{"dev1.txt": "1"})
		devTip := e.repo.Commit("dev two", map[string]string{"dev2.txt": "2"})
		e.repo.Git("checkout", "-q", "main")
		e.repo.Sync()

		exe, _ := fakeTool{Name: "gitleaks"}.install(t)

		options := e.gitleaksOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
		options.Ref = "refs/heads/dev"
		options.History = true

		result, err := RunGitleaks(ctx, options)
		if err != nil {
			t.Fatal(err)
		}
		if result.Commit != devTip || result.Commits != 6 {
			t.Errorf("result = %+v, want commit %s with 6 commits", result, devTip)
		}
	})
}

func TestRunGitleaksReports(t *testing.T) {
	ctx := context.Background()

	t.Run("a relative report path is resolved against the caller's directory", func(t *testing.T) {
		e := newEnv(t)
		work := t.TempDir()
		t.Chdir(work)

		exe, log := fakeTool{Name: "gitleaks", ReportContent: `{"ok":true}`, Stdout: "console\n"}.install(t)

		stdout := &bytes.Buffer{}
		options := e.gitleaksOptions(exe, stdout, &bytes.Buffer{})
		options.Format = GitleaksFormatJSON
		options.ReportPath = filepath.Join("reports", "leaks.json")

		result, err := RunGitleaks(ctx, options)
		if err != nil {
			t.Fatal(err)
		}

		report := filepath.Join(work, "reports", "leaks.json")
		if got := readFile(t, report); got != `{"ok":true}` {
			t.Errorf("report = %q", got)
		}

		inv := readInvocation(t, log)
		path := inv.Args[slices.Index(inv.Args, "--report-path")+1]
		if !filepath.IsAbs(path) || !samePath(t, path, report) {
			t.Errorf("the tool received report path %q, want the absolute path of %s", path, report)
		}

		if stdout.String() != "console\n" {
			t.Errorf("console output = %q", stdout.String())
		}
		if exists(filepath.Join(result.WorkspacePath, "reports")) {
			t.Error("the report directory was created inside the checkout")
		}

		info, err := os.Stat(filepath.Join(work, "reports"))
		if err != nil || info.Mode().Perm()&0o077 != 0 {
			t.Errorf("report directory mode = %v err=%v, want owner-only", info.Mode(), err)
		}
	})

	for _, format := range []string{GitleaksFormatJSON, GitleaksFormatSARIF, GitleaksFormatCSV, GitleaksFormatJUnit} {
		t.Run("the "+format+" report is written where asked", func(t *testing.T) {
			e := newEnv(t)
			report := filepath.Join(t.TempDir(), "nested", "dir", "report."+format)
			exe, _ := fakeTool{Name: "gitleaks", ReportContent: "REPORT-" + format}.install(t)

			options := e.gitleaksOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
			options.Format = format
			options.ReportPath = report

			if _, err := RunGitleaks(ctx, options); err != nil {
				t.Fatal(err)
			}
			if got := readFile(t, report); got != "REPORT-"+format {
				t.Errorf("report = %q", got)
			}
		})
	}
}

func TestRunGitleaksRejectsInvalidOptions(t *testing.T) {
	e := newEnv(t)
	exe, log := fakeTool{Name: "gitleaks"}.install(t)

	cases := []struct {
		name    string
		mutate  func(*GitleaksOptions)
		wantErr string
	}{
		{"unknown format", func(o *GitleaksOptions) { o.Format = "yaml" }, "gitleaks format must be text, json, sarif, csv, or junit"},
		{"empty format", func(o *GitleaksOptions) { o.Format = "" }, "gitleaks format must be"},
		{"text with an output path", func(o *GitleaksOptions) { o.ReportPath = "out.txt" }, "an output path requires a report format"},
		{"json without an output path", func(o *GitleaksOptions) { o.Format = GitleaksFormatJSON }, `format "json" requires an output path`},
		{"no writers", func(o *GitleaksOptions) { o.Stdout, o.Stderr = nil, nil }, "output writers are required"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			options := e.gitleaksOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
			tc.mutate(&options)

			_, err := RunGitleaks(context.Background(), options)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
			}
		})
	}

	if exists(log) || exists(e.root) {
		t.Error("invalid options must not run the tool or create a workspace")
	}
}
