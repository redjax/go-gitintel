package analysis

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func (e *env) gitSizerOptions(exe string, stdout, stderr *bytes.Buffer) GitSizerOptions {
	return GitSizerOptions{
		WorkspaceRoot: e.root,
		Repository:    e.repo.URL(),
		Ref:           "HEAD",
		Executable:    exe,
		Format:        GitSizerFormatTable,
		Stdout:        stdout,
		Stderr:        stderr,
	}
}

func TestRunGitSizerArguments(t *testing.T) {
	e := newEnv(t) // one served repository shared by every case

	cases := []struct {
		name   string
		mutate func(*GitSizerOptions)
		want   []string
	}{
		{"table", func(*GitSizerOptions) {}, []string{"--no-progress"}},
		{"verbose table", func(o *GitSizerOptions) { o.Verbose = true }, []string{"--no-progress", "--verbose"}},
		{"json", func(o *GitSizerOptions) { o.Format = GitSizerFormatJSON },
			[]string{"--no-progress", "--json", "--json-version=2", "--verbose"}},
		{"json ignores the verbose flag", func(o *GitSizerOptions) { o.Format, o.Verbose = GitSizerFormatJSON, true },
			[]string{"--no-progress", "--json", "--json-version=2", "--verbose"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exe, log := fakeTool{Name: "git-sizer"}.install(t)

			options := e.gitSizerOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
			tc.mutate(&options)

			if _, err := RunGitSizer(context.Background(), options); err != nil {
				t.Fatal(err)
			}
			if got := readInvocation(t, log).Args; !slices.Equal(got, tc.want) {
				t.Errorf("args = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRunGitSizerUsesAnIsolatedRepository(t *testing.T) {
	e := newEnv(t)
	exe, log := fakeTool{Name: "git-sizer", Stdout: "TABLE\n", Probe: strings.Join([]string{
		`git rev-parse --is-bare-repository >> "$LOG"`,
		`git rev-parse refs/heads/main >> "$LOG"`,
		`git rev-list --count refs/heads/main >> "$LOG"`,
	}, "\n")}.install(t)

	stdout := &bytes.Buffer{}
	result, err := RunGitSizer(context.Background(), e.gitSizerOptions(exe, stdout, &bytes.Buffer{}))
	if err != nil {
		t.Fatal(err)
	}

	inv := readInvocation(t, log)
	if want := []string{"true", e.head(), "4"}; !slices.Equal(inv.Extra, want) {
		t.Errorf("repository state during the run = %v, want %v", inv.Extra, want)
	}

	workspace, err := filepath.EvalSymlinks(result.WorkspacePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(inv.PWD, workspace) {
		t.Errorf("git-sizer ran inside the checkout (%s)", inv.PWD)
	}
	if !strings.HasPrefix(filepath.Base(inv.PWD), "gitintel-sizer-") {
		t.Errorf("git-sizer ran in %s, want a temporary repository", inv.PWD)
	}
	if exists(inv.PWD) {
		t.Error("the temporary repository was not removed")
	}

	if stdout.String() != "TABLE\n" {
		t.Errorf("stdout = %q", stdout.String())
	}
	if result.Commit != e.head() || result.Commits != 4 || result.ToolVersion != "v1.2.3" || result.ToolPath != exe {
		t.Errorf("result = %+v", result)
	}

	// git-sizer needs the whole history, and the checkout keeps it.
	if got := gitIn(t, result.WorkspacePath, "rev-parse", "--is-shallow-repository"); got != "false" {
		t.Errorf("is-shallow-repository = %q after the run", got)
	}
}

func TestRunGitSizerCountsTheRequestedBranch(t *testing.T) {
	e := newEnv(t)
	e.repo.Git("checkout", "-q", "-b", "dev")
	e.repo.Commit("dev one", map[string]string{"dev1.txt": "1"})
	devTip := e.repo.Commit("dev two", map[string]string{"dev2.txt": "2"})
	e.repo.Git("checkout", "-q", "main")
	e.repo.Sync()

	exe, log := fakeTool{Name: "git-sizer", Probe: `git rev-list --count refs/heads/main >> "$LOG"`}.install(t)

	options := e.gitSizerOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
	options.Ref = "refs/heads/dev"

	result, err := RunGitSizer(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}

	if result.Commit != devTip || result.Commits != 6 {
		t.Errorf("result = %+v, want commit %s with 6 commits", result, devTip)
	}
	if got := readInvocation(t, log).Extra; !slices.Equal(got, []string{"6"}) {
		t.Errorf("the isolated repository exposed %v commits, want [6]", got)
	}
}

func TestRunGitSizerReports(t *testing.T) {
	ctx := context.Background()

	t.Run("the report receives the output and the console stays empty", func(t *testing.T) {
		e := newEnv(t)
		work := t.TempDir()
		t.Chdir(work)

		exe, _ := fakeTool{Name: "git-sizer", Stdout: `{"stats":1}`}.install(t)

		stdout := &bytes.Buffer{}
		options := e.gitSizerOptions(exe, stdout, &bytes.Buffer{})
		options.Format = GitSizerFormatJSON
		options.ReportPath = filepath.Join("out", "size.json")

		if _, err := RunGitSizer(ctx, options); err != nil {
			t.Fatal(err)
		}

		report := filepath.Join(work, "out", "size.json")
		if got := readFile(t, report); got != `{"stats":1}` {
			t.Errorf("report = %q", got)
		}
		if stdout.Len() != 0 {
			t.Errorf("console output = %q, want none", stdout.String())
		}

		info, err := os.Stat(report)
		if err != nil || info.Mode().Perm()&0o077 != 0 {
			t.Errorf("report mode = %v err=%v, want owner-only", info.Mode(), err)
		}
	})

	t.Run("a failing tool leaves no report and no temporary repository", func(t *testing.T) {
		e := newEnv(t)
		exe, log := fakeTool{Name: "git-sizer", ExitCode: 3, Stdout: "partial"}.install(t)
		report := filepath.Join(t.TempDir(), "size.txt")

		options := e.gitSizerOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
		options.ReportPath = report

		result, err := RunGitSizer(ctx, options)
		if err == nil || !strings.Contains(err.Error(), "git-sizer exited with status 3") {
			t.Fatalf("err = %v", err)
		}
		if exists(report) {
			t.Error("a partial report was left behind")
		}
		if result != (GitSizerResult{}) {
			t.Errorf("result = %+v, want the zero value", result)
		}
		if exists(readInvocation(t, log).PWD) {
			t.Error("the temporary repository was not removed after a failure")
		}
	})

	t.Run("a bad ref leaves no report behind", func(t *testing.T) {
		e := newEnv(t)
		exe, log := fakeTool{Name: "git-sizer"}.install(t)
		report := filepath.Join(t.TempDir(), "size.txt")

		options := e.gitSizerOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
		options.Ref = "main"
		options.ReportPath = report

		_, err := RunGitSizer(ctx, options)
		if err == nil || !strings.Contains(err.Error(), "prepare workspace") {
			t.Fatalf("err = %v", err)
		}
		if exists(report) {
			t.Error("an empty report was left behind after a failed checkout")
		}
		if exists(log) {
			t.Error("the tool ran without a checkout")
		}
	})
}

func TestRunGitSizerRejectsInvalidOptions(t *testing.T) {
	e := newEnv(t)
	exe, log := fakeTool{Name: "git-sizer"}.install(t)

	cases := []struct {
		name    string
		mutate  func(*GitSizerOptions)
		wantErr string
	}{
		{"unknown format", func(o *GitSizerOptions) { o.Format = "xml" }, "git-sizer format must be"},
		{"empty format", func(o *GitSizerOptions) { o.Format = "" }, "git-sizer format must be"},
		{"no writers", func(o *GitSizerOptions) { o.Stdout, o.Stderr = nil, nil }, "output writers are required"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			options := e.gitSizerOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
			tc.mutate(&options)

			_, err := RunGitSizer(context.Background(), options)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
			}
		})
	}

	if exists(log) || exists(e.root) {
		t.Error("invalid options must not run the tool or create a workspace")
	}
}
