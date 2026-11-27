package cmd

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"ingit.dev/redjax/go-gitintel/internal/services/runs"
	"ingit.dev/redjax/go-gitintel/internal/testutil/faketool"
)

var runsHeader = []string{"ID", "TOOL", "MODE", "STATUS", "REPOSITORY", "COMMIT", "DURATION"}

// recordThreeRuns records, oldest to newest: an scc success, gitleaks findings,
// and an osv-scanner failure.
func (h *harness) recordThreeRuns() {
	h.t.Helper()

	h.useTool(faketool.Tool{Name: "scc", Stdout: "ok"})
	h.useTool(faketool.Tool{Name: "gitleaks", ExitCode: 2})
	h.useTool(faketool.Tool{Name: "osv-scanner", ExitCode: 5})

	if _, _, err := h.run("scc", h.url()); err != nil {
		h.t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)

	if _, _, err := h.run("gitleaks", h.url(), "--fail-on-findings=false"); err != nil {
		h.t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)

	if _, _, err := h.run("osv-scanner", h.url()); err == nil {
		h.t.Fatal("the failing osv-scanner run should have returned an error")
	}
}

func TestRunsListCommand(t *testing.T) {
	t.Run("nothing recorded yet", func(t *testing.T) {
		h := newHarness(t)

		stdout, _, err := h.run("runs", "list")
		if err != nil {
			t.Fatal(err)
		}
		if rows := tableRows(t, stdout); len(rows) != 1 || !slices.Equal(rows[0], runsHeader) {
			t.Errorf("rows = %v", rows)
		}

		stdout, _, err = h.run("runs", "list", "--json")
		if err != nil || stdout != "[]\n" {
			t.Errorf("stdout=%q err=%v, want an empty JSON array", stdout, err)
		}
	})

	t.Run("runs are listed newest first with their status", func(t *testing.T) {
		h := newHarness(t)
		h.recordThreeRuns()

		stdout, _, err := h.run("runs", "ls")
		if err != nil {
			t.Fatal(err)
		}

		rows := tableRows(t, stdout)
		if len(rows) != 4 {
			t.Fatalf("rows = %v", rows)
		}

		want := []struct{ tool, status string }{
			{"osv-scanner", "error"}, {"gitleaks", "findings"}, {"scc", "success"},
		}
		for n, w := range want {
			row := rows[n+1]
			// ID TOOL MODE STATUS REPOSITORY COMMIT DURATION
			if row[1] != w.tool || row[3] != w.status || row[2] != "tree" {
				t.Errorf("row %d = %v, want tool %s status %s", n, row, w.tool, w.status)
			}
			if !strings.Contains(row[4], "widgets.git") {
				t.Errorf("row %d repository = %q", n, row[4])
			}
		}

		// Only gitleaks and scc learned the commit before finishing; the
		// table shortens it to 8 characters.
		if rows[2][5] != h.head()[:8] || rows[3][5] != h.head()[:8] {
			t.Errorf("commit columns = %q and %q, want %q", rows[2][5], rows[3][5], h.head()[:8])
		}
	})

	t.Run("--limit restricts the number of rows", func(t *testing.T) {
		h := newHarness(t)
		h.recordThreeRuns()

		for limit, want := range map[string]int{"1": 1, "2": 2, "0": 3, "10": 3} {
			stdout, _, err := h.run("runs", "list", "--limit", limit)
			if err != nil {
				t.Fatal(err)
			}
			if rows := tableRows(t, stdout); len(rows) != want+1 {
				t.Errorf("--limit %s: %d runs, want %d", limit, len(rows)-1, want)
			}
		}
	})

	t.Run("JSON output holds full manifests", func(t *testing.T) {
		h := newHarness(t)
		h.recordThreeRuns()

		stdout, _, err := h.run("runs", "list", "--json")
		if err != nil {
			t.Fatal(err)
		}

		var manifests []runs.Manifest
		if err := json.Unmarshal([]byte(stdout), &manifests); err != nil || len(manifests) != 3 {
			t.Fatalf("manifests=%v err=%v", manifests, err)
		}

		newest := manifests[0]
		if newest.Tool != "osv-scanner" || newest.Status != runs.StatusError ||
			!strings.Contains(newest.Error, "osv-scanner exited with status 5") {
			t.Errorf("newest = %+v", newest)
		}
		if manifests[1].Tool != "gitleaks" || manifests[1].Status != runs.StatusFindings || manifests[1].Commit != h.head() {
			t.Errorf("second = %+v", manifests[1])
		}
	})

	t.Run("credentials never appear in the listing", func(t *testing.T) {
		h := newHarness(t)
		h.useTool(faketool.Tool{Name: "scc", Stdout: "ok"})

		withCredentials := strings.Replace(h.url(), "http://", "http://user:s3cret@", 1)
		if _, _, err := h.run("scc", withCredentials); err != nil {
			t.Fatal(err)
		}

		for _, args := range [][]string{{"runs", "list"}, {"runs", "list", "--json"}} {
			stdout, _, err := h.run(args...)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(stdout, "s3cret") || !strings.Contains(stdout, "***@") {
				t.Errorf("%v leaked or lost the scrubbed URL:\n%s", args, stdout)
			}
		}
	})

	t.Run("listing still works when recording was turned off afterwards", func(t *testing.T) {
		h := newHarness(t)
		h.useTool(faketool.Tool{Name: "scc", Stdout: "ok"})
		if _, _, err := h.run("scc", h.url()); err != nil {
			t.Fatal(err)
		}

		t.Setenv("GITINTEL_RUNS__ENABLED", "false")

		stdout, _, err := h.run("runs", "list", "--json")
		if err != nil {
			t.Fatal(err)
		}
		var manifests []runs.Manifest
		if err := json.Unmarshal([]byte(stdout), &manifests); err != nil || len(manifests) != 1 {
			t.Errorf("manifests=%v err=%v", manifests, err)
		}
	})

	t.Run("a missing runs directory setting is explained", func(t *testing.T) {
		h := newHarness(t)

		if err := os.WriteFile("gitintel.yml", []byte("runs:\n  enabled: false\n  dir: \"\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		os.Unsetenv("GITINTEL_RUNS__DIR") // the harness set it; the YAML must decide

		for _, args := range [][]string{{"runs", "list"}, {"runs", "show", "anything"}} {
			stdout, _, err := h.run(args...)
			if err == nil || !strings.Contains(err.Error(), "set runs.dir") || stdout != "" {
				t.Errorf("%v: stdout=%q err=%v", args, stdout, err)
			}
		}
	})
}

func TestRunsShowCommand(t *testing.T) {
	h := newHarness(t)
	h.recordThreeRuns()

	listed, err := runs.New(h.runsDir).List(0)
	if err != nil || len(listed) != 3 {
		t.Fatalf("listed=%v err=%v", listed, err)
	}

	t.Run("prints one manifest", func(t *testing.T) {
		want := listed[1] // gitleaks

		stdout, _, err := h.run("runs", "show", want.ID)
		if err != nil {
			t.Fatal(err)
		}

		var got runs.Manifest
		if err := json.Unmarshal([]byte(stdout), &got); err != nil {
			t.Fatalf("output is not a manifest: %v\n%s", err, stdout)
		}
		if got.ID != want.ID || got.Tool != "gitleaks" || got.Status != runs.StatusFindings || got.Commit != h.head() {
			t.Errorf("got %+v", got)
		}
	})

	t.Run("errors", func(t *testing.T) {
		for _, tc := range []struct {
			args    []string
			wantErr string
		}{
			{[]string{"runs", "show", "nope"}, `run "nope" not found`},
			{[]string{"runs", "show", "../x"}, "invalid run id"},
			{[]string{"runs", "show"}, "accepts 1 arg(s), received 0"},
		} {
			stdout, _, err := h.run(tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || stdout != "" {
				t.Errorf("%v: stdout=%q err=%v", tc.args, stdout, err)
			}
		}
	})
}
