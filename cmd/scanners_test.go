package cmd

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ingit.dev/redjax/go-gitintel/internal/services/runs"
	"ingit.dev/redjax/go-gitintel/internal/testutil/faketool"
)

func args(t *testing.T, log string) []string {
	t.Helper()
	return faketool.ReadInvocation(t, log).Args
}

// ---------------------------------------------------------------------------
// clone
// ---------------------------------------------------------------------------

func TestCloneCommand(t *testing.T) {
	t.Run("prints only the checkout path on stdout", func(t *testing.T) {
		h := newHarness(t)

		stdout, stderr, err := h.run("clone", h.url())
		if err != nil {
			t.Fatal(err)
		}

		path := strings.TrimSpace(stdout)
		if strings.Contains(path, "\n") || !strings.HasPrefix(path, h.ws) {
			t.Fatalf("stdout = %q, want a single path under %s", stdout, h.ws)
		}
		if _, err := os.Stat(filepath.Join(path, "three.txt")); err != nil {
			t.Errorf("the checkout is missing files: %v", err)
		}
		if !strings.Contains(stderr, "repository ready") {
			t.Errorf("progress messages belong on stderr:\n%s", stderr)
		}
	})

	t.Run("the same repository and ref reuse one checkout and pick up new commits", func(t *testing.T) {
		h := newHarness(t)

		first, _, err := h.run("clone", h.url())
		if err != nil {
			t.Fatal(err)
		}

		h.repo.Commit("four", map[string]string{"four.txt": "4"})

		second, _, err := h.run("clone", h.url())
		if err != nil || second != first {
			t.Fatalf("second = %q err=%v, want %q", second, err, first)
		}
		if _, err := os.Stat(filepath.Join(strings.TrimSpace(second), "four.txt")); err != nil {
			t.Errorf("the refresh did not pick up the new commit: %v", err)
		}
	})

	t.Run("each ref gets its own checkout", func(t *testing.T) {
		h := newHarness(t)
		h.repo.Git("checkout", "-q", "-b", "dev")
		h.repo.Commit("dev", map[string]string{"dev.txt": "d"})
		h.repo.Git("checkout", "-q", "main")
		h.repo.Sync()

		main, _, err := h.run("clone", h.url())
		if err != nil {
			t.Fatal(err)
		}
		dev, _, err := h.run("clone", h.url(), "--ref", "refs/heads/dev")
		if err != nil || dev == main {
			t.Fatalf("dev = %q main = %q err=%v", dev, main, err)
		}
		if _, err := os.Stat(filepath.Join(strings.TrimSpace(dev), "dev.txt")); err != nil {
			t.Errorf("the dev checkout is missing dev.txt: %v", err)
		}
	})

	t.Run("a bad ref is reported", func(t *testing.T) {
		h := newHarness(t)

		stdout, _, err := h.run("clone", h.url(), "--ref", "main")
		if err == nil || !strings.Contains(err.Error(), "ref must be") || stdout != "" {
			t.Fatalf("stdout=%q err=%v", stdout, err)
		}
	})
}

// ---------------------------------------------------------------------------
// scc
// ---------------------------------------------------------------------------

func TestSCCCommand(t *testing.T) {
	t.Run("runs scc and prints its output", func(t *testing.T) {
		h := newHarness(t)
		log := h.useTool(faketool.Tool{Name: "scc", Stdout: "SCC OUTPUT\n"})

		stdout, stderr, err := h.run("scc", h.url())
		if err != nil {
			t.Fatal(err)
		}

		if stdout != "SCC OUTPUT\n" {
			t.Errorf("stdout = %q", stdout)
		}
		if !strings.Contains(stderr, "running scc") {
			t.Errorf("stderr = %q", stderr)
		}
		if got := args(t, log); !slices.Equal(got, []string{"--format", "tabular", "."}) {
			t.Errorf("args = %v", got)
		}
	})

	t.Run("the format flag is passed through", func(t *testing.T) {
		h := newHarness(t)
		log := h.useTool(faketool.Tool{Name: "scc", Stdout: "{}"})

		if _, _, err := h.run("scc", h.url(), "--format", "json"); err != nil {
			t.Fatal(err)
		}
		if got := args(t, log); !slices.Equal(got, []string{"--format", "json", "."}) {
			t.Errorf("args = %v", got)
		}
	})

	t.Run("an alias works and global flags are accepted after the subcommand", func(t *testing.T) {
		h := newHarness(t)
		h.useTool(faketool.Tool{Name: "scc", Stdout: "ok"})

		stdout, stderr, err := h.run("count-loc", h.url(), "--log.level", "debug")
		if err != nil || stdout != "ok" {
			t.Fatalf("stdout=%q err=%v", stdout, err)
		}
		if !strings.Contains(stderr, "logging initialized") {
			t.Error("--log.level was not applied")
		}
	})

	t.Run("the ref flag selects the commit that is scanned", func(t *testing.T) {
		h := newHarness(t)
		h.repo.Git("checkout", "-q", "-b", "dev")
		devTip := h.repo.Commit("dev", map[string]string{"dev.txt": "d"})
		h.repo.Git("checkout", "-q", "main")
		h.repo.Sync()

		log := h.useTool(faketool.Tool{Name: "scc", Probe: `git rev-parse HEAD >> "$LOG"`})

		if _, _, err := h.run("scc", h.url(), "--ref", "refs/heads/dev"); err != nil {
			t.Fatal(err)
		}
		if got := faketool.ReadInvocation(t, log).Extra; !slices.Equal(got, []string{devTip}) {
			t.Errorf("scanned commit = %v, want %s", got, devTip)
		}
	})

	t.Run("a failing tool is an error", func(t *testing.T) {
		h := newHarness(t)
		h.useTool(faketool.Tool{Name: "scc", ExitCode: 3})

		_, _, err := h.run("scc", h.url())
		if err == nil || !strings.Contains(err.Error(), "scc exited with status 3") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("an invalid format is rejected before anything runs", func(t *testing.T) {
		h := newHarness(t)
		log := h.useTool(faketool.Tool{Name: "scc"})

		_, _, err := h.run("scc", h.url(), "--format", "xml")
		if err == nil || !strings.Contains(err.Error(), "scc format must be") {
			t.Fatalf("err = %v", err)
		}
		if _, statErr := os.Stat(log); statErr == nil {
			t.Error("the tool ran despite an invalid format")
		}
	})

	t.Run("a missing configured tool is reported", func(t *testing.T) {
		h := newHarness(t)
		t.Setenv("GITINTEL_TOOLS__SCC__PATH", filepath.Join(h.work, "no-such-scc"))

		_, _, err := h.run("scc", h.url())
		if err == nil || !strings.Contains(err.Error(), "locate configured scc") {
			t.Fatalf("err = %v", err)
		}
	})
}

// ---------------------------------------------------------------------------
// gitleaks
// ---------------------------------------------------------------------------

func TestGitleaksCommand(t *testing.T) {
	base := []string{"--no-banner", "--no-color", "--exit-code", "2"}
	expect := func(subcommand string, rest ...string) []string {
		out := append([]string{subcommand}, base...)
		out = append(out, rest...)
		return append(out, ".")
	}

	t.Run("redaction is on by default", func(t *testing.T) {
		h := newHarness(t)
		log := h.useTool(faketool.Tool{Name: "gitleaks", Stdout: "NO LEAKS\n"})

		stdout, _, err := h.run("gitleaks", h.url())
		if err != nil || stdout != "NO LEAKS\n" {
			t.Fatalf("stdout=%q err=%v", stdout, err)
		}
		if got := args(t, log); !slices.Equal(got, expect("dir", "--redact", "--verbose")) {
			t.Errorf("args = %v", got)
		}
	})

	t.Run("redaction can be switched off", func(t *testing.T) {
		h := newHarness(t)
		log := h.useTool(faketool.Tool{Name: "gitleaks"})

		if _, _, err := h.run("gitleaks", h.url(), "--redact=false"); err != nil {
			t.Fatal(err)
		}
		if got := args(t, log); !slices.Equal(got, expect("dir", "--verbose")) {
			t.Errorf("args = %v", got)
		}
	})

	t.Run("a report format writes the report to --output", func(t *testing.T) {
		h := newHarness(t)
		log := h.useTool(faketool.Tool{Name: "gitleaks", ReportContent: `{"leaks":[]}`})

		_, _, err := h.run("secrets", h.url(), "--format", "json", "--output", filepath.Join("out", "leaks.json"))
		if err != nil {
			t.Fatal(err)
		}

		if got := readFile(t, filepath.Join(h.work, "out", "leaks.json")); got != `{"leaks":[]}` {
			t.Errorf("report = %q", got)
		}
		inv := faketool.ReadInvocation(t, log)
		if i := slices.Index(inv.Args, "--report-format"); i < 0 || inv.Args[i+1] != "json" {
			t.Errorf("args = %v", inv.Args)
		}
	})

	t.Run("a report format without --output is rejected", func(t *testing.T) {
		h := newHarness(t)
		log := h.useTool(faketool.Tool{Name: "gitleaks"})

		_, _, err := h.run("gitleaks", h.url(), "--format", "sarif")
		if err == nil || !strings.Contains(err.Error(), `format "sarif" requires an output path`) {
			t.Fatalf("err = %v", err)
		}
		if _, statErr := os.Stat(log); statErr == nil {
			t.Error("the tool ran despite the invalid options")
		}
	})

	t.Run("--history scans the git history with a full clone", func(t *testing.T) {
		h := newHarness(t)
		log := h.useTool(faketool.Tool{Name: "gitleaks", Probe: `git rev-parse --is-shallow-repository >> "$LOG"`})

		if _, _, err := h.run("gitleaks", h.url(), "--history"); err != nil {
			t.Fatal(err)
		}

		inv := faketool.ReadInvocation(t, log)
		if inv.Args[0] != "git" || !slices.Equal(inv.Extra, []string{"false"}) {
			t.Errorf("args = %v, shallow = %v", inv.Args, inv.Extra)
		}
	})

	t.Run("findings fail the command by default", func(t *testing.T) {
		h := newHarness(t)
		h.useTool(faketool.Tool{Name: "gitleaks", ExitCode: 2, Stdout: "LEAKS FOUND\n"})

		stdout, _, err := h.run("gitleaks", h.url())
		if err == nil || !strings.Contains(err.Error(), "gitleaks reported findings") {
			t.Fatalf("err = %v", err)
		}
		if stdout != "LEAKS FOUND\n" {
			t.Errorf("the findings should still be printed: %q", stdout)
		}
	})

	t.Run("--fail-on-findings=false lets findings pass", func(t *testing.T) {
		h := newHarness(t)
		h.useTool(faketool.Tool{Name: "gitleaks", ExitCode: 2})

		if _, _, err := h.run("gitleaks", h.url(), "--fail-on-findings=false"); err != nil {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("a tool failure is not reported as findings", func(t *testing.T) {
		h := newHarness(t)
		h.useTool(faketool.Tool{Name: "gitleaks", ExitCode: 1})

		for _, extra := range [][]string{nil, {"--fail-on-findings=false"}} {
			_, _, err := h.run(append([]string{"gitleaks", h.url()}, extra...)...)
			if err == nil || !strings.Contains(err.Error(), "gitleaks exited with status 1") {
				t.Errorf("args %v: err = %v", extra, err)
			}
		}
	})
}

// ---------------------------------------------------------------------------
// git-sizer
// ---------------------------------------------------------------------------

func TestGitSizerCommand(t *testing.T) {
	t.Run("measures the repository and prints the output", func(t *testing.T) {
		h := newHarness(t)
		log := h.useTool(faketool.Tool{Name: "git-sizer", Stdout: "SIZES\n"})

		stdout, _, err := h.run("git-sizer", h.url())
		if err != nil || stdout != "SIZES\n" {
			t.Fatalf("stdout=%q err=%v", stdout, err)
		}
		if got := args(t, log); !slices.Equal(got, []string{"--no-progress"}) {
			t.Errorf("args = %v", got)
		}
	})

	t.Run("flags are passed through and aliases work", func(t *testing.T) {
		h := newHarness(t)
		log := h.useTool(faketool.Tool{Name: "git-sizer"})

		if _, _, err := h.run("sizer", h.url(), "--verbose"); err != nil {
			t.Fatal(err)
		}
		if got := args(t, log); !slices.Equal(got, []string{"--no-progress", "--verbose"}) {
			t.Errorf("verbose: args = %v", got)
		}

		if _, _, err := h.run("gitsizer", h.url(), "--format", "json"); err != nil {
			t.Fatal(err)
		}
		if got := args(t, log); !slices.Equal(got, []string{"--no-progress", "--json", "--json-version=2", "--verbose"}) {
			t.Errorf("json: args = %v", got)
		}
	})

	t.Run("--output writes the report and keeps stdout empty", func(t *testing.T) {
		h := newHarness(t)
		h.useTool(faketool.Tool{Name: "git-sizer", Stdout: `{"stats":1}`})

		stdout, _, err := h.run("git-sizer", h.url(), "--format", "json", "--output", "size.json")
		if err != nil || stdout != "" {
			t.Fatalf("stdout=%q err=%v", stdout, err)
		}
		if got := readFile(t, filepath.Join(h.work, "size.json")); got != `{"stats":1}` {
			t.Errorf("report = %q", got)
		}
	})

	t.Run("a failure leaves no report behind", func(t *testing.T) {
		h := newHarness(t)
		h.useTool(faketool.Tool{Name: "git-sizer", ExitCode: 3, Stdout: "partial"})

		_, _, err := h.run("git-sizer", h.url(), "--output", "size.txt")
		if err == nil || !strings.Contains(err.Error(), "git-sizer exited with status 3") {
			t.Fatalf("err = %v", err)
		}
		if _, statErr := os.Stat(filepath.Join(h.work, "size.txt")); statErr == nil {
			t.Error("a partial report was left behind")
		}
	})
}

// ---------------------------------------------------------------------------
// osv-scanner
// ---------------------------------------------------------------------------

func TestOSVScannerCommand(t *testing.T) {
	scan := func(format string, extra ...string) []string {
		out := []string{"scan", "source", "--recursive", "--no-ignore", "--format", format}
		out = append(out, extra...)
		return append(out, ".")
	}

	t.Run("scans the checkout and prints the output", func(t *testing.T) {
		h := newHarness(t)
		log := h.useTool(faketool.Tool{Name: "osv-scanner", Stdout: "NO VULNS\n"})

		stdout, _, err := h.run("osv-scanner", h.url())
		if err != nil || stdout != "NO VULNS\n" {
			t.Fatalf("stdout=%q err=%v", stdout, err)
		}
		if got := args(t, log); !slices.Equal(got, scan("table")) {
			t.Errorf("args = %v", got)
		}
	})

	t.Run("flags are passed through and aliases work", func(t *testing.T) {
		h := newHarness(t)
		log := h.useTool(faketool.Tool{Name: "osv-scanner"})

		if _, _, err := h.run("vulns", h.url(), "--format", "json", "--all-packages"); err != nil {
			t.Fatal(err)
		}
		if got := args(t, log); !slices.Equal(got, scan("json", "--all-packages")) {
			t.Errorf("args = %v", got)
		}
	})

	t.Run("--all-packages needs json", func(t *testing.T) {
		h := newHarness(t)
		h.useTool(faketool.Tool{Name: "osv-scanner"})

		_, _, err := h.run("osv", h.url(), "--all-packages")
		if err == nil || !strings.Contains(err.Error(), "--all-packages requires --format json") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("vulnerabilities fail the command by default", func(t *testing.T) {
		h := newHarness(t)
		h.useTool(faketool.Tool{Name: "osv-scanner", ExitCode: 1, Stdout: "VULNERABLE\n"})

		stdout, _, err := h.run("osv-scanner", h.url())
		if err == nil || !strings.Contains(err.Error(), "osv-scanner reported vulnerabilities") {
			t.Fatalf("err = %v", err)
		}
		if stdout != "VULNERABLE\n" {
			t.Errorf("stdout = %q", stdout)
		}
	})

	t.Run("--fail-on-findings=false lets vulnerabilities pass", func(t *testing.T) {
		h := newHarness(t)
		h.useTool(faketool.Tool{Name: "osv-scanner", ExitCode: 1})

		if _, _, err := h.run("osv-scanner", h.url(), "--fail-on-findings=false"); err != nil {
			t.Fatalf("err = %v", err)
		}
	})

	// Documents CURRENT behavior: finding no supported packages is a
	// successful exit with a warning, even though the note says it is not
	// a clean result. CI will treat it as a pass.
	t.Run("no supported packages succeeds with a warning", func(t *testing.T) {
		h := newHarness(t)
		h.useTool(faketool.Tool{Name: "osv-scanner", ExitCode: 128})

		_, stderr, err := h.run("osv-scanner", h.url())
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if !strings.Contains(stderr, "found no supported lockfiles or manifests; this is not a clean result") {
			t.Errorf("stderr = %q", stderr)
		}
	})

	t.Run("an unexpected exit code is an error", func(t *testing.T) {
		h := newHarness(t)
		h.useTool(faketool.Tool{Name: "osv-scanner", ExitCode: 5})

		_, _, err := h.run("osv-scanner", h.url())
		if err == nil || !strings.Contains(err.Error(), "osv-scanner exited with status 5") {
			t.Fatalf("err = %v", err)
		}
	})
}

// ---------------------------------------------------------------------------
// trivy
// ---------------------------------------------------------------------------

func TestTrivyCommand(t *testing.T) {
	// By default the repository's own trivy.yaml, .trivyignore, and
	// trivy-secret.yaml are switched off.
	isolated := []string{"--config=", "--ignorefile=", "--secret-config="}

	scan := func(config []string, format, scanners string, extra ...string) []string {
		out := append([]string{"fs", "--no-progress"}, config...)
		out = append(out, "--format", format, "--scanners", scanners)
		out = append(out, extra...)
		return append(out, "--exit-code", "10", ".")
	}

	t.Run("scans the checkout and prints the output", func(t *testing.T) {
		h := newHarness(t)
		log := h.useTool(faketool.Tool{Name: "trivy", Stdout: "NO FINDINGS\n"})

		stdout, stderr, err := h.run("trivy", h.url())
		if err != nil || stdout != "NO FINDINGS\n" {
			t.Fatalf("stdout=%q err=%v", stdout, err)
		}
		if !strings.Contains(stderr, "running trivy") {
			t.Errorf("stderr = %q", stderr)
		}
		if got := args(t, log); !slices.Equal(got, scan(isolated, "table", "vuln,secret,misconfig")) {
			t.Errorf("args = %v", got)
		}
	})

	t.Run("format, scanners, and severity are passed through", func(t *testing.T) {
		h := newHarness(t)
		log := h.useTool(faketool.Tool{Name: "trivy", Stdout: "{}"})

		_, _, err := h.run(
			"trivy", h.url(),
			"--format", "json", "--scanners", "vuln", "--severity", "high,critical",
		)
		if err != nil {
			t.Fatal(err)
		}

		want := scan(isolated, "json", "vuln", "--severity", "HIGH,CRITICAL")
		if got := args(t, log); !slices.Equal(got, want) {
			t.Errorf("args = %v, want %v", got, want)
		}
	})

	t.Run("--use-repo-config lets trivy read the repository's files", func(t *testing.T) {
		h := newHarness(t)
		log := h.useTool(faketool.Tool{Name: "trivy"})

		if _, _, err := h.run("trivy", h.url(), "--use-repo-config"); err != nil {
			t.Fatal(err)
		}
		if got := args(t, log); !slices.Equal(got, scan(nil, "table", "vuln,secret,misconfig")) {
			t.Errorf("args = %v", got)
		}
	})

	t.Run("--trivy-config passes the caller's file as an absolute path", func(t *testing.T) {
		h := newHarness(t)
		log := h.useTool(faketool.Tool{Name: "trivy"})

		cfg := filepath.Join(h.work, "team-trivy.yaml")
		if err := os.WriteFile(cfg, []byte("severity:\n  - HIGH\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		if _, _, err := h.run("trivy", h.url(), "--trivy-config", "team-trivy.yaml"); err != nil {
			t.Fatal(err)
		}

		want := scan(
			[]string{"--config", cfg, "--ignorefile=", "--secret-config="},
			"table", "vuln,secret,misconfig",
		)
		if got := args(t, log); !slices.Equal(got, want) {
			t.Errorf("args = %v, want %v", got, want)
		}
	})

	t.Run("--trivy-ignorefile and --trivy-secret-config are passed as absolute paths", func(t *testing.T) {
		h := newHarness(t)
		log := h.useTool(faketool.Tool{Name: "trivy"})

		ignore := filepath.Join(h.work, "team.trivyignore")
		secret := filepath.Join(h.work, "team-secret.yaml")
		for _, file := range []string{ignore, secret} {
			if err := os.WriteFile(file, []byte("# test\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		_, _, err := h.run(
			"trivy", h.url(),
			"--trivy-ignorefile", "team.trivyignore",
			"--trivy-secret-config", "team-secret.yaml",
		)
		if err != nil {
			t.Fatal(err)
		}

		want := scan(
			[]string{"--config=", "--ignorefile", ignore, "--secret-config", secret},
			"table", "vuln,secret,misconfig",
		)
		if got := args(t, log); !slices.Equal(got, want) {
			t.Errorf("args = %v, want %v", got, want)
		}
	})

	t.Run("an explicit ignore file wins when repo config is allowed", func(t *testing.T) {
		h := newHarness(t)
		log := h.useTool(faketool.Tool{Name: "trivy"})

		ignore := filepath.Join(h.work, "team.trivyignore")
		if err := os.WriteFile(ignore, []byte("# test\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		_, _, err := h.run(
			"trivy", h.url(), "--use-repo-config", "--trivy-ignorefile", "team.trivyignore",
		)
		if err != nil {
			t.Fatal(err)
		}

		want := scan([]string{"--ignorefile", ignore}, "table", "vuln,secret,misconfig")
		if got := args(t, log); !slices.Equal(got, want) {
			t.Errorf("args = %v, want %v", got, want)
		}
	})

	t.Run("the ref flag selects the commit that is scanned", func(t *testing.T) {
		h := newHarness(t)
		h.repo.Git("checkout", "-q", "-b", "dev")
		devTip := h.repo.Commit("dev", map[string]string{"dev.txt": "d"})
		h.repo.Git("checkout", "-q", "main")
		h.repo.Sync()

		log := h.useTool(faketool.Tool{Name: "trivy", Probe: `git rev-parse HEAD >> "$LOG"`})

		if _, _, err := h.run("trivy", h.url(), "--ref", "refs/heads/dev"); err != nil {
			t.Fatal(err)
		}
		if got := faketool.ReadInvocation(t, log).Extra; !slices.Equal(got, []string{devTip}) {
			t.Errorf("scanned commit = %v, want %s", got, devTip)
		}
	})

	t.Run("invalid options are rejected before anything runs", func(t *testing.T) {
		for _, tc := range []struct {
			args    []string
			wantErr string
		}{
			{[]string{"--format", "xml"}, "trivy format must be"},
			{[]string{"--scanners", "nope"}, "unknown trivy scanner"},
			{[]string{"--severity", "severe"}, "unknown trivy severity"},
			{[]string{"--trivy-config", "no-such.yaml"}, "trivy config file"},
			{[]string{"--trivy-ignorefile", "no-such"}, "trivy ignore file"},
			{[]string{"--trivy-secret-config", "no-such"}, "trivy secret config"},
			{[]string{"--trivy-config", "x.yaml", "--use-repo-config"}, "cannot be used together"},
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

	t.Run("a failing tool is an error", func(t *testing.T) {
		h := newHarness(t)
		h.useTool(faketool.Tool{Name: "trivy", ExitCode: 3})

		_, _, err := h.run("trivy", h.url())
		if err == nil || !strings.Contains(err.Error(), "trivy exited with status 3") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("a missing configured tool is reported", func(t *testing.T) {
		h := newHarness(t)
		t.Setenv("GITINTEL_TOOLS__TRIVY__PATH", filepath.Join(h.work, "no-such-trivy"))

		_, _, err := h.run("trivy", h.url())
		if err == nil || !strings.Contains(err.Error(), "locate configured trivy") {
			t.Fatalf("err = %v", err)
		}
	})
}

// ---------------------------------------------------------------------------
// Run recording
// ---------------------------------------------------------------------------

func TestEveryScannerCommandRecordsARun(t *testing.T) {
	for _, name := range []string{"scc", "gitleaks", "git-sizer", "osv-scanner", "trivy"} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.useTool(faketool.Tool{Name: name})

			if _, _, err := h.run(name, h.url()); err != nil {
				t.Fatal(err)
			}

			recorded, err := runs.New(h.runsDir).List(0)
			if err != nil || len(recorded) != 1 {
				t.Fatalf("recorded %d runs err=%v, want 1", len(recorded), err)
			}
			if m := recorded[0]; m.Tool != name || m.Status != runs.StatusSuccess || m.Commit != h.head() {
				t.Errorf("manifest = %+v", m)
			}

			// With recording disabled, nothing more is written.
			t.Setenv("GITINTEL_RUNS__ENABLED", "false")
			if _, _, err := h.run(name, h.url()); err != nil {
				t.Fatal(err)
			}
			if again, _ := runs.New(h.runsDir).List(0); len(again) != 1 {
				t.Errorf("runs.enabled=false still recorded a run (%d total)", len(again))
			}
		})
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
