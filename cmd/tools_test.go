package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ingit.dev/redjax/go-gitintel/internal/services/tools"
	"ingit.dev/redjax/go-gitintel/internal/testutil/faketool"
)

var toolNames = []string{"git-sizer", "gitleaks", "grant", "opengrep", "osv-scanner", "scc", "syft", "trivy"}

// installManaged places a runnable fake where the tool manager keeps managed copies.
func (h *harness) installManaged(name, version string) string {
	h.t.Helper()

	path := filepath.Join(h.toolsDir, name, version, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		h.t.Fatal(err)
	}

	script := "#!/bin/sh\necho '" + name + " version " + strings.TrimPrefix(version, "v") + "'\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		h.t.Fatal(err)
	}
	return path
}

// hostHas reports whether the machine running the tests has its own copy,
// which would take precedence over a managed one.
func hostHas(name string) bool {
	_, found, _ := tools.Detect(name)
	return found
}

func listJSON(t *testing.T, h *harness) []map[string]any {
	t.Helper()

	stdout, _, err := h.run("tools", "list", "--json")
	if err != nil {
		t.Fatal(err)
	}

	var statuses []map[string]any
	if err := json.Unmarshal([]byte(stdout), &statuses); err != nil {
		t.Fatalf("tools list --json is not a JSON array: %v\n%s", err, stdout)
	}
	return statuses
}

func statusOf(t *testing.T, statuses []map[string]any, name string) map[string]any {
	t.Helper()

	for _, status := range statuses {
		if status["name"] == name {
			return status
		}
	}
	t.Fatalf("no status for %s", name)
	return nil
}

func TestToolsListCommand(t *testing.T) {
	t.Run("configured tools are listed alphabetically with their versions", func(t *testing.T) {
		h := newBareHarness(t)
		for _, name := range toolNames {
			h.useTool(faketool.Tool{Name: name})
		}

		stdout, _, err := h.run("tools", "list")
		if err != nil {
			t.Fatal(err)
		}

		rows := tableRows(t, stdout)
		if len(rows) != len(toolNames)+1 || !slices.Equal(rows[0], []string{"TOOL", "ACTIVE", "VERSION", "MANAGED", "VERSIONS", "PATH"}) {
			t.Fatalf("rows = %v", rows)
		}
		for n, name := range toolNames {
			want := []string{name, "configured", "v1.2.3", "-", os.Getenv(toolPathEnv[name])}
			if !slices.Equal(rows[n+1], want) {
				t.Errorf("row for %s = %v, want %v", name, rows[n+1], want)
			}
		}
	})

	t.Run("JSON output has one object per tool and never null lists", func(t *testing.T) {
		h := newBareHarness(t)
		for _, name := range toolNames {
			h.useTool(faketool.Tool{Name: name})
		}

		statuses := listJSON(t, h)
		if len(statuses) != len(toolNames) {
			t.Fatalf("statuses = %v", statuses)
		}

		for n, name := range toolNames {
			s := statuses[n]
			managed, isList := s["managed_versions"].([]any)
			if s["name"] != name || s["source"] != "configured" || s["version"] != "v1.2.3" || !isList || len(managed) != 0 {
				t.Errorf("status %d = %v", n, s)
			}
		}
	})

	t.Run("managed versions are listed oldest first", func(t *testing.T) {
		h := newBareHarness(t)
		h.installManaged("scc", "v1.2.0")
		h.installManaged("scc", "v1.0.0")

		scc := statusOf(t, listJSON(t, h), "scc")
		if got, _ := scc["managed_versions"].([]any); len(got) != 2 || got[0] != "v1.0.0" || got[1] != "v1.2.0" {
			t.Errorf("managed_versions = %v", scc["managed_versions"])
		}
		if !hostHas("scc") && (scc["source"] != "managed" || scc["version"] != "v1.2.0") {
			t.Errorf("scc = %v, want the newest managed copy", scc)
		}

		stdout, _, err := h.run("tools", "list")
		if err != nil || !strings.Contains(stdout, "v1.0.0,v1.2.0") {
			t.Errorf("the table does not show the managed versions:\n%s", stdout)
		}
	})

	t.Run("a pinned version selects the managed copy", func(t *testing.T) {
		h := newBareHarness(t)
		h.installManaged("scc", "v1.0.0")
		h.installManaged("scc", "v1.2.0")
		t.Setenv("GITINTEL_TOOLS__SCC__VERSION", "v1.0.0")

		scc := statusOf(t, listJSON(t, h), "scc")
		if scc["pinned_version"] != "v1.0.0" {
			t.Errorf("pinned_version = %v", scc["pinned_version"])
		}
		if !hostHas("scc") && (scc["source"] != "managed" || scc["version"] != "v1.0.0") {
			t.Errorf("scc = %v, want the pinned managed copy", scc)
		}
	})

	t.Run("a configured path that does not exist is flagged on stderr", func(t *testing.T) {
		h := newBareHarness(t)
		t.Setenv("GITINTEL_TOOLS__GITLEAKS__PATH", filepath.Join(h.work, "no-such-gitleaks"))

		stdout, stderr, err := h.run("tools", "list")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stderr, "note: gitleaks: configured path was not found") {
			t.Errorf("stderr = %q", stderr)
		}
		var row []string
		for _, r := range tableRows(t, stdout) {
			if r[0] == "gitleaks" {
				row = r
			}
		}
		if want := []string{"gitleaks", "configured", "-", "-", "-"}; !slices.Equal(row, want) {
			t.Errorf("gitleaks row = %v, want %v", row, want)
		}
	})

	t.Run("extra arguments are rejected", func(t *testing.T) {
		h := newBareHarness(t)

		if _, _, err := h.run("tools", "list", "extra"); err == nil {
			t.Fatal("expected an error")
		}
	})
}

func TestToolsUninstallCommand(t *testing.T) {
	t.Run("removes one version", func(t *testing.T) {
		h := newBareHarness(t)
		h.installManaged("scc", "v1.0.0")
		kept := h.installManaged("scc", "v1.2.0")

		stdout, _, err := h.run("tools", "uninstall", "scc", "--version", "v1.0.0")
		if err != nil || stdout != "scc: removed v1.0.0\n" {
			t.Fatalf("stdout=%q err=%v", stdout, err)
		}
		if pathExists(filepath.Join(h.toolsDir, "scc", "v1.0.0")) || !pathExists(kept) {
			t.Error("the wrong version was removed")
		}
	})

	t.Run("removes every version, oldest first, and leaves other tools alone", func(t *testing.T) {
		h := newBareHarness(t)
		h.installManaged("scc", "v1.2.0")
		h.installManaged("scc", "v1.0.0")
		other := h.installManaged("gitleaks", "v8.0.0")

		stdout, _, err := h.run("tools", "rm", "scc")
		if err != nil || stdout != "scc: removed v1.0.0\nscc: removed v1.2.0\n" {
			t.Fatalf("stdout=%q err=%v", stdout, err)
		}
		if pathExists(filepath.Join(h.toolsDir, "scc")) || !pathExists(other) {
			t.Error("uninstall removed too much or too little")
		}
	})

	t.Run("errors", func(t *testing.T) {
		h := newBareHarness(t)
		h.installManaged("scc", "v1.0.0")

		for _, tc := range []struct {
			args    []string
			wantErr string
		}{
			{[]string{"tools", "uninstall", "nope"}, `unknown tool "nope"`},
			{[]string{"tools", "uninstall", "gitleaks"}, "no managed versions of gitleaks are installed"},
			{[]string{"tools", "uninstall", "scc", "--version", "v9.9.9"}, "scc v9.9.9 is not installed in the managed tools directory"},
			{[]string{"tools", "uninstall", "scc", "--version", "1.0.0"}, "version must look like v1.2.3"},
			{[]string{"tools", "uninstall"}, "accepts 1 arg(s), received 0"},
		} {
			if _, _, err := h.run(tc.args...); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("%v: err = %v, want it to mention %q", tc.args, err, tc.wantErr)
			}
		}

		if !pathExists(filepath.Join(h.toolsDir, "scc", "v1.0.0")) {
			t.Error("a failed uninstall removed something")
		}
	})
}

func TestToolsInstallCommandWithoutTheNetwork(t *testing.T) {
	t.Run("an installed version is reported, not downloaded again", func(t *testing.T) {
		h := newBareHarness(t)
		path := h.installManaged("scc", "v1.0.0")

		stdout, _, err := h.run("tools", "install", "scc", "--version", "v1.0.0")
		if want := "scc v1.0.0 already installed: " + path + "\n"; err != nil || stdout != want {
			t.Fatalf("stdout=%q err=%v, want %q", stdout, err, want)
		}
	})

	t.Run("the configured version is used when none is given", func(t *testing.T) {
		h := newBareHarness(t)
		path := h.installManaged("scc", "v1.0.0")
		t.Setenv("GITINTEL_TOOLS__SCC__VERSION", "v1.0.0")

		stdout, _, err := h.run("tools", "install", "scc")
		if want := "scc v1.0.0 already installed: " + path + "\n"; err != nil || stdout != want {
			t.Fatalf("stdout=%q err=%v, want %q", stdout, err, want)
		}
	})

	t.Run("errors that need no network", func(t *testing.T) {
		h := newBareHarness(t)

		for _, tc := range []struct {
			args    []string
			wantErr string
		}{
			{[]string{"tools", "install", "nope"}, `unknown tool "nope"`},
			{[]string{"tools", "install", "scc", "--version", "1.2.3"}, "version must look like v1.2.3"},
			{[]string{"tools", "install"}, "accepts 1 arg(s), received 0"},
			{[]string{"tools", "install", "trivy", "--version", "v0.69.4"}, "trivy v0.69.4 is blocked"},
		} {
			stdout, _, err := h.run(tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || stdout != "" {
				t.Errorf("%v: stdout=%q err=%v", tc.args, stdout, err)
			}
		}
	})
}

func TestToolsUpdateCommandWithoutTheNetwork(t *testing.T) {
	t.Run("nothing managed means nothing to update", func(t *testing.T) {
		h := newBareHarness(t)

		stdout, _, err := h.run("tools", "update")
		if err != nil || stdout != "No managed tools are installed.\n" {
			t.Fatalf("stdout=%q err=%v", stdout, err)
		}
	})

	t.Run("an unknown tool is reported", func(t *testing.T) {
		h := newBareHarness(t)

		stdout, _, err := h.run("tools", "update", "nope")
		if err == nil || !strings.Contains(err.Error(), `nope: unknown tool "nope"`) {
			t.Fatalf("err = %v", err)
		}
		if strings.Contains(stdout, "No managed tools") {
			t.Errorf("an error was reported as success: %q", stdout)
		}
	})
}
