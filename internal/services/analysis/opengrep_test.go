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

func (e *env) opengrepOptions(t *testing.T, exe string) (OpengrepOptions, *bytes.Buffer) {
	t.Helper()

	rules := filepath.Join(t.TempDir(), "rules.yaml")
	if err := os.WriteFile(rules, []byte("rules: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout := &bytes.Buffer{}

	return OpengrepOptions{
		WorkspaceRoot: e.root,
		Repository:    e.repo.URL(),
		Ref:           "HEAD",
		Executable:    exe,
		Rules:         []string{rules},
		Format:        OpengrepFormatText,
		Stdout:        stdout,
		Stderr:        &bytes.Buffer{},
	}, stdout
}

func argValue(args []string, prefix string) (string, bool) {
	for _, arg := range args {
		if value, ok := strings.CutPrefix(arg, prefix); ok {
			return value, true
		}
	}
	return "", false
}

func TestRunOpengrepIgnoresTheRepositoryConfigByDefault(t *testing.T) {
	e := newEnv(t)
	exe, log := fakeTool{Name: "opengrep"}.install(t)
	options, _ := e.opengrepOptions(t, exe)

	result, err := RunOpengrep(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}

	inv := readInvocation(t, log)
	if !samePath(t, inv.PWD, result.WorkspacePath) {
		t.Errorf("opengrep ran in %s, want the checkout %s", inv.PWD, result.WorkspacePath)
	}

	if inv.Args[0] != "scan" || inv.Args[len(inv.Args)-1] != "." {
		t.Errorf("args = %v", inv.Args)
	}
	for _, want := range []string{"--error", "--disable-nosem", "--config=" + options.Rules[0]} {
		if !slices.Contains(inv.Args, want) {
			t.Errorf("args = %v, want %s", inv.Args, want)
		}
	}

	name, ok := argValue(inv.Args, "--semgrepignore-filename=")
	if !ok || !strings.HasPrefix(name, ".gitintel-") {
		t.Errorf("the repository's .semgrepignore must be redirected, got %q", name)
	}
}

func TestRunOpengrepCanUseTheRepositoryIgnoreSettings(t *testing.T) {
	e := newEnv(t)
	exe, log := fakeTool{Name: "opengrep"}.install(t)
	options, _ := e.opengrepOptions(t, exe)
	options.UseRepoIgnore = true

	if _, err := RunOpengrep(context.Background(), options); err != nil {
		t.Fatal(err)
	}

	args := readInvocation(t, log).Args
	if slices.Contains(args, "--disable-nosem") {
		t.Errorf("nosem comments should be honored: %v", args)
	}
	if _, ok := argValue(args, "--semgrepignore-filename="); ok {
		t.Errorf("the repository's ignore files should be read: %v", args)
	}
}

func TestRunOpengrepTurnsAnIgnoreFileIntoExcludes(t *testing.T) {
	e := newEnv(t)
	exe, log := fakeTool{Name: "opengrep"}.install(t)
	options, _ := e.opengrepOptions(t, exe)

	options.IgnoreFile = filepath.Join(t.TempDir(), "ignore")
	if err := os.WriteFile(options.IgnoreFile, []byte("# generated\n\ndist/\n*.min.js\n  \n/docs\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := RunOpengrep(context.Background(), options); err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, arg := range readInvocation(t, log).Args {
		if value, ok := strings.CutPrefix(arg, "--exclude="); ok {
			got = append(got, value)
		}
	}
	if want := []string{"dist/", "*.min.js", "/docs"}; !slices.Equal(got, want) {
		t.Errorf("excludes = %v, want %v", got, want)
	}
}

func TestRunOpengrepRejectsBadInputBeforeCloning(t *testing.T) {
	negated := filepath.Join(t.TempDir(), "ignore")
	if err := os.WriteFile(negated, []byte("!keep.go\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		mutate  func(*OpengrepOptions)
		wantErr string
	}{
		{"no rules", func(o *OpengrepOptions) { o.Rules = nil }, "needs rules"},
		{"negated ignore pattern", func(o *OpengrepOptions) { o.IgnoreFile = negated }, "negated"},
		{"missing rules file", func(o *OpengrepOptions) { o.Rules = []string{"definitely-missing.yaml"} }, "definitely-missing"},
		{"plain http rules", func(o *OpengrepOptions) { o.Rules = []string{"http://example.com/r.yaml"} }, "https"},
		{"unknown format", func(o *OpengrepOptions) { o.Format = "xml" }, "format must be"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			options, _ := e.opengrepOptions(t, "opengrep")
			tc.mutate(&options)

			_, err := RunOpengrep(context.Background(), options)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
			}
			if exists(e.root) {
				t.Error("invalid input must not create a workspace")
			}
		})
	}
}

func TestRunOpengrepExitCodes(t *testing.T) {
	t.Run("findings are a result, not a failure", func(t *testing.T) {
		e := newEnv(t)
		exe, _ := fakeTool{Name: "opengrep", ExitCode: 1}.install(t)
		options, _ := e.opengrepOptions(t, exe)

		result, err := RunOpengrep(context.Background(), options)
		if err != nil || !result.Findings {
			t.Fatalf("findings=%v err=%v", result.Findings, err)
		}
	})

	t.Run("an invalid rule is explained", func(t *testing.T) {
		e := newEnv(t)
		exe, _ := fakeTool{Name: "opengrep", ExitCode: 7}.install(t)
		options, _ := e.opengrepOptions(t, exe)

		_, err := RunOpengrep(context.Background(), options)
		if err == nil || !strings.Contains(err.Error(), "status 7") || !strings.Contains(err.Error(), "no valid configuration") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestRunOpengrepFormatsAndReports(t *testing.T) {
	for format, flag := range map[string]string{OpengrepFormatJSON: "--json", OpengrepFormatSARIF: "--sarif"} {
		t.Run(format, func(t *testing.T) {
			e := newEnv(t)
			exe, log := fakeTool{Name: "opengrep", Stdout: `{"results":[]}`}.install(t)
			options, stdout := e.opengrepOptions(t, exe)
			options.Format = format
			options.ReportPath = filepath.Join(t.TempDir(), "nested", "report")

			if _, err := RunOpengrep(context.Background(), options); err != nil {
				t.Fatal(err)
			}

			if !slices.Contains(readInvocation(t, log).Args, flag) {
				t.Errorf("args are missing %s", flag)
			}
			if got := readFile(t, options.ReportPath); got != `{"results":[]}` {
				t.Errorf("report = %q", got)
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout should be empty when exporting, got %q", stdout.String())
			}
		})
	}

	t.Run("a failed run leaves no report", func(t *testing.T) {
		e := newEnv(t)
		exe, _ := fakeTool{Name: "opengrep", ExitCode: 7, Stdout: "partial"}.install(t)
		options, _ := e.opengrepOptions(t, exe)
		options.ReportPath = filepath.Join(t.TempDir(), "report.json")

		if _, err := RunOpengrep(context.Background(), options); err == nil {
			t.Fatal("expected an error")
		}
		if exists(options.ReportPath) {
			t.Error("a failed run must not leave a report behind")
		}
	})
}

func TestRepositoryRulesCannotEscapeTheCheckout(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()

	if err := os.MkdirAll(filepath.Join(root, "rules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Skipf("cannot create symlinks here: %v", err)
	}

	got, err := resolveRepoRules(root, []string{"rules"})
	if err != nil || len(got) != 1 || !samePath(t, got[0], filepath.Join(root, "rules")) {
		t.Fatalf("got %v, err=%v", got, err)
	}

	for _, bad := range []string{"escape", "../elsewhere", "missing", "/etc"} {
		if _, err := resolveRepoRules(root, []string{bad}); err == nil {
			t.Errorf("%q should be rejected", bad)
		}
	}
}

func TestRuleSourceClassification(t *testing.T) {
	for source, remote := range map[string]bool{
		"https://example.com/rules.yaml":   true,
		"git+https://example.com/r.git#v1": true,
		"p/ci":                             true,
		"r/python.lang":                    true,
		"auto":                             true,
		"rules/dir":                        false,
		"./p/local":                        false,
	} {
		if got := isRemoteRuleSource(source); got != remote {
			t.Errorf("isRemoteRuleSource(%q) = %v, want %v", source, got, remote)
		}
	}
}

func TestGitHubWebPagesAreNotRuleSources(t *testing.T) {
	for _, source := range []string{
		"https://github.com/semgrep/semgrep-rules",
		"https://github.com/semgrep/semgrep-rules.git",
		"https://github.com/semgrep/semgrep-rules/blob/develop/rules.yaml",
		"https://github.com/semgrep/semgrep-rules/tree/develop/python",
	} {
		_, err := resolveRuleSources([]string{source})
		if err == nil || !strings.Contains(err.Error(), "git+") {
			t.Errorf("%q: err = %v, want a hint to use git+", source, err)
		}
	}

	for _, source := range []string{
		"git+https://github.com/semgrep/semgrep-rules",
		"https://raw.githubusercontent.com/example/rules/main/rules.yaml",
		"https://example.com/rules.yaml",
		"p/default",
	} {
		if _, err := resolveRuleSources([]string{source}); err != nil {
			t.Errorf("%q should be accepted: %v", source, err)
		}
	}
}
