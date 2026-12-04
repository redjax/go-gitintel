package cmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ingit.dev/redjax/go-gitintel/internal/config"
	"ingit.dev/redjax/go-gitintel/internal/testutil/faketool"
	"ingit.dev/redjax/go-gitintel/internal/testutil/gitserver"
)

// isolateCLI keeps the host's GITINTEL_* variables out of the test and moves
// it into an empty directory, where config files are discovered.
func isolateCLI(t *testing.T) string {
	t.Helper()

	for _, kv := range os.Environ() {
		key, value, _ := strings.Cut(kv, "=")
		if !strings.HasPrefix(key, "GITINTEL_") {
			continue
		}
		os.Unsetenv(key)
		t.Cleanup(func() { os.Setenv(key, value) })
	}

	dir := t.TempDir()
	t.Chdir(dir)

	// The default data directory must never point at the real home.
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv("LocalAppData", dir)

	return dir
}

// runCLI executes a fresh root command in-process.
func runCLI(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()

	// The global config is set by the command's pre-run hook.
	saved := config.Current
	defer func() { config.Current = saved }()

	// A nil argument list would make cobra parse the test binary's own flags.
	if args == nil {
		args = []string{}
	}

	root, cleanup := NewRootCommand()

	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(args)

	err = root.ExecuteContext(context.Background())

	if cleanupErr := cleanup(); cleanupErr != nil {
		t.Errorf("logging cleanup: %v", cleanupErr)
	}
	return out.String(), errOut.String(), err
}

// ---------------------------------------------------------------------------
// A served repository, a working directory, and fake tools
// ---------------------------------------------------------------------------

type harness struct {
	t        *testing.T
	repo     *gitserver.Repo
	commits  []string // oldest first
	work     string   // the CLI's working directory
	ws       string
	toolsDir string
	runsDir  string
}

// newBareHarness sets up directories and configuration without a git server.
func newBareHarness(t *testing.T) *harness {
	t.Helper()

	work := isolateCLI(t)
	h := &harness{
		t:        t,
		work:     work,
		ws:       filepath.Join(work, "ws"),
		toolsDir: filepath.Join(work, "tools"),
		runsDir:  filepath.Join(work, "runs"),
	}

	t.Setenv("GITINTEL_WORKSPACE__ROOT", h.ws)
	t.Setenv("GITINTEL_TOOLS__DIR", h.toolsDir)
	t.Setenv("GITINTEL_RUNS__DIR", h.runsDir)

	return h
}

func newHarness(t *testing.T) *harness {
	if testing.Short() {
		t.Skip("end-to-end test; skipped with -short")
	}

	t.Helper()

	h := newBareHarness(t)

	srv := gitserver.Start(t)
	h.repo = srv.NewRepo("widgets")
	for _, name := range []string{"one", "two", "three"} {
		h.commits = append(h.commits, h.repo.Commit(name, map[string]string{name + ".txt": name}))
	}

	return h
}

func (h *harness) url() string  { return h.repo.URL() }
func (h *harness) head() string { return h.commits[len(h.commits)-1] }

var toolPathEnv = map[string]string{
	"scc":         "GITINTEL_TOOLS__SCC__PATH",
	"gitleaks":    "GITINTEL_TOOLS__GITLEAKS__PATH",
	"git-sizer":   "GITINTEL_TOOLS__GIT_SIZER__PATH",
	"opengrep":    "GITINTEL_TOOLS__OPENGREP__PATH",
	"osv-scanner": "GITINTEL_TOOLS__OSV_SCANNER__PATH",
	"syft":        "GITINTEL_TOOLS__SYFT__PATH",
	"trivy":       "GITINTEL_TOOLS__TRIVY__PATH",
	"grant":       "GITINTEL_TOOLS__GRANT__PATH",
}

// useTool installs a fake scanner, points the configuration at it, and
// returns the path of its invocation log.
func (h *harness) useTool(tool faketool.Tool) string {
	h.t.Helper()

	exe, log := tool.Install(h.t)
	h.t.Setenv(toolPathEnv[tool.Name], exe)
	return log
}

func (h *harness) run(args ...string) (stdout, stderr string, err error) {
	h.t.Helper()
	return runCLI(h.t, args...)
}
