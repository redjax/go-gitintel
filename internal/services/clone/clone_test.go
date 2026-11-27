package clone

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ingit.dev/redjax/go-gitintel/internal/services/workspace"
	"ingit.dev/redjax/go-gitintel/internal/testutil/gitserver"
)

func within(t *testing.T, root, path string) {
	t.Helper()

	rel, err := filepath.Rel(root, path)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		t.Errorf("path %q is not inside workspace root %q", path, root)
	}
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()

	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buf
}

func TestRunClonesAndReleasesTheLock(t *testing.T) {
	srv := gitserver.Start(t)
	repo := srv.NewRepo("widgets")
	c1 := repo.Commit("one", map[string]string{"a.txt": "one"})

	root := filepath.Join(t.TempDir(), "ws")
	options := Options{WorkspaceRoot: root, Repository: repo.URL(), Ref: "HEAD"}

	first, err := Run(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}

	if first.Commit != c1 {
		t.Errorf("Commit = %s, want %s", first.Commit, c1)
	}
	within(t, root, first.Path)

	data, err := os.ReadFile(filepath.Join(first.Path, "a.txt"))
	if err != nil || string(data) != "one" {
		t.Errorf("a.txt = %q err=%v", data, err)
	}

	// The lock must be released, so a second Run refreshes the same cache entry.
	c2 := repo.Commit("two", map[string]string{"a.txt": "two"})

	second, err := Run(context.Background(), options)
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if second.Path != first.Path || second.Commit != c2 {
		t.Errorf("second = %+v, want path %s commit %s", second, first.Path, c2)
	}
}

func TestRunCheckoutsEachRefSeparately(t *testing.T) {
	srv := gitserver.Start(t)
	repo := srv.NewRepo("widgets")
	c1 := repo.Commit("one", map[string]string{"a.txt": "one"})
	repo.Git("tag", "v1")
	c2 := repo.Commit("two", map[string]string{"a.txt": "two"})
	repo.Git("checkout", "-q", "-b", "dev")
	c3 := repo.Commit("dev", map[string]string{"dev.txt": "d"})
	repo.Git("checkout", "-q", "main")
	repo.Sync()

	root := filepath.Join(t.TempDir(), "ws")

	cases := []struct {
		ref  string
		want string
	}{
		{"HEAD", c2},
		{"refs/heads/main", c2},
		{"refs/heads/dev", c3},
		{"refs/tags/v1", c1},
	}

	paths := map[string]bool{}
	for _, tc := range cases {
		got, err := Run(context.Background(), Options{WorkspaceRoot: root, Repository: repo.URL(), Ref: tc.ref})
		if err != nil {
			t.Fatalf("%s: %v", tc.ref, err)
		}
		if got.Commit != tc.want {
			t.Errorf("%s: Commit = %s, want %s", tc.ref, got.Commit, tc.want)
		}
		paths[got.Path] = true
	}

	if len(paths) != len(cases) {
		t.Errorf("each ref must get its own cache directory, got %d distinct paths", len(paths))
	}
}

func TestRunErrorsAreReturnedWithAZeroResult(t *testing.T) {
	srv := gitserver.Start(t)
	repo := srv.NewRepo("widgets")
	repo.Commit("one", map[string]string{"a.txt": "one"})

	cases := []struct {
		name    string
		options Options
		wantErr string
	}{
		{"empty workspace root", Options{Repository: repo.URL(), Ref: "HEAD"}, "must not be empty"},
		{"empty repository", Options{WorkspaceRoot: t.TempDir(), Ref: "HEAD"}, "empty or invalid"},
		{"option-like repository", Options{WorkspaceRoot: t.TempDir(), Repository: "--upload-pack=evil", Ref: "HEAD"}, "empty or invalid"},
		{"bare branch name", Options{WorkspaceRoot: t.TempDir(), Repository: repo.URL(), Ref: "main"}, "ref must be"},
		{"empty ref", Options{WorkspaceRoot: t.TempDir(), Repository: repo.URL()}, "ref must be"},
		{"repository missing on the server", Options{WorkspaceRoot: t.TempDir(), Repository: srv.URL("missing"), Ref: "HEAD"}, "clone repository"},
		{"nothing is listening", Options{WorkspaceRoot: t.TempDir(), Repository: "http://127.0.0.1:1/x.git", Ref: "HEAD"}, "clone repository"},
		{"ref does not exist", Options{WorkspaceRoot: t.TempDir(), Repository: repo.URL(), Ref: "refs/heads/nope"}, "fetch repository"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Run(context.Background(), tc.options)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
			}
			if got != (Result{}) {
				t.Errorf("a failed Run must return a zero Result, got %+v", got)
			}
		})
	}
}

func TestRunRecoversAfterAFailedAttempt(t *testing.T) {
	srv := gitserver.Start(t)

	root := filepath.Join(t.TempDir(), "ws")
	options := Options{WorkspaceRoot: root, Repository: srv.URL("later"), Ref: "HEAD"}

	if _, err := Run(context.Background(), options); err == nil {
		t.Fatal("expected the clone to fail before the repository exists")
	}

	// The lock must have been released and no partial state left behind.
	repo := srv.NewRepo("later")
	head := repo.Commit("one", map[string]string{"a.txt": "one"})

	got, err := Run(context.Background(), options)
	if err != nil {
		t.Fatalf("retry after failure: %v", err)
	}
	if got.Commit != head {
		t.Errorf("Commit = %s, want %s", got.Commit, head)
	}
}

func TestRunFailsWhileAnotherProcessHoldsTheWorkspace(t *testing.T) {
	srv := gitserver.Start(t)
	repo := srv.NewRepo("widgets")
	repo.Commit("one", map[string]string{"a.txt": "one"})

	root := filepath.Join(t.TempDir(), "ws")
	options := Options{WorkspaceRoot: root, Repository: repo.URL(), Ref: "HEAD"}

	service, err := workspace.New(root)
	if err != nil {
		t.Fatal(err)
	}

	held, err := service.Prepare(context.Background(), options.Repository, options.Ref)
	if err != nil {
		t.Fatal(err)
	}

	_, err = Run(context.Background(), options)
	if err == nil || !strings.Contains(err.Error(), "already in use") {
		t.Fatalf("err = %v, want an in-use error", err)
	}

	if err := held.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := Run(context.Background(), options); err != nil {
		t.Fatalf("Run after the lock was released: %v", err)
	}
}

func TestRunHonorsCancellation(t *testing.T) {
	srv := gitserver.Start(t)
	repo := srv.NewRepo("widgets")
	repo.Commit("one", map[string]string{"a.txt": "one"})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	root := filepath.Join(t.TempDir(), "ws")
	_, err := Run(ctx, Options{WorkspaceRoot: root, Repository: repo.URL(), Ref: "HEAD"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}

	// Cancellation must not leave the workspace locked.
	if _, err := Run(context.Background(), Options{WorkspaceRoot: root, Repository: repo.URL(), Ref: "HEAD"}); err != nil {
		t.Fatalf("Run after cancellation: %v", err)
	}
}

func TestRunWithoutGitInstalled(t *testing.T) {
	gitserver.IsolateGit(t)
	t.Setenv("PATH", t.TempDir())

	_, err := Run(context.Background(), Options{
		WorkspaceRoot: t.TempDir(),
		Repository:    "https://example.com/a/b",
		Ref:           "HEAD",
	})
	if err == nil || !strings.Contains(err.Error(), "git executable was not found") {
		t.Fatalf("err = %v", err)
	}
}

// The default config uses a relative workspace root.
func TestRunResolvesARelativeWorkspaceRoot(t *testing.T) {
	srv := gitserver.Start(t)
	repo := srv.NewRepo("widgets")
	repo.Commit("one", map[string]string{"a.txt": "one"})

	t.Chdir(t.TempDir())

	got, err := Run(context.Background(), Options{
		WorkspaceRoot: ".gitintel/workspaces",
		Repository:    repo.URL(),
		Ref:           "HEAD",
	})
	if err != nil {
		t.Fatal(err)
	}

	if !filepath.IsAbs(got.Path) {
		t.Errorf("Path %q should be absolute", got.Path)
	}
	if !strings.Contains(filepath.ToSlash(got.Path), ".gitintel/workspaces/") {
		t.Errorf("Path %q is not under the relative root", got.Path)
	}
}

func TestRunLogsAReadyMessage(t *testing.T) {
	srv := gitserver.Start(t)
	repo := srv.NewRepo("widgets")
	head := repo.Commit("one", map[string]string{"a.txt": "one"})

	logs := captureLogs(t)

	got, err := Run(context.Background(), Options{
		WorkspaceRoot: filepath.Join(t.TempDir(), "ws"),
		Repository:    repo.URL(),
		Ref:           "HEAD",
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"repository ready", "commit=" + head, got.Path} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("logs do not mention %q:\n%s", want, logs.String())
		}
	}
}

func TestRunNeverStoresCredentialsInMetadataOrLogs(t *testing.T) {
	srv := gitserver.Start(t)
	repo := srv.NewRepo("widgets")
	repo.Commit("one", map[string]string{"a.txt": "one"})

	logs := captureLogs(t)

	root := filepath.Join(t.TempDir(), "ws")
	withCredentials := strings.Replace(repo.URL(), "http://", "http://user:s3cret@", 1)

	if _, err := Run(context.Background(), Options{
		WorkspaceRoot: root,
		Repository:    withCredentials,
		Ref:           "HEAD",
	}); err != nil {
		t.Fatal(err)
	}

	if strings.Contains(logs.String(), "s3cret") {
		t.Errorf("credential leaked into logs:\n%s", logs.String())
	}

	files, err := os.ReadDir(filepath.Join(root, ".metadata"))
	if err != nil || len(files) != 1 {
		t.Fatalf("metadata files: %v err=%v", files, err)
	}

	data, err := os.ReadFile(filepath.Join(root, ".metadata", files[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "s3cret") {
		t.Errorf("credential leaked into metadata:\n%s", data)
	}
	if !strings.Contains(string(data), "widgets.git") {
		t.Errorf("metadata label should still identify the repository:\n%s", data)
	}
}
