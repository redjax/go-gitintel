// Package gitserver serves local repositories over smart HTTP so tests can
// exercise real clones without loosening the production transport rules.
package gitserver

import (
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// IsolateGit keeps the host's git configuration, credentials, and proxies out
// of a test and sets a commit identity. It skips the test when git is missing.
func IsolateGit(t *testing.T) {
	t.Helper()

	if runtime.GOOS == "windows" {
		t.Skip("git fixtures are not supported on windows")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}

	home := t.TempDir()
	for key, value := range map[string]string{
		"HOME":                home,
		"USERPROFILE":         home,
		"XDG_CONFIG_HOME":     filepath.Join(home, ".config"),
		"GIT_CONFIG_GLOBAL":   os.DevNull,
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_TERMINAL_PROMPT": "0",
		"NO_PROXY":            "*",
		"no_proxy":            "*",
		"GIT_AUTHOR_NAME":     "Test Author",
		"GIT_AUTHOR_EMAIL":    "author@example.com",
		"GIT_COMMITTER_NAME":  "Test Committer",
		"GIT_COMMITTER_EMAIL": "committer@example.com",
	} {
		t.Setenv(key, value)
	}
}

// Server hosts bare repositories under <root>/<name>.git over HTTP.
type Server struct {
	t      *testing.T
	root   string // bare repositories served over HTTP
	base   string // working repositories the test edits
	server *httptest.Server
}

// Start launches the server. The test is skipped if git-http-backend is unavailable.
func Start(t *testing.T) *Server {
	t.Helper()
	IsolateGit(t)

	out, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Skipf("cannot locate git's exec path: %v", err)
	}

	backend := filepath.Join(strings.TrimSpace(string(out)), "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		t.Skipf("git-http-backend not found at %s", backend)
	}

	s := &Server{t: t, root: t.TempDir(), base: t.TempDir()}

	s.server = httptest.NewServer(&cgi.Handler{
		Path: backend,
		Env: []string{
			"GIT_PROJECT_ROOT=" + s.root,
			"GIT_HTTP_EXPORT_ALL=1",
			"HOME=" + os.Getenv("HOME"),
			"GIT_CONFIG_GLOBAL=" + os.DevNull,
			"GIT_CONFIG_NOSYSTEM=1",
		},
	})
	t.Cleanup(s.server.Close)

	return s
}

// URL returns the clone URL a repository will have, even before it exists.
func (s *Server) URL(name string) string {
	return s.server.URL + "/" + name + ".git"
}

// Repo is a working repository mirrored into the served bare repository.
type Repo struct {
	s    *Server
	name string
	work string
	bare string
}

// NewRepo creates an empty repository whose default branch is main.
func (s *Server) NewRepo(name string) *Repo {
	s.t.Helper()

	r := &Repo{
		s:    s,
		name: name,
		work: filepath.Join(s.base, name),
		bare: filepath.Join(s.root, name+".git"),
	}

	for _, dir := range []string{r.work, r.bare} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			s.t.Fatal(err)
		}
	}

	run(s.t, r.work, "init", "-q")
	run(s.t, r.work, "symbolic-ref", "HEAD", "refs/heads/main")
	run(s.t, r.bare, "init", "-q", "--bare")
	run(s.t, r.bare, "symbolic-ref", "HEAD", "refs/heads/main")

	return r
}

func (r *Repo) URL() string { return r.s.URL(r.name) }

// Git runs git in the working repository. Call Sync afterwards if the command
// changed refs (branches, tags, HEAD) without going through Commit.
func (r *Repo) Git(args ...string) string {
	r.s.t.Helper()
	return run(r.s.t, r.work, args...)
}

// CommitLocal writes files and commits them without publishing. Call Sync
// once when you are done making commits.
func (r *Repo) CommitLocal(message string, files map[string]string) string {
	r.s.t.Helper()

	for name, content := range files {
		path := filepath.Join(r.work, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			r.s.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			r.s.t.Fatal(err)
		}
	}

	r.Git("add", "-A")
	r.Git("commit", "-q", "--allow-empty", "-m", message)

	return r.Git("rev-parse", "HEAD")
}

// Commit writes files, commits them, publishes everything, and returns the commit ID.
func (r *Repo) Commit(message string, files map[string]string) string {
	r.s.t.Helper()

	sha := r.CommitLocal(message, files)
	r.Sync()
	return sha
}

// Sync mirrors every ref (including deletions and forced updates) to the
// served repository and points its HEAD at the working repository's branch.
func (r *Repo) Sync() {
	r.s.t.Helper()

	// Point the served HEAD at the working branch first, so a push that
	// deletes the previously served default branch is not refused.
	head := r.Git("symbolic-ref", "HEAD")
	run(r.s.t, r.bare, "symbolic-ref", "HEAD", head)

	r.Git("push", "-q", "--mirror", r.bare)
}

func run(t *testing.T, dir string, args ...string) string {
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
