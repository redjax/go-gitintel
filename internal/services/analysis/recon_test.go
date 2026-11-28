package analysis

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func (e *env) reconOptions(tools []string, settings map[string]ReconToolSettings) ReconOptions {
	return ReconOptions{
		WorkspaceRoot: e.root,
		Repository:    e.repo.URL(),
		Ref:           "HEAD",
		Tools:         tools,
		Format:        ReconFormatText,
		Settings:      settings,
		Stdout:        &bytes.Buffer{},
		Stderr:        &bytes.Buffer{},
	}
}

// installRecon installs one fake executable per tool and returns the settings
// that point at them, plus each tool's invocation log.
func installRecon(t *testing.T, fakes map[string]fakeTool) (map[string]ReconToolSettings, map[string]string) {
	t.Helper()

	settings := map[string]ReconToolSettings{}
	logs := map[string]string{}

	for name, fake := range fakes {
		fake.Name = name
		exe, log := fake.install(t)
		settings[name] = ReconToolSettings{Path: exe}
		logs[name] = log
	}

	return settings, logs
}

func stepStatuses(result ReconResult) map[string]ReconStatus {
	statuses := map[string]ReconStatus{}
	for _, step := range result.Steps {
		statuses[step.Tool] = step.Status
	}
	return statuses
}

func TestReconRunsEveryToolAgainstOneCheckout(t *testing.T) {
	e := newEnv(t)
	names := []string{"scc", "gitleaks", "osv-scanner", "trivy"}

	fakes := map[string]fakeTool{}
	for _, name := range names {
		fakes[name] = fakeTool{}
	}
	settings, logs := installRecon(t, fakes)

	result, err := RunRecon(context.Background(), e.reconOptions(names, settings))
	if err != nil {
		t.Fatal(err)
	}

	if result.Commit != e.head() {
		t.Errorf("commit = %s, want %s", result.Commit, e.head())
	}

	for i, name := range names {
		if result.Steps[i].Tool != name || result.Steps[i].Status != ReconOK {
			t.Errorf("step %d = %+v", i, result.Steps[i])
		}

		inv := readInvocation(t, logs[name])
		if !samePath(t, inv.PWD, result.Workspace) {
			t.Errorf("%s ran in %s, want the shared checkout %s", name, inv.PWD, result.Workspace)
		}
	}
}

func TestReconReportsStatusesAndContinuesAfterAFailure(t *testing.T) {
	e := newEnv(t)
	names := []string{"scc", "gitleaks", "osv-scanner", "trivy"}

	settings, _ := installRecon(t, map[string]fakeTool{
		"scc":         {ExitCode: 3},
		"gitleaks":    {ExitCode: 2},
		"osv-scanner": {ExitCode: 128},
		"trivy":       {ExitCode: 10},
	})

	result, err := RunRecon(context.Background(), e.reconOptions(names, settings))
	if err != nil {
		t.Fatalf("per-tool failures must not be returned as an error: %v", err)
	}

	want := map[string]ReconStatus{
		"scc":         ReconError,
		"gitleaks":    ReconFindings,
		"osv-scanner": ReconNoPackages,
		"trivy":       ReconFindings,
	}
	got := stepStatuses(result)
	for name, status := range want {
		if got[name] != status {
			t.Errorf("%s = %q, want %q", name, got[name], status)
		}
	}

	if result.Errors() != 1 || !result.HasFindings() {
		t.Errorf("Errors=%d HasFindings=%v", result.Errors(), result.HasFindings())
	}
	if err := result.Steps[0].Err; err == nil || !strings.Contains(err.Error(), "scc exited with status 3") {
		t.Errorf("scc error = %v", err)
	}
}

func TestReconFailFastSkipsTheRemainingTools(t *testing.T) {
	e := newEnv(t)

	settings, logs := installRecon(t, map[string]fakeTool{
		"scc":      {ExitCode: 3},
		"gitleaks": {},
	})

	options := e.reconOptions([]string{"scc", "gitleaks"}, settings)
	options.FailFast = true

	result, err := RunRecon(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}

	got := stepStatuses(result)
	if got["scc"] != ReconError || got["gitleaks"] != ReconSkipped {
		t.Errorf("statuses = %v", got)
	}
	if exists(logs["gitleaks"]) {
		t.Error("a skipped tool must not run")
	}
}

func TestReconJSONWritesOneReportPerTool(t *testing.T) {
	e := newEnv(t)
	names := []string{"scc", "osv-scanner", "trivy"}

	fakes := map[string]fakeTool{}
	for _, name := range names {
		fakes[name] = fakeTool{Stdout: `{"x":1}`}
	}
	settings, _ := installRecon(t, fakes)

	dir := filepath.Join(t.TempDir(), "reports")
	stdout := &bytes.Buffer{}

	options := e.reconOptions(names, settings)
	options.Format = ReconFormatJSON
	options.OutputDir = dir
	options.Stdout = stdout

	result, err := RunRecon(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}

	for i, name := range names {
		path := filepath.Join(dir, name+".json")

		if got := readFile(t, path); got != `{"x":1}` {
			t.Errorf("%s report = %q", name, got)
		}
		if result.Steps[i].Report != path {
			t.Errorf("%s report path = %q, want %q", name, result.Steps[i].Report, path)
		}
	}

	if stdout.Len() != 0 {
		t.Errorf("JSON mode should leave stdout empty, got %q", stdout.String())
	}
}

func TestReconRejectsInvalidOptions(t *testing.T) {
	e := newEnv(t)

	cases := []struct {
		name    string
		mutate  func(*ReconOptions)
		wantErr string
	}{
		{"no tools", func(o *ReconOptions) { o.Tools = nil }, "at least one tool"},
		{"unknown tool", func(o *ReconOptions) { o.Tools = []string{"nope"} }, "unknown recon tool"},
		{"json needs a directory", func(o *ReconOptions) { o.Format = ReconFormatJSON }, "requires an output directory"},
		{"text rejects a directory", func(o *ReconOptions) { o.OutputDir = "reports" }, "requires a report format"},
		{"unknown format", func(o *ReconOptions) { o.Format = "xml" }, "recon format must be"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			options := e.reconOptions([]string{"scc"}, nil)
			tc.mutate(&options)

			_, err := RunRecon(context.Background(), options)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
			}
		})
	}

	if exists(e.root) {
		t.Error("invalid options must not create a workspace")
	}
}
