package analysis

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"ingit.dev/redjax/go-gitintel/internal/services/workspace"
)

func (e *env) sccOptions(exe string, stdout, stderr *bytes.Buffer) SCCOptions {
	return SCCOptions{
		WorkspaceRoot: e.root,
		Repository:    e.repo.URL(),
		Ref:           "HEAD",
		Executable:    exe,
		Format:        SCCFormatTabular,
		Stdout:        stdout,
		Stderr:        stderr,
	}
}

func TestRunSCC(t *testing.T) {
	ctx := context.Background()

	t.Run("runs scc inside the checkout and reports the result", func(t *testing.T) {
		e := newEnv(t)
		exe, log := fakeTool{Name: "scc", Stdout: "TABLE OUTPUT\n", Stderr: "a warning\n"}.install(t)

		var stdout, stderr bytes.Buffer
		result, err := RunSCC(ctx, e.sccOptions(exe, &stdout, &stderr))
		if err != nil {
			t.Fatal(err)
		}

		if stdout.String() != "TABLE OUTPUT\n" || stderr.String() != "a warning\n" {
			t.Errorf("stdout=%q stderr=%q", stdout.String(), stderr.String())
		}

		if result.Commit != e.head() || result.ToolPath != exe || result.ToolVersion != "v1.2.3" {
			t.Errorf("result = %+v", result)
		}

		inv := readInvocation(t, log)
		if !slices.Equal(inv.Args, []string{"--format", "tabular", "."}) {
			t.Errorf("args = %v", inv.Args)
		}
		if !samePath(t, inv.PWD, result.WorkspacePath) {
			t.Errorf("ran in %s, want the checkout %s", inv.PWD, result.WorkspacePath)
		}
	})

	t.Run("passes the json format through", func(t *testing.T) {
		e := newEnv(t)
		exe, log := fakeTool{Name: "scc", Stdout: "{}"}.install(t)

		options := e.sccOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
		options.Format = SCCFormatJSON

		if _, err := RunSCC(ctx, options); err != nil {
			t.Fatal(err)
		}
		if args := readInvocation(t, log).Args; !slices.Equal(args, []string{"--format", "json", "."}) {
			t.Errorf("args = %v", args)
		}
	})

	t.Run("a failing scc is an error and returns no result", func(t *testing.T) {
		e := newEnv(t)
		exe, _ := fakeTool{Name: "scc", ExitCode: 3}.install(t)

		result, err := RunSCC(ctx, e.sccOptions(exe, &bytes.Buffer{}, &bytes.Buffer{}))
		if err == nil || !strings.Contains(err.Error(), "scc exited with status 3") {
			t.Fatalf("err = %v", err)
		}
		if result != (SCCResult{}) {
			t.Errorf("result = %+v, want the zero value", result)
		}
	})

	t.Run("invalid options are rejected before anything runs", func(t *testing.T) {
		e := newEnv(t)
		exe, log := fakeTool{Name: "scc"}.install(t)

		bad := e.sccOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
		bad.Format = "xml"
		if _, err := RunSCC(ctx, bad); err == nil || !strings.Contains(err.Error(), "scc format must be") {
			t.Errorf("format: err = %v", err)
		}

		noWriters := e.sccOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
		noWriters.Stdout = nil
		noWriters.Stderr = nil
		if _, err := RunSCC(ctx, noWriters); err == nil || !strings.Contains(err.Error(), "output writers are required") {
			t.Errorf("writers: err = %v", err)
		}

		if exists(log) || exists(e.root) {
			t.Error("invalid options must not run the tool or create a workspace")
		}
	})

	t.Run("a missing tool is reported before any clone", func(t *testing.T) {
		e := newEnv(t)
		options := e.sccOptions(filepath.Join(t.TempDir(), "no-such-scc"), &bytes.Buffer{}, &bytes.Buffer{})

		_, err := RunSCC(ctx, options)
		if err == nil || !strings.Contains(err.Error(), "locate configured scc") {
			t.Fatalf("err = %v", err)
		}
		if exists(e.root) {
			t.Error("a workspace was created even though the tool could not be found")
		}
	})

	t.Run("a bad ref is reported and the tool never runs", func(t *testing.T) {
		e := newEnv(t)
		exe, log := fakeTool{Name: "scc"}.install(t)

		options := e.sccOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
		options.Ref = "main"

		_, err := RunSCC(ctx, options)
		if err == nil || !strings.Contains(err.Error(), "prepare workspace") {
			t.Fatalf("err = %v", err)
		}
		if exists(log) {
			t.Error("the tool ran without a checkout")
		}
	})

	t.Run("an already cancelled context does nothing", func(t *testing.T) {
		e := newEnv(t)
		exe, log := fakeTool{Name: "scc"}.install(t)

		cancelled, cancel := context.WithCancel(ctx)
		cancel()

		_, err := RunSCC(cancelled, e.sccOptions(exe, &bytes.Buffer{}, &bytes.Buffer{}))
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
		if exists(log) || exists(e.root) {
			t.Error("a cancelled run touched the tool or the workspace")
		}
	})

	t.Run("cancellation stops a running tool and releases the workspace", func(t *testing.T) {
		e := newEnv(t)
		slow, log := fakeTool{Name: "scc", Hang: true}.install(t)

		cancellable, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		cancelWhenStarted(t, log, cancel)

		start := time.Now()
		_, err := RunSCC(cancellable, e.sccOptions(slow, &bytes.Buffer{}, &bytes.Buffer{}))
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if time.Since(start) > 15*time.Second {
			t.Error("the hanging tool was not stopped promptly")
		}

		fast, _ := fakeTool{Name: "scc", Stdout: "ok"}.install(t)
		if _, err := RunSCC(ctx, e.sccOptions(fast, &bytes.Buffer{}, &bytes.Buffer{})); err != nil {
			t.Fatalf("the workspace was left locked after cancellation: %v", err)
		}
	})

	t.Run("a workspace in use elsewhere is reported", func(t *testing.T) {
		e := newEnv(t)
		exe, log := fakeTool{Name: "scc"}.install(t)

		service, err := workspace.New(e.root)
		if err != nil {
			t.Fatal(err)
		}
		held, err := service.Prepare(ctx, e.repo.URL(), "HEAD")
		if err != nil {
			t.Fatal(err)
		}

		_, err = RunSCC(ctx, e.sccOptions(exe, &bytes.Buffer{}, &bytes.Buffer{}))
		if err == nil || !strings.Contains(err.Error(), "already in use") {
			t.Fatalf("err = %v", err)
		}
		if exists(log) {
			t.Error("the tool ran against a workspace it could not lock")
		}

		if err := held.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := RunSCC(ctx, e.sccOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})); err != nil {
			t.Fatalf("Run after the lock was released: %v", err)
		}
	})

	t.Run("a run that cannot be recorded still succeeds", func(t *testing.T) {
		e := newEnv(t)
		exe, _ := fakeTool{Name: "scc", Stdout: "ok"}.install(t)
		logs := captureLogs(t)

		notADirectory := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(notADirectory, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}

		options := e.sccOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
		options.RunsDir = notADirectory

		if _, err := RunSCC(ctx, options); err != nil {
			t.Fatalf("a recording failure must not fail the scan: %v", err)
		}
		if !strings.Contains(logs.String(), "could not record run") {
			t.Errorf("the recording failure was not logged:\n%s", logs.String())
		}
	})

	t.Run("without a runs directory nothing is recorded", func(t *testing.T) {
		e := newEnv(t)
		exe, _ := fakeTool{Name: "scc", Stdout: "ok"}.install(t)
		logs := captureLogs(t)

		if _, err := RunSCC(ctx, e.sccOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(logs.String(), "recorded run") {
			t.Error("a run was recorded although RunsDir is empty")
		}
	})
}
