package logging

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// consoleHandler prints one readable line per record:
//
//	2026-11-30T21:24:40 INFO  message  key=value key=value
//
// It is meant for people at a terminal. The log file keeps the full
// key=value text format.
type consoleHandler struct {
	out    io.Writer
	mu     *sync.Mutex
	level  slog.Leveler
	color  bool
	home   string
	prefix string // group names, joined with dots
	bound  string // attributes added with WithAttrs, already formatted
}

func newConsoleHandler(out io.Writer, level slog.Leveler, color bool) *consoleHandler {
	home, _ := os.UserHomeDir()

	return &consoleHandler{
		out:   out,
		mu:    &sync.Mutex{},
		level: level,
		color: color,
		home:  home,
	}
}

func (h *consoleHandler) Enabled(_ context.Context, level slog.Level) bool {
	minimum := slog.LevelInfo
	if h.level != nil {
		minimum = h.level.Level()
	}

	return level >= minimum
}

func (h *consoleHandler) Handle(_ context.Context, record slog.Record) error {
	var line strings.Builder

	if !record.Time.IsZero() {
		line.WriteString(h.paint("2", record.Time.Format("2006-01-02T15:04:05")))
		line.WriteByte(' ')
	}

	line.WriteString(h.levelLabel(record.Level))
	line.WriteByte(' ')
	line.WriteString(record.Message)

	var attrs strings.Builder
	attrs.WriteString(h.bound)
	record.Attrs(func(a slog.Attr) bool {
		h.appendAttr(&attrs, h.prefix, a)
		return true
	})

	if attrs.Len() > 0 {
		line.WriteByte(' ') // attributes already start with a space
		line.WriteString(attrs.String())
	}
	line.WriteByte('\n')

	h.mu.Lock()
	defer h.mu.Unlock()

	_, err := io.WriteString(h.out, line.String())
	return err
}

func (h *consoleHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}

	clone := *h

	var formatted strings.Builder
	for _, a := range attrs {
		clone.appendAttr(&formatted, h.prefix, a)
	}
	clone.bound = h.bound + formatted.String()

	return &clone
}

func (h *consoleHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}

	clone := *h
	clone.prefix = h.prefix + name + "."

	return &clone
}

func (h *consoleHandler) appendAttr(out *strings.Builder, prefix string, a slog.Attr) {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return
	}

	if a.Value.Kind() == slog.KindGroup {
		members := a.Value.Group()
		if len(members) == 0 {
			return
		}
		if a.Key != "" {
			prefix += a.Key + "."
		}
		for _, member := range members {
			h.appendAttr(out, prefix, member)
		}
		return
	}

	key := prefix + a.Key

	out.WriteByte(' ')
	out.WriteString(h.paint("2", key+"="))
	out.WriteString(h.formatValue(a.Key, a.Value))
}

// formatValue shortens values for reading. The log file keeps them in full.
func (h *consoleHandler) formatValue(key string, v slog.Value) string {
	text := v.String()

	switch v.Kind() {
	case slog.KindDuration:
		text = roundDuration(v.Duration()).String()
	case slog.KindTime:
		text = v.Time().Format("2006-01-02T15:04:05")
	case slog.KindString:
		if (key == "commit" || key == "cache_key") && len(text) > 12 {
			text = text[:12]
		}
		if h.home != "" && (text == h.home || strings.HasPrefix(text, h.home+string(os.PathSeparator))) {
			text = "~" + text[len(h.home):]
		}
	}

	if text == "" || strings.ContainsAny(text, " \t\r\n\"=") {
		return strconv.Quote(text)
	}

	return text
}

func roundDuration(d time.Duration) time.Duration {
	switch {
	case d >= time.Second:
		return d.Round(time.Millisecond)
	case d >= time.Millisecond:
		return d.Round(10 * time.Microsecond)
	default:
		return d
	}
}

func (h *consoleHandler) levelLabel(level slog.Level) string {
	switch {
	case level >= slog.LevelError:
		return h.paint("31", "ERROR")
	case level >= slog.LevelWarn:
		return h.paint("33", "WARN ")
	case level >= slog.LevelInfo:
		return h.paint("32", "INFO ")
	default:
		return h.paint("36", "DEBUG")
	}
}

func (h *consoleHandler) paint(code, text string) string {
	if !h.color {
		return text
	}

	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

// isTerminal reports whether w is an interactive terminal.
func isTerminal(w io.Writer) bool {
	file, ok := w.(*os.File)
	if !ok {
		return false
	}

	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// useColor honors the NO_COLOR convention and dumb terminals.
func useColor(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}

	return isTerminal(w)
}
