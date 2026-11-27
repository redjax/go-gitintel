package workspace

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// isolateGit keeps the host's git configuration, credentials, and proxies
// out of the tests. It skips the test when git is not installed.
func isolateGit(t *testing.T) {
	t.Helper()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	t.Setenv("NO_PROXY", "*")
	t.Setenv("no_proxy", "*")
}

// newService returns a Service rooted in a directory that does not exist yet.
func newService(t *testing.T) (*Service, string) {
	t.Helper()
	isolateGit(t)

	root := filepath.Join(t.TempDir(), "workspaces")
	s, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	return s, root
}

// assertNoCacheState fails if anything other than the lock directory was left behind.
func assertNoCacheState(t *testing.T, root string) {
	t.Helper()

	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}

	for _, e := range entries {
		if e.Name() != ".locks" {
			t.Errorf("unexpected leftover %q in workspace root", e.Name())
		}
	}
}

func TestNew(t *testing.T) {
	t.Run("empty and blank roots", func(t *testing.T) {
		isolateGit(t)

		for _, root := range []string{"", "   ", "\t"} {
			if _, err := New(root); err == nil || !strings.Contains(err.Error(), "must not be empty") {
				t.Errorf("New(%q) err = %v", root, err)
			}
		}
	})

	t.Run("relative root becomes absolute and is not created", func(t *testing.T) {
		isolateGit(t)
		t.Chdir(t.TempDir())

		s, err := New("relative/ws")
		if err != nil {
			t.Fatal(err)
		}
		if !filepath.IsAbs(s.root) || !filepath.IsAbs(s.git) {
			t.Errorf("root=%q git=%q must be absolute", s.root, s.git)
		}
		if _, err := os.Stat(s.root); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("New must not create the root directory: %v", err)
		}
	})

	t.Run("git missing from PATH", func(t *testing.T) {
		isolateGit(t)
		t.Setenv("PATH", t.TempDir())

		_, err := New(t.TempDir())
		if err == nil || !strings.Contains(err.Error(), "git executable was not found") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestNormalizeSource(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   string
	}{
		{"github shorthand", "github.com/redjax/system_scripts", "https://github.com/redjax/system_scripts"},
		{"self-hosted shorthand", "ingit.dev/redjax/go-gitintel", "https://ingit.dev/redjax/go-gitintel"},
		{"surrounding whitespace", "  github.com/a/b \n", "https://github.com/a/b"},
		{"already https", "https://github.com/a/b", "https://github.com/a/b"},
		{"http is kept", "http://example.com/a/b", "http://example.com/a/b"},
		{"scp style", "git@github.com:a/b.git", "git@github.com:a/b.git"},
		{"ssh url", "ssh://git@host.example/a/b", "ssh://git@host.example/a/b"},
		{"file url", "file:///tmp/repo", "file:///tmp/repo"},
		{"absolute path", "/srv/git/repo", "/srv/git/repo"},
		{"no top-level domain", "localhost/a/b", "localhost/a/b"},
		{"host without path", "github.com/", "github.com/"},
		{"path with space", "github.com/a b", "github.com/a b"},
		{"port in host", "example.com:8080/a/b", "example.com:8080/a/b"},
		{"empty", "", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeSource(tc.source); got != tc.want {
				t.Errorf("normalizeSource(%q) = %q, want %q", tc.source, got, tc.want)
			}
		})
	}
}

func TestRedact(t *testing.T) {
	long := strings.Repeat("x", 2500)

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"https credentials", "fatal: https://user:pw@host/x.git", "fatal: https://***@host/x.git"},
		{"ssh user", "ssh://git@host/x", "ssh://***@host/x"},
		{"token only", "https://ghp_token@github.com/a/b", "https://***@github.com/a/b"},
		{"two urls", "a https://u:p@h1/x b http://v:q@h2/y", "a https://***@h1/x b http://***@h2/y"},
		{"no credentials", "https://github.com/a/b", "https://github.com/a/b"},
		{"scp style is untouched", "git@github.com:a/b.git", "git@github.com:a/b.git"},
		{"trims whitespace", "  \n message \n ", "message"},
		{"truncated", long, strings.Repeat("x", 2000) + "…"},
		{"empty", "", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := redact(tc.in); got != tc.want {
				t.Errorf("redact(%.60q) = %.80q, want %.80q", tc.in, got, tc.want)
			}
		})
	}
}

func TestPrepareRejectsInvalidInputBeforeTouchingDisk(t *testing.T) {
	cases := []struct {
		name    string
		source  string
		ref     string
		wantErr string
	}{
		{"empty source", "", "HEAD", "empty or invalid"},
		{"blank source", "   ", "HEAD", "empty or invalid"},
		{"option-like source", "-oops", "HEAD", "empty or invalid"},
		{"upload-pack injection", "--upload-pack=touch /tmp/pwned", "HEAD", "empty or invalid"},

		{"empty ref", "https://example.com/a/b", "", "ref must be"},
		{"bare branch name", "https://example.com/a/b", "main", "ref must be"},
		{"remote-tracking ref", "https://example.com/a/b", "refs/remotes/origin/main", "ref must be"},
		{"origin-prefixed ref", "https://example.com/a/b", "origin/main", "ref must be"},

		{"double dot", "https://example.com/a/b", "refs/heads/a..b", "invalid ref"},
		{"space", "https://example.com/a/b", "refs/heads/a b", "invalid ref"},
		{"lock suffix", "https://example.com/a/b", "refs/heads/x.lock", "invalid ref"},
		{"trailing slash", "https://example.com/a/b", "refs/heads/", "invalid ref"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, root := newService(t)

			_, err := s.Prepare(context.Background(), tc.source, tc.ref)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
			}

			if _, statErr := os.Stat(root); !errors.Is(statErr, os.ErrNotExist) {
				t.Errorf("workspace root was created despite invalid input: %v", statErr)
			}
		})
	}
}

// Prepare must only speak https, http, ssh, and git. Local transports can
// execute commands or read arbitrary local repositories.
func TestPrepareBlocksDangerousTransports(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}

	marker := filepath.Join(t.TempDir(), "pwned")

	sources := map[string]string{
		"ext transport": "ext::sh -c touch% " + marker,
		"file url":      "file://" + t.TempDir(),
		"local path":    t.TempDir(),
	}

	for name, source := range sources {
		t.Run(name, func(t *testing.T) {
			s, root := newService(t)

			_, err := s.Prepare(context.Background(), source, "HEAD")
			if err == nil {
				t.Fatal("expected the source to be rejected")
			}

			if _, statErr := os.Stat(marker); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("the ext transport executed a command: %v", statErr)
			}
			assertNoCacheState(t, root)
		})
	}
}

func TestPrepareErrorsDoNotLeakCredentials(t *testing.T) {
	s, root := newService(t)

	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	// Port 1 refuses connections immediately; nothing leaves the machine.
	_, err := s.Prepare(context.Background(), "https://user:s3cret@127.0.0.1:1/acme/widgets.git", "HEAD")
	if err == nil {
		t.Fatal("expected a connection failure")
	}

	if strings.Contains(err.Error(), "s3cret") {
		t.Errorf("credential in returned error: %v", err)
	}
	if strings.Contains(logs.String(), "s3cret") {
		t.Errorf("credential in debug logs:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), "git command failed") {
		t.Errorf("expected git diagnostics at debug level:\n%s", logs.String())
	}

	assertNoCacheState(t, root)
}

func TestPrepareHonorsCancelledContext(t *testing.T) {
	s, root := newService(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := s.Prepare(ctx, "https://127.0.0.1:1/acme/widgets.git", "HEAD")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}

	assertNoCacheState(t, root)

	// The lock must have been released: a later attempt may fail, but
	// not because the workspace is still "in use".
	_, err = s.Prepare(context.Background(), "https://127.0.0.1:1/acme/widgets.git", "HEAD")
	if err == nil || strings.Contains(err.Error(), "already in use") {
		t.Fatalf("lock was not released after cancellation: %v", err)
	}
}
