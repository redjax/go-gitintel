package tools

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDetectVersion(t *testing.T) {
	requirePOSIX(t)

	dir := t.TempDir()
	script := func(name, body string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}

	ctx := context.Background()

	cases := []struct {
		name, body, want string
	}{
		{"plain", "echo 'scc version 3.4.5'", "v3.4.5"},
		{"embedded in other text", "echo 'tool 1.2.3 (go1.22.4 linux/amd64)'", "v1.2.3"},
		{"already prefixed", "echo 'v2.0.1'", "v2.0.1"},
		{"printed on stderr", "echo 'tool 4.5.6' >&2", "v4.5.6"},
		{"no version in the output", "echo hello", ""},
		{"only two components", "echo 'tool 1.2'", ""},
		{"non-zero exit", "echo 'tool 1.2.3'; exit 1", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := detectVersion(ctx, script(tc.name, tc.body), []string{"--version"})
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}

	t.Run("no version arguments", func(t *testing.T) {
		if got := detectVersion(ctx, script("noargs", "echo 'tool 1.2.3'"), nil); got != "" {
			t.Errorf("got %q, want an empty string", got)
		}
	})

	t.Run("missing binary", func(t *testing.T) {
		if got := detectVersion(ctx, filepath.Join(dir, "does-not-exist"), []string{"--version"}); got != "" {
			t.Errorf("got %q", got)
		}
	})

	t.Run("a hanging tool is cut off", func(t *testing.T) {
		hang := script("hang", "exec /bin/sleep 5")

		timeout, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()

		start := time.Now()
		got := detectVersion(timeout, hang, []string{"--version"})

		if got != "" {
			t.Errorf("got %q", got)
		}
		if time.Since(start) > 3*time.Second {
			t.Error("detectVersion did not stop the hanging tool promptly")
		}
	})
}

func TestVersionOf(t *testing.T) {
	requirePOSIX(t)

	dir := t.TempDir()
	good := filepath.Join(dir, "good")
	bad := filepath.Join(dir, "bad")
	if err := os.WriteFile(good, []byte("#!/bin/sh\necho 'scc version 1.0.0'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte("#!/bin/sh\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	if got := VersionOf(ctx, "scc", good); got != "v1.0.0" {
		t.Errorf("known tool: got %q", got)
	}
	if got := VersionOf(ctx, "scc", bad); got != "" {
		t.Errorf("failing tool: got %q", got)
	}
	if got := VersionOf(ctx, "not-a-known-tool", good); got != "" {
		t.Errorf("unknown tool: got %q", got)
	}
}
