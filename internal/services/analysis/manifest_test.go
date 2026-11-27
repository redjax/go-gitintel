package analysis

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ingit.dev/redjax/go-gitintel/internal/services/runs"
)

func onlyRun(t *testing.T, dir string) runs.Manifest {
	t.Helper()

	list, err := runs.New(dir).List(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("recorded %d runs, want exactly 1", len(list))
	}
	return list[0]
}

func checkCommon(t *testing.T, m runs.Manifest, tool string, e *env) {
	t.Helper()

	if m.SchemaVersion != runs.SchemaVersion || !strings.Contains(m.ID, "-"+tool+"-") {
		t.Errorf("identity wrong: %+v", m)
	}
	if m.Tool != tool || m.Repository != e.repo.URL() || m.Ref != "HEAD" {
		t.Errorf("what was scanned is wrong: %+v", m)
	}
	if m.StartedAt.IsZero() || time.Since(m.StartedAt) > time.Minute || m.DurationMS < 0 {
		t.Errorf("timing wrong: started=%v duration=%dms", m.StartedAt, m.DurationMS)
	}
}

func TestGitleaksManifests(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)

	run := func(t *testing.T, tool fakeTool, mutate func(*GitleaksOptions)) (runs.Manifest, GitleaksResult, string, error) {
		t.Helper()

		exe, _ := tool.install(t)
		dir := filepath.Join(t.TempDir(), "runs")

		options := e.gitleaksOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
		options.RunsDir = dir
		if mutate != nil {
			mutate(&options)
		}

		result, err := RunGitleaks(ctx, options)
		return onlyRun(t, dir), result, exe, err
	}

	t.Run("a clean tree scan", func(t *testing.T) {
		m, result, exe, err := run(t, fakeTool{Name: "gitleaks"}, nil)
		if err != nil {
			t.Fatal(err)
		}

		checkCommon(t, m, "gitleaks", e)
		if m.Status != runs.StatusSuccess || m.Error != "" || m.Mode != "tree" || m.Format != "text" {
			t.Errorf("got %+v", m)
		}
		if m.ToolVersion != "v1.2.3" || m.ToolPath != exe || m.Commit != e.head() || m.HistoryCount != 0 {
			t.Errorf("got %+v", m)
		}
		if m.Workspace != result.WorkspacePath || m.Report != "" {
			t.Errorf("workspace=%q report=%q", m.Workspace, m.Report)
		}
	})

	t.Run("findings are recorded as findings, not errors", func(t *testing.T) {
		m, _, _, err := run(t, fakeTool{Name: "gitleaks", ExitCode: 2}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if m.Status != runs.StatusFindings || m.Error != "" {
			t.Errorf("got %+v", m)
		}
	})

	t.Run("a history scan records the mode and commit count", func(t *testing.T) {
		m, _, _, err := run(t, fakeTool{Name: "gitleaks"}, func(o *GitleaksOptions) { o.History = true })
		if err != nil {
			t.Fatal(err)
		}
		if m.Mode != "history" || m.HistoryCount != 4 || m.Status != runs.StatusSuccess {
			t.Errorf("got %+v", m)
		}
	})

	t.Run("the report path is recorded as an absolute path", func(t *testing.T) {
		work := t.TempDir()
		t.Chdir(work)

		m, _, _, err := run(t, fakeTool{Name: "gitleaks", ReportContent: "{}"}, func(o *GitleaksOptions) {
			o.Format = GitleaksFormatJSON
			o.ReportPath = filepath.Join("out", "leaks.json")
		})
		if err != nil {
			t.Fatal(err)
		}

		if !filepath.IsAbs(m.Report) || !samePath(t, m.Report, filepath.Join(work, "out", "leaks.json")) || m.Format != "json" {
			t.Errorf("report=%q format=%q", m.Report, m.Format)
		}
	})

	t.Run("a failed scan is an error that keeps what is known", func(t *testing.T) {
		m, _, exe, err := run(t, fakeTool{Name: "gitleaks", ExitCode: 1}, nil)
		if err == nil {
			t.Fatal("expected an error")
		}

		if m.Status != runs.StatusError || !strings.Contains(m.Error, "gitleaks exited with status 1") {
			t.Errorf("got %+v", m)
		}
		// Documents CURRENT behavior: gitleaks and osv-scanner keep the commit
		// and tool details on failure, while scc and git-sizer do not.
		if m.Commit != e.head() || m.ToolPath != exe {
			t.Errorf("commit=%q tool_path=%q", m.Commit, m.ToolPath)
		}
	})

	t.Run("a missing tool is recorded before anything was cloned", func(t *testing.T) {
		m, _, _, err := run(t, fakeTool{Name: "gitleaks"}, func(o *GitleaksOptions) {
			o.Executable = filepath.Join(t.TempDir(), "nope")
		})
		if err == nil {
			t.Fatal("expected an error")
		}

		if m.Status != runs.StatusError || !strings.Contains(m.Error, "locate configured gitleaks") {
			t.Errorf("got %+v", m)
		}
		if m.ToolPath != "" || m.Commit != "" || m.Workspace != "" {
			t.Errorf("a run that never started recorded details: %+v", m)
		}
	})
}

func TestGitSizerManifests(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)

	run := func(t *testing.T, tool fakeTool, mutate func(*GitSizerOptions)) (runs.Manifest, string, error) {
		t.Helper()

		exe, _ := tool.install(t)
		dir := filepath.Join(t.TempDir(), "runs")

		options := e.gitSizerOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
		options.RunsDir = dir
		if mutate != nil {
			mutate(&options)
		}

		_, err := RunGitSizer(ctx, options)
		return onlyRun(t, dir), exe, err
	}

	t.Run("a successful measurement", func(t *testing.T) {
		m, exe, err := run(t, fakeTool{Name: "git-sizer"}, nil)
		if err != nil {
			t.Fatal(err)
		}

		checkCommon(t, m, "git-sizer", e)
		if m.Status != runs.StatusSuccess || m.Mode != "history" || m.HistoryCount != 4 || m.Format != "table" {
			t.Errorf("got %+v", m)
		}
		if m.Commit != e.head() || m.ToolPath != exe || m.ToolVersion != "v1.2.3" || m.Workspace == "" {
			t.Errorf("got %+v", m)
		}
	})

	t.Run("the report path is recorded", func(t *testing.T) {
		report := filepath.Join(t.TempDir(), "size.json")

		m, _, err := run(t, fakeTool{Name: "git-sizer", Stdout: "{}"}, func(o *GitSizerOptions) {
			o.Format, o.ReportPath = GitSizerFormatJSON, report
		})
		if err != nil {
			t.Fatal(err)
		}
		if m.Report != report || m.Format != "json" {
			t.Errorf("report=%q format=%q", m.Report, m.Format)
		}
	})

	t.Run("a failure is an error", func(t *testing.T) {
		m, _, err := run(t, fakeTool{Name: "git-sizer", ExitCode: 3}, nil)
		if err == nil {
			t.Fatal("expected an error")
		}

		if m.Status != runs.StatusError || !strings.Contains(m.Error, "git-sizer exited with status 3") {
			t.Errorf("got %+v", m)
		}
		// Documents CURRENT behavior: a failed git-sizer run records no commit,
		// workspace, or tool details, because its result is only filled in on success.
		if m.Commit != "" || m.Workspace != "" || m.ToolPath != "" {
			t.Errorf("got %+v", m)
		}
	})
}

func TestOSVScannerManifests(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)

	run := func(t *testing.T, tool fakeTool) (runs.Manifest, error) {
		t.Helper()

		exe, _ := tool.install(t)
		dir := filepath.Join(t.TempDir(), "runs")

		options := e.osvOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
		options.RunsDir = dir

		_, err := RunOSVScanner(ctx, options)
		return onlyRun(t, dir), err
	}

	cases := []struct {
		name    string
		code    int
		status  string
		wantErr string
	}{
		{"clean", 0, runs.StatusSuccess, ""},
		{"vulnerabilities", 1, runs.StatusFindings, ""},
		{"no supported packages", 128, runs.StatusNoPackages, ""},
		{"an unexpected code", 5, runs.StatusError, "osv-scanner exited with status 5"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, err := run(t, fakeTool{Name: "osv-scanner", ExitCode: tc.code})
			if (err != nil) != (tc.wantErr != "") {
				t.Fatalf("err = %v", err)
			}

			checkCommon(t, m, "osv-scanner", e)
			if m.Status != tc.status || m.Mode != "tree" || m.Format != "table" {
				t.Errorf("got %+v", m)
			}
			if tc.wantErr != "" && !strings.Contains(m.Error, tc.wantErr) {
				t.Errorf("Error = %q, want it to mention %q", m.Error, tc.wantErr)
			}
			if tc.wantErr == "" && m.Error != "" {
				t.Errorf("Error = %q, want none", m.Error)
			}
		})
	}
}

func TestSCCManifests(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)

	run := func(t *testing.T, tool fakeTool, mutate func(*SCCOptions)) (runs.Manifest, error) {
		t.Helper()

		exe, _ := tool.install(t)
		dir := filepath.Join(t.TempDir(), "runs")

		options := e.sccOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
		options.RunsDir = dir
		if mutate != nil {
			mutate(&options)
		}

		_, err := RunSCC(ctx, options)
		return onlyRun(t, dir), err
	}

	t.Run("a successful scan", func(t *testing.T) {
		m, err := run(t, fakeTool{Name: "scc"}, nil)
		if err != nil {
			t.Fatal(err)
		}

		checkCommon(t, m, "scc", e)
		if m.Status != runs.StatusSuccess || m.Mode != "tree" || m.Format != "tabular" || m.Commit != e.head() {
			t.Errorf("got %+v", m)
		}
	})

	t.Run("a failure is an error", func(t *testing.T) {
		m, err := run(t, fakeTool{Name: "scc", ExitCode: 3}, nil)
		if err == nil {
			t.Fatal("expected an error")
		}

		if m.Status != runs.StatusError || !strings.Contains(m.Error, "scc exited with status 3") {
			t.Errorf("got %+v", m)
		}
		// Documents CURRENT behavior: a failed scc run records no commit or tool details.
		if m.Commit != "" || m.ToolPath != "" {
			t.Errorf("got %+v", m)
		}
	})

	t.Run("credentials in the repository URL never reach the manifest", func(t *testing.T) {
		m, err := run(t, fakeTool{Name: "scc"}, func(o *SCCOptions) {
			o.Repository = strings.Replace(e.repo.URL(), "http://", "http://user:s3cret@", 1)
		})
		if err != nil {
			t.Fatal(err)
		}

		if strings.Contains(m.Repository, "s3cret") || !strings.Contains(m.Repository, "***@") {
			t.Errorf("repository = %q", m.Repository)
		}
	})
}

func TestRunsAreListedNewestFirst(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)

	exe, _ := fakeTool{Name: "scc"}.install(t)
	dir := filepath.Join(t.TempDir(), "runs")

	options := e.sccOptions(exe, &bytes.Buffer{}, &bytes.Buffer{})
	options.RunsDir = dir

	for range 2 {
		if _, err := RunSCC(ctx, options); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}

	all, err := runs.New(dir).List(0)
	if err != nil || len(all) != 2 {
		t.Fatalf("List returned %d runs err=%v, want 2", len(all), err)
	}
	if !all[0].StartedAt.After(all[1].StartedAt) || all[0].ID == all[1].ID {
		t.Errorf("runs are not newest-first with distinct ids: %v / %v", all[0].ID, all[1].ID)
	}

	newest, err := runs.New(dir).List(1)
	if err != nil || len(newest) != 1 || newest[0].ID != all[0].ID {
		t.Errorf("List(1) = %+v err=%v", newest, err)
	}
}
