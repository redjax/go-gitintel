package analysis

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ingit.dev/redjax/go-gitintel/internal/services/workspace"
)

type scanner struct {
	name string
	run  func(ctx context.Context, e *env, exe, ref, runsDir string) error
}

func scanners() []scanner {
	return []scanner{
		{"scc", func(ctx context.Context, e *env, exe, ref, runsDir string) error {
			_, err := RunSCC(ctx, SCCOptions{
				WorkspaceRoot: e.root, Repository: e.repo.URL(), Ref: ref, Executable: exe,
				Format: SCCFormatTabular, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, RunsDir: runsDir,
			})
			return err
		}},
		{"gitleaks", func(ctx context.Context, e *env, exe, ref, runsDir string) error {
			_, err := RunGitleaks(ctx, GitleaksOptions{
				WorkspaceRoot: e.root, Repository: e.repo.URL(), Ref: ref, Executable: exe,
				Format: GitleaksFormatText, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, RunsDir: runsDir,
			})
			return err
		}},
		{"git-sizer", func(ctx context.Context, e *env, exe, ref, runsDir string) error {
			_, err := RunGitSizer(ctx, GitSizerOptions{
				WorkspaceRoot: e.root, Repository: e.repo.URL(), Ref: ref, Executable: exe,
				Format: GitSizerFormatTable, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, RunsDir: runsDir,
			})
			return err
		}},
		{"osv-scanner", func(ctx context.Context, e *env, exe, ref, runsDir string) error {
			_, err := RunOSVScanner(ctx, OSVScannerOptions{
				WorkspaceRoot: e.root, Repository: e.repo.URL(), Ref: ref, Executable: exe,
				Format: OSVFormatTable, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, RunsDir: runsDir,
			})
			return err
		}},
	}
}

// readTree concatenates every regular file under dir, so assertions do not
// depend on how run manifests are laid out.
func readTree(t *testing.T, dir string) string {
	t.Helper()

	var all strings.Builder
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			all.Write(data)
			all.WriteString("\n")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return all.String()
}

// scc is covered in detail by scc_test.go, so the shared checks skip it.
func TestScannersCommonBehavior(t *testing.T) {
	ctx := context.Background()

	for _, s := range scanners()[1:] {
		t.Run(s.name, func(t *testing.T) {
			t.Run("a missing tool is reported before any clone", func(t *testing.T) {
				e := newEnv(t)

				err := s.run(ctx, e, filepath.Join(t.TempDir(), "missing"), "HEAD", "")
				if err == nil || !strings.Contains(err.Error(), "locate configured "+s.name) {
					t.Fatalf("err = %v", err)
				}
				if exists(e.root) {
					t.Error("a workspace was created even though the tool could not be found")
				}
			})

			t.Run("a bad ref is reported and the tool never runs", func(t *testing.T) {
				e := newEnv(t)
				exe, log := fakeTool{Name: s.name}.install(t)

				err := s.run(ctx, e, exe, "main", "")
				if err == nil || !strings.Contains(err.Error(), "prepare workspace") {
					t.Fatalf("err = %v", err)
				}
				if exists(log) {
					t.Error("the tool ran without a checkout")
				}
			})

			t.Run("an already cancelled context does nothing", func(t *testing.T) {
				e := newEnv(t)
				exe, log := fakeTool{Name: s.name}.install(t)

				cancelled, cancel := context.WithCancel(ctx)
				cancel()

				if err := s.run(cancelled, e, exe, "HEAD", ""); !errors.Is(err, context.Canceled) {
					t.Fatalf("err = %v", err)
				}
				if exists(log) || exists(e.root) {
					t.Error("a cancelled run touched the tool or the workspace")
				}
			})

			t.Run("cancellation stops a running tool and releases the workspace", func(t *testing.T) {
				e := newEnv(t)
				slow, log := fakeTool{Name: s.name, Hang: true}.install(t)

				// The generous timeout is only a safety net; the test cancels
				// the moment the tool has started.
				cancellable, cancel := context.WithTimeout(ctx, 30*time.Second)
				defer cancel()
				cancelWhenStarted(t, log, cancel)

				start := time.Now()
				if err := s.run(cancellable, e, slow, "HEAD", ""); !errors.Is(err, context.Canceled) {
					t.Fatalf("err = %v, want context.Canceled", err)
				}
				if time.Since(start) > 15*time.Second {
					t.Error("the hanging tool was not stopped promptly")
				}

				fast, _ := fakeTool{Name: s.name}.install(t)
				if err := s.run(ctx, e, fast, "HEAD", ""); err != nil {
					t.Fatalf("the workspace was left locked after cancellation: %v", err)
				}
			})

			t.Run("a workspace in use elsewhere is reported", func(t *testing.T) {
				e := newEnv(t)
				exe, log := fakeTool{Name: s.name}.install(t)

				service, err := workspace.New(e.root)
				if err != nil {
					t.Fatal(err)
				}
				held, err := service.Prepare(ctx, e.repo.URL(), "HEAD")
				if err != nil {
					t.Fatal(err)
				}

				err = s.run(ctx, e, exe, "HEAD", "")
				if err == nil || !strings.Contains(err.Error(), "already in use") {
					t.Fatalf("err = %v", err)
				}
				if exists(log) {
					t.Error("the tool ran against a workspace it could not lock")
				}

				if err := held.Close(); err != nil {
					t.Fatal(err)
				}
				if err := s.run(ctx, e, exe, "HEAD", ""); err != nil {
					t.Fatalf("run after the lock was released: %v", err)
				}
			})

			t.Run("a run that cannot be recorded still succeeds", func(t *testing.T) {
				e := newEnv(t)
				exe, _ := fakeTool{Name: s.name}.install(t)
				logs := captureLogs(t)

				notADirectory := filepath.Join(t.TempDir(), "file")
				if err := os.WriteFile(notADirectory, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}

				if err := s.run(ctx, e, exe, "HEAD", notADirectory); err != nil {
					t.Fatalf("a recording failure must not fail the scan: %v", err)
				}
				if !strings.Contains(logs.String(), "could not record run") {
					t.Errorf("the recording failure was not logged:\n%s", logs.String())
				}
			})
		})
	}
}

// The assertions here avoid field names on purpose; they only check that the
// facts a manifest must hold are present somewhere under the runs directory.
func TestRunsAreRecorded(t *testing.T) {
	ctx := context.Background()

	for _, s := range scanners() {
		t.Run(s.name, func(t *testing.T) {
			e := newEnv(t)

			runsDir := filepath.Join(t.TempDir(), "runs")
			if err := os.MkdirAll(runsDir, 0o700); err != nil {
				t.Fatal(err)
			}

			good, _ := fakeTool{Name: s.name, Stdout: "ok"}.install(t)
			if err := s.run(ctx, e, good, "HEAD", runsDir); err != nil {
				t.Fatal(err)
			}

			recorded := readTree(t, runsDir)
			if !strings.Contains(recorded, s.name) || !strings.Contains(recorded, e.head()) {
				t.Errorf("the run record is missing the tool name or commit:\n%s", recorded)
			}
			if strings.Contains(recorded, "exited with status 3") {
				t.Fatal("a successful run recorded an error")
			}

			bad, _ := fakeTool{Name: s.name, ExitCode: 3}.install(t)
			if err := s.run(ctx, e, bad, "HEAD", runsDir); err == nil {
				t.Fatal("expected the failing tool to fail the run")
			}

			if recorded := readTree(t, runsDir); !strings.Contains(recorded, "exited with status 3") {
				t.Errorf("the failed run was not recorded with its error:\n%s", recorded)
			}
		})
	}
}
