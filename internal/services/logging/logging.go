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
// The returned cleanup function must be called when execution finishes.
func Setup(cfg config.LogConfig, console io.Writer) (func() error, error) {
	if console == nil {
		return nil, errors.New("console writer must not be nil")
	}

	var level slog.Level
	if err := level.UnmarshalText([]byte(cfg.Level)); err != nil {
		return nil, fmt.Errorf("parse log level: %w", err)
	}

	var output io.Writer = console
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

		output = io.MultiWriter(console, rotatingFile)
		closeOutput = rotatingFile.Close
	}

	previous := slog.Default()

	slog.SetDefault(slog.New(slog.NewTextHandler(
		output,
		&slog.HandlerOptions{
			Level: level,
		},
	)))

	return func() error {
		slog.SetDefault(previous)
		return closeOutput()
	}, nil
}
