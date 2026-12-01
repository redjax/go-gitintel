package logging

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"ingit.dev/redjax/go-gitintel/internal/config"

	"gopkg.in/natefinch/lumberjack.v2"
)

// Setup installs the application's default logger.
//
// The console gets a readable format when it is a terminal, and the
// key=value text format otherwise, so piped and redirected output stays
// complete. The log file always gets the key=value text format.
//
// The returned cleanup function must be called when execution finishes.
func Setup(cfg config.LogConfig, console io.Writer) (func() error, error) {
	return setup(cfg, console, isTerminal(console), useColor(console))
}

func setup(cfg config.LogConfig, console io.Writer, pretty, color bool) (func() error, error) {
	if console == nil {
		return nil, errors.New("console writer must not be nil")
	}

	var level slog.Level
	if err := level.UnmarshalText([]byte(cfg.Level)); err != nil {
		return nil, fmt.Errorf("parse log level: %w", err)
	}

	options := &slog.HandlerOptions{Level: level}

	var consoleOutput slog.Handler
	if pretty {
		consoleOutput = newConsoleHandler(console, level, color)
	} else {
		consoleOutput = slog.NewTextHandler(console, options)
	}

	handler := consoleOutput
	closeOutput := func() error { return nil }

	if cfg.File != "" {
		dir := filepath.Dir(cfg.File)

		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create log directory %q: %w", dir, err)
		}

		// Create the file now so path/permission failures are reported
		// during startup, rather than on the first log message.
		f, err := os.OpenFile(
			cfg.File,
			os.O_CREATE|os.O_APPEND|os.O_WRONLY,
			0o600,
		)
		if err != nil {
			return nil, fmt.Errorf("open log file %q: %w", cfg.File, err)
		}

		if err := f.Close(); err != nil {
			return nil, fmt.Errorf("close initial log file %q: %w", cfg.File, err)
		}

		rotatingFile := &lumberjack.Logger{
			Filename:   cfg.File,
			MaxSize:    cfg.Rotation.MaxSizeMB,
			MaxBackups: cfg.Rotation.MaxBackups,
			MaxAge:     cfg.Rotation.MaxAgeDays,
			Compress:   cfg.Rotation.Compress,
		}

		handler = fanoutHandler{handlers: []slog.Handler{
			consoleOutput,
			slog.NewTextHandler(rotatingFile, options),
		}}
		closeOutput = rotatingFile.Close
	}

	previous := slog.Default()

	slog.SetDefault(slog.New(handler))

	return func() error {
		slog.SetDefault(previous)
		return closeOutput()
	}, nil
}
