package logging

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ingit.dev/redjax/go-gitintel/internal/config"
)

func TestPrettyConsoleDoesNotChangeTheFileFormat(t *testing.T) {
	file := filepath.Join(t.TempDir(), "logs", "app.log")

	cfg := config.Defaults().Log
	cfg.File = file
	cfg.Level = "debug"

	var console bytes.Buffer

	cleanup, err := setup(cfg, &console, true, false)
	if err != nil {
		t.Fatal(err)
	}

	slog.Info("running", "commit", "287b477010f3d22c55135c940330366fad51818c")

	if err := cleanup(); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}

	// The file keeps the dense key=value format and full values.
	for _, want := range []string{"level=INFO", `msg=running`, "commit=287b477010f3d22c55135c940330366fad51818c"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("log file is missing %q:\n%s", want, data)
		}
	}

	// The console gets the readable format, with the commit shortened.
	if got := console.String(); !strings.Contains(got, "INFO  running  commit=287b477010f3\n") || strings.Contains(got, "level=INFO") {
		t.Errorf("console = %q", got)
	}
}

func TestNonTerminalConsoleKeepsTheTextFormat(t *testing.T) {
	var console bytes.Buffer

	cleanup, err := setup(config.LogConfig{Level: "info"}, &console, false, false)
	if err != nil {
		t.Fatal(err)
	}
	slog.Info("running", "tool", "scc")
	if err := cleanup(); err != nil {
		t.Fatal(err)
	}

	if got := console.String(); !strings.Contains(got, "level=INFO") || !strings.Contains(got, "tool=scc") {
		t.Errorf("console = %q", got)
	}
}
