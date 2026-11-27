package analysis

import (
	"bytes"
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func (e *env) osvOptions(exe string, stdout, stderr *bytes.Buffer) OSVScannerOptions {
	return OSVScannerOptions{
		WorkspaceRoot: e.root,
		Repository:    e.repo.URL(),
		Ref:           "HEAD",
		Executable:    exe,
		Format:        OSVFormatTable,
		Stdout:        stdout,
		Stderr:        stderr,
	}
}

func TestRunOSVScannerArguments(t *testing.T) {
	e := newEnv(t) // one served repository shared by every case

	args := func(format string, extra ...string) []string {
		out := []string{"scan", "source", "--recursive", "--no-ignore", "--format", format}
		out = append(out, extra...)
		return append(out, ".")
	}

	cases := []struct {
		name   string
		mutate func(*OSVScannerOptions)
		want   []string
	}{
		{"table", func(*OSVScannerOptions) {}, args("table")},
		{"json", func(o *OSVScannerOptions) { o.Format = OSVFormatJSON }, args("json")},
		{"markdown", func(o *OSVScannerOptions) { o.Format = OSVFormatMarkdown }, args("markdown")},
		{"sarif", func(o *OSVScannerOptions) { o.Format = OSVFormatSARIF }, args("sarif")},
		{"json with all packages", func(o *OSVScannerOptions) { o.Format, o.AllPackages = OSVFormatJSON, true },
			args("json", "--all-packages")},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exe, log := fakeTool{Name: "osv-scanner"}.install(t)

			options := e.osvOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
			tc.mutate(&options)

			if _, err := RunOSVScanner(context.Background(), options); err != nil {
				t.Fatal(err)
			}
			if got := readInvocation(t, log).Args; !slices.Equal(got, tc.want) {
				t.Errorf("args = %v\nwant   %v", got, tc.want)
			}
		})
	}
}

func TestRunOSVScannerExitCodes(t *testing.T) {
	e := newEnv(t) // one served repository shared by every case

	cases := []struct {
		name       string
		code       int
		findings   bool
		noPackages bool
		wantErr    string
	}{
		{"clean", 0, false, false, ""},
		{"vulnerabilities found", 1, true, false, ""},
		{"no supported packages", 128, false, true, ""},
		{"an unexpected code", 5, false, false, "osv-scanner exited with status 5"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exe, _ := fakeTool{Name: "osv-scanner", ExitCode: tc.code}.install(t)

			result, err := RunOSVScanner(context.Background(), e.osvOptions(exe, &bytes.Buffer{}, &bytes.Buffer{}))

			switch {
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
			case tc.wantErr == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			}

			if result.Findings != tc.findings || result.NoPackages != tc.noPackages {
				t.Errorf("Findings=%v NoPackages=%v, want %v and %v",
					result.Findings, result.NoPackages, tc.findings, tc.noPackages)
			}
			if result.Commit != e.head() || result.ToolPath != exe || result.ToolVersion != "v1.2.3" {
				t.Errorf("result = %+v", result)
			}
		})
	}
}

func TestRunOSVScannerScansTheShallowCheckout(t *testing.T) {
	e := newEnv(t)
	exe, log := fakeTool{Name: "osv-scanner", Probe: `git rev-parse --is-shallow-repository >> "$LOG"`}.install(t)

	result, err := RunOSVScanner(context.Background(), e.osvOptions(exe, &bytes.Buffer{}, &bytes.Buffer{}))
	if err != nil {
		t.Fatal(err)
	}

	inv := readInvocation(t, log)
	if !samePath(t, inv.PWD, result.WorkspacePath) {
		t.Errorf("ran in %s, want the checkout %s", inv.PWD, result.WorkspacePath)
	}
	if !slices.Equal(inv.Extra, []string{"true"}) {
		t.Errorf("shallow state = %v; a dependency scan should not download history", inv.Extra)
	}
}

func TestRunOSVScannerReports(t *testing.T) {
	ctx := context.Background()

	t.Run("the report receives the output and the console stays empty", func(t *testing.T) {
		e := newEnv(t)
		work := t.TempDir()
		t.Chdir(work)

		exe, _ := fakeTool{Name: "osv-scanner", Stdout: `{"results":[]}`}.install(t)

		stdout := &bytes.Buffer{}
		options := e.osvOptions(exe, stdout, &bytes.Buffer{})
		options.Format = OSVFormatJSON
		options.ReportPath = filepath.Join("out", "osv.json")

		if _, err := RunOSVScanner(ctx, options); err != nil {
			t.Fatal(err)
		}

		if got := readFile(t, filepath.Join(work, "out", "osv.json")); got != `{"results":[]}` {
			t.Errorf("report = %q", got)
		}
		if stdout.Len() != 0 {
			t.Errorf("console output = %q, want none", stdout.String())
		}
	})

	t.Run("findings keep the report", func(t *testing.T) {
		e := newEnv(t)
		exe, _ := fakeTool{Name: "osv-scanner", ExitCode: 1, Stdout: "VULNERABLE"}.install(t)
		report := filepath.Join(t.TempDir(), "osv.txt")

		options := e.osvOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
		options.ReportPath = report

		result, err := RunOSVScanner(ctx, options)
		if err != nil || !result.Findings {
			t.Fatalf("result = %+v err=%v", result, err)
		}
		if got := readFile(t, report); got != "VULNERABLE" {
			t.Errorf("report = %q", got)
		}
	})

	t.Run("a failing tool leaves no report", func(t *testing.T) {
		e := newEnv(t)
		exe, _ := fakeTool{Name: "osv-scanner", ExitCode: 5, Stdout: "partial"}.install(t)
		report := filepath.Join(t.TempDir(), "osv.txt")

		options := e.osvOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
		options.ReportPath = report

		if _, err := RunOSVScanner(ctx, options); err == nil {
			t.Fatal("expected an error")
		}
		if exists(report) {
			t.Error("a partial report was left behind")
		}
	})

	t.Run("a bad ref leaves no report behind", func(t *testing.T) {
		e := newEnv(t)
		exe, log := fakeTool{Name: "osv-scanner"}.install(t)
		report := filepath.Join(t.TempDir(), "osv.txt")

		options := e.osvOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
		options.Ref = "main"
		options.ReportPath = report

		_, err := RunOSVScanner(ctx, options)
		if err == nil || !strings.Contains(err.Error(), "prepare workspace") {
			t.Fatalf("err = %v", err)
		}
		if exists(report) || exists(log) {
			t.Errorf("report exists=%v, tool ran=%v", exists(report), exists(log))
		}
	})
}

func TestRunOSVScannerRejectsInvalidOptions(t *testing.T) {
	e := newEnv(t)
	exe, log := fakeTool{Name: "osv-scanner"}.install(t)

	cases := []struct {
		name    string
		mutate  func(*OSVScannerOptions)
		wantErr string
	}{
		{"unknown format", func(o *OSVScannerOptions) { o.Format = "xml" }, "osv-scanner format must be"},
		{"empty format", func(o *OSVScannerOptions) { o.Format = "" }, "osv-scanner format must be"},
		{"all packages without json", func(o *OSVScannerOptions) { o.AllPackages = true }, "--all-packages requires --format json"},
		{"no writers", func(o *OSVScannerOptions) { o.Stdout, o.Stderr = nil, nil }, "output writers are required"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			options := e.osvOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
			tc.mutate(&options)

			_, err := RunOSVScanner(context.Background(), options)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
			}
		})
	}

	if exists(log) || exists(e.root) {
		t.Error("invalid options must not run the tool or create a workspace")
	}
}
