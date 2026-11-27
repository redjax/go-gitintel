// Package faketool builds shell scripts that stand in for real scanners.
package faketool

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// Tool is a shell script standing in for a scanner. Version probes
// (--version / version) answer "<name> version 1.2.3"; any other invocation
// records its working directory and arguments, then behaves as configured.
type Tool struct {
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

// Install writes the script and returns its path and the invocation log path.
func (f Tool) Install(t *testing.T) (exe, log string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake tools are POSIX shell scripts")
	}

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

// Invocation is what the script recorded about its last real run.
type Invocation struct {
	PWD   string
	Args  []string
	Extra []string // anything else the script logged, such as probe output
}

func ReadInvocation(t *testing.T, log string) Invocation {
	t.Helper()

	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("the tool never ran: %v", err)
	}

	var inv Invocation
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
