package analysis

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ingit.dev/redjax/go-gitintel/internal/services/workspace"
)

func TestRunCommand(t *testing.T) {
	requirePOSIX(t)
	ctx := context.Background()

	script := func(body string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "tool")
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}

	t.Run("captures both streams and runs in the given directory", func(t *testing.T) {
		dir := t.TempDir()
		var stdout, stderr bytes.Buffer

		code, err := runCommand(ctx, script("echo out; echo err >&2; pwd -P"), dir, nil, &stdout, &stderr)
		if code != 0 || err != nil {
			t.Fatalf("got (%d, %v)", code, err)
		}

		lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
		if len(lines) != 2 || lines[0] != "out" || !samePath(t, lines[1], dir) {
			t.Errorf("stdout = %q", stdout.String())
		}
		if stderr.String() != "err\n" {
			t.Errorf("stderr = %q", stderr.String())
		}
	})

	t.Run("passes arguments through untouched", func(t *testing.T) {
		var stdout, stderr bytes.Buffer

		code, err := runCommand(ctx, script(`for a in "$@"; do echo "[$a]"; done`), t.TempDir(),
			[]string{"a", "b c", "--flag=d"}, &stdout, &stderr)
		if code != 0 || err != nil {
			t.Fatalf("got (%d, %v)", code, err)
		}
		if want := "[a]\n[b c]\n[--flag=d]\n"; stdout.String() != want {
			t.Errorf("stdout = %q, want %q", stdout.String(), want)
		}
	})

	t.Run("a non-zero exit is a code, not an error", func(t *testing.T) {
		var stdout, stderr bytes.Buffer

		code, err := runCommand(ctx, script("exit 7"), t.TempDir(), nil, &stdout, &stderr)
		if code != 7 || err != nil {
			t.Errorf("got (%d, %v), want (7, nil)", code, err)
		}
	})

	// Documents CURRENT behavior: a process killed by a signal reports -1 and
	// no error, so callers see "exited with status -1".
	t.Run("a signal death is reported as -1 without an error", func(t *testing.T) {
		var stdout, stderr bytes.Buffer

		code, err := runCommand(ctx, script("kill -9 $$"), t.TempDir(), nil, &stdout, &stderr)
		if code != -1 || err != nil {
			t.Errorf("got (%d, %v), want (-1, nil)", code, err)
		}
	})

	t.Run("failing to start is an error", func(t *testing.T) {
		var stdout, stderr bytes.Buffer

		code, err := runCommand(ctx, filepath.Join(t.TempDir(), "missing"), t.TempDir(), nil, &stdout, &stderr)
		if code != -1 || err == nil {
			t.Errorf("got (%d, %v)", code, err)
		}
	})

	t.Run("cancellation stops the process and reports the context error", func(t *testing.T) {
		timeout, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()

		var stdout, stderr bytes.Buffer
		start := time.Now()

		code, err := runCommand(timeout, script("exec /bin/sleep 30"), t.TempDir(), nil, &stdout, &stderr)
		if code != -1 || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("got (%d, %v)", code, err)
		}
		if time.Since(start) > 5*time.Second {
			t.Error("the process was not stopped promptly")
		}
	})

	t.Run("an already cancelled context never starts the process", func(t *testing.T) {
		cancelled, cancel := context.WithCancel(ctx)
		cancel()

		var stdout, stderr bytes.Buffer
		marker := filepath.Join(t.TempDir(), "ran")

		code, err := runCommand(cancelled, script("touch "+shQuote(marker)), t.TempDir(), nil, &stdout, &stderr)
		if code != -1 || !errors.Is(err, context.Canceled) {
			t.Errorf("got (%d, %v)", code, err)
		}
		if exists(marker) {
			t.Error("the process ran despite the cancelled context")
		}
	})
}

func TestWithCheckout(t *testing.T) {
	ctx := context.Background()

	t.Run("holds the lock while the callback runs and releases it afterwards", func(t *testing.T) {
		e := newEnv(t)
		req := checkoutRequest{WorkspaceRoot: e.root, Repository: e.repo.URL(), Ref: "HEAD"}

		err := withCheckout(ctx, req, func(c *workspace.Checkout) error {
			if c.Commit != e.head() {
				t.Errorf("Commit = %s, want %s", c.Commit, e.head())
			}
			if !exists(filepath.Join(c.Path, "four.txt")) {
				t.Error("the checkout is missing files")
			}

			other, err := workspace.New(e.root)
			if err != nil {
				return err
			}
			if _, err := other.Prepare(ctx, req.Repository, req.Ref); err == nil || !strings.Contains(err.Error(), "already in use") {
				t.Errorf("the workspace was not locked while the callback ran: %v", err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}

		if err := withCheckout(ctx, req, func(*workspace.Checkout) error { return nil }); err != nil {
			t.Fatalf("the lock was not released: %v", err)
		}
	})

	t.Run("returns the callback's error and still releases the lock", func(t *testing.T) {
		e := newEnv(t)
		req := checkoutRequest{WorkspaceRoot: e.root, Repository: e.repo.URL(), Ref: "HEAD"}
		boom := errors.New("boom")

		err := withCheckout(ctx, req, func(*workspace.Checkout) error { return boom })
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v, want it to wrap the callback's error", err)
		}

		if err := withCheckout(ctx, req, func(*workspace.Checkout) error { return nil }); err != nil {
			t.Fatalf("the lock was not released after an error: %v", err)
		}
	})

	t.Run("prepare failures are wrapped and the callback never runs", func(t *testing.T) {
		e := newEnv(t)
		called := false

		err := withCheckout(ctx, checkoutRequest{WorkspaceRoot: e.root, Repository: e.repo.URL(), Ref: "main"},
			func(*workspace.Checkout) error { called = true; return nil })

		if err == nil || !strings.Contains(err.Error(), "prepare workspace") {
			t.Fatalf("err = %v", err)
		}
		if called {
			t.Error("the callback ran without a checkout")
		}
	})

	t.Run("an invalid workspace root is reported", func(t *testing.T) {
		called := false

		err := withCheckout(ctx, checkoutRequest{Repository: "http://127.0.0.1:1/x.git", Ref: "HEAD"},
			func(*workspace.Checkout) error { called = true; return nil })

		if err == nil || !strings.Contains(err.Error(), "must not be empty") || called {
			t.Fatalf("err = %v, called = %v", err, called)
		}
	})
}
