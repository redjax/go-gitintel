package analysis

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"ingit.dev/redjax/go-gitintel/internal/testutil/gitserver"
)

func requirePOSIX(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("this test needs POSIX shell scripts and permissions")
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func samePath(t *testing.T, a, b string) bool {
	t.Helper()

	resolvedA, err := filepath.EvalSymlinks(a)
	if err != nil {
		t.Fatal(err)
	}
	resolvedB, err := filepath.EvalSymlinks(b)
	if err != nil {
		t.Fatal(err)
	}
	return resolvedA == resolvedB
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()

	cmd := exec.Command("git", args...)
	cmd.Dir = dir

	out, err := cmd.Output()
	if err != nil {
		stderr := ""
		if exitErr, ok := err.(*exec.ExitError); ok {
			stderr = string(exitErr.Stderr)
		}
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, stderr)
	}
	return strings.TrimSpace(string(out))
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()

	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buf
}

// ---------------------------------------------------------------------------
// A served repository with four commits on main
// ---------------------------------------------------------------------------

type env struct {
	t       *testing.T
	srv     *gitserver.Server
	repo    *gitserver.Repo
	root    string   // workspace root
	commits []string // oldest first
}

func newEnv(t *testing.T) *env {
	t.Helper()
	requirePOSIX(t)

	srv := gitserver.Start(t)
	e := &env{
		t:    t,
		srv:  srv,
		repo: srv.NewRepo("widgets"),
		root: filepath.Join(t.TempDir(), "ws"),
	}

	for _, name := range []string{"one", "two", "three", "four"} {
		e.commits = append(e.commits, e.repo.CommitLocal(name, map[string]string{name + ".txt": name}))
	}
	e.repo.Sync()

	return e
}

func (e *env) head() string { return e.commits[len(e.commits)-1] }

// shallowClone and fullClone use plain git against the served repository.
func shallowClone(t *testing.T, url string, extra ...string) string {
	t.Helper()

	dest := filepath.Join(t.TempDir(), "clone")
	args := append([]string{"clone", "-q", "--depth", "1"}, extra...)
	gitIn(t, t.TempDir(), append(args, url, dest)...)
	return dest
}

func fullClone(t *testing.T, url string) string {
	t.Helper()

	dest := filepath.Join(t.TempDir(), "clone")
	gitIn(t, t.TempDir(), "clone", "-q", url, dest)
	return dest
}

// ---------------------------------------------------------------------------
// Fake scanners
// ---------------------------------------------------------------------------

// fakeTool is a shell script standing in for a real scanner. Version probes
// (--version / version) answer "<name> version 1.2.3"; any other invocation
// records its working directory and arguments, then behaves as configured.
type fakeTool struct {
	Name          string
	Stdout        string
	Stderr        string
	ExitCode      int
	ReportContent string // written to the path that follows --report-path
	Probe         string // extra shell run before output; append to "$LOG"
	Hang          bool   // sleep instead of finishing
}

func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// install writes the script and returns its path and the invocation log path.
func (f fakeTool) install(t *testing.T) (exe, log string) {
	t.Helper()
	requirePOSIX(t)

	dir := t.TempDir()
	exe = filepath.Join(dir, f.Name)
	log = filepath.Join(dir, f.Name+".log")

	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString("LOG=" + shQuote(log) + "\n")
	b.WriteString("case \"$1\" in\n  --version|version) echo " + shQuote(f.Name+" version 1.2.3") + "; exit 0 ;;\nesac\n")
	b.WriteString("{\n  echo \"PWD=$(pwd -P)\"\n  for arg in \"$@\"; do echo \"ARG=$arg\"; done\n} > \"$LOG\"\n")

	if f.ReportContent != "" {
		b.WriteString("prev=\"\"\nfor arg in \"$@\"; do\n")
		b.WriteString("  if [ \"$prev\" = \"--report-path\" ]; then printf '%s' " + shQuote(f.ReportContent) + " > \"$arg\"; fi\n")
		b.WriteString("  prev=\"$arg\"\ndone\n")
	}

	b.WriteString(f.Probe + "\n")
	if f.Hang {
		b.WriteString("exec /bin/sleep 30\n")
	}
	b.WriteString("printf '%s' " + shQuote(f.Stdout) + "\n")
	b.WriteString("printf '%s' " + shQuote(f.Stderr) + " >&2\n")
	b.WriteString("exit " + strconv.Itoa(f.ExitCode) + "\n")

	if err := os.WriteFile(exe, []byte(b.String()), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe, log
}

type invocation struct {
	PWD   string
	Args  []string
	Extra []string // anything else the script logged, such as probe output
}

func readInvocation(t *testing.T, log string) invocation {
	t.Helper()

	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("the tool never ran: %v", err)
	}

	var inv invocation
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "PWD="):
			inv.PWD = strings.TrimPrefix(line, "PWD=")
		case strings.HasPrefix(line, "ARG="):
			inv.Args = append(inv.Args, strings.TrimPrefix(line, "ARG="))
		default:
			inv.Extra = append(inv.Extra, line)
		}
	}
	return inv
}

// cancelWhenStarted cancels as soon as the fake tool has recorded its
// invocation, so cancellation tests do not depend on a fixed delay and are
// guaranteed to interrupt a tool that is actually running.
func cancelWhenStarted(t *testing.T, log string, cancel context.CancelFunc) {
	t.Helper()

	done := make(chan struct{})
	t.Cleanup(func() { close(done) })

	go func() {
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()

		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if exists(log) {
					cancel()
					return
				}
			}
		}
	}()
}
