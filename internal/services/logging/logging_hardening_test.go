package logging

import (
	"log/slog"
	"strings"
	"testing"

	"ingit.dev/redjax/go-gitintel/internal/config"
)

func TestSetupRejectsANilConsole(t *testing.T) {
	previous := slog.Default()

	for _, file := range []string{"", t.TempDir() + "/app.log"} {
		cfg := config.Defaults().Log
		cfg.File = file

		_, err := Setup(cfg, nil)
		if err == nil || !strings.Contains(err.Error(), "console writer must not be nil") {
			t.Errorf("file %q: err = %v", file, err)
		}
	}

	if slog.Default() != previous {
		t.Error("the default logger changed despite the failure")
	}
}
