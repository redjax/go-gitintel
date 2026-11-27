package cmd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"ingit.dev/redjax/go-gitintel/internal/services/workspace"
)

func tableRows(t *testing.T, out string) [][]string {
	t.Helper()

	var rows [][]string
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if strings.TrimSpace(line) != "" {
			rows = append(rows, strings.Fields(line))
		}
	}
	return rows
}

func pathExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// clone prepares a cached workspace through the CLI and returns its path and id.
func (h *harness) clone(extra ...string) (path, id string) {
	h.t.Helper()

	stdout, _, err := h.run(append([]string{"clone", h.url()}, extra...)...)
	if err != nil {
		h.t.Fatal(err)
	}

	path = strings.TrimSpace(stdout)
	return path, filepath.Base(path) // the cache directory is named after the id
}

var workspaceHeader = []string{"ID", "REPOSITORY", "REF", "LAST", "REFRESHED"}

func TestWorkspaceListCommand(t *testing.T) {
	t.Run("an empty cache prints only the header, or an empty JSON array", func(t *testing.T) {
		h := newHarness(t)

		stdout, _, err := h.run("workspace", "list")
		if err != nil {
			t.Fatal(err)
		}
		if rows := tableRows(t, stdout); len(rows) != 1 || !slices.Equal(rows[0], workspaceHeader) {
			t.Errorf("rows = %v", rows)
		}

		stdout, _, err = h.run("workspace", "list", "--json")
		if err != nil || stdout != "[]\n" {
			t.Errorf("stdout=%q err=%v, want an empty JSON array", stdout, err)
		}
	})

	t.Run("a cached workspace is listed with a short id", func(t *testing.T) {
		h := newHarness(t)
		_, id := h.clone()

		stdout, _, err := h.run("ws", "ls")
		if err != nil {
			t.Fatal(err)
		}

		rows := tableRows(t, stdout)
		if len(rows) != 2 {
			t.Fatalf("rows = %v", rows)
		}

		row := rows[1]
		if row[0] != id[:12] || !strings.Contains(row[1], "widgets.git") || row[2] != "HEAD" {
			t.Errorf("row = %v", row)
		}
		if _, err := time.Parse(time.RFC3339, row[3]); err != nil {
			t.Errorf("last refreshed %q is not an RFC 3339 time: %v", row[3], err)
		}
	})

	t.Run("JSON output carries the full id and commit", func(t *testing.T) {
		h := newHarness(t)
		_, id := h.clone()

		stdout, _, err := h.run("workspace", "list", "--json")
		if err != nil {
			t.Fatal(err)
		}

		var entries []map[string]any
		if err := json.Unmarshal([]byte(stdout), &entries); err != nil || len(entries) != 1 {
			t.Fatalf("entries=%v err=%v", entries, err)
		}
		if !strings.Contains(stdout, id) || !strings.Contains(stdout, h.head()) {
			t.Errorf("the id or commit is missing from the JSON:\n%s", stdout)
		}
	})

	t.Run("entries are sorted by id", func(t *testing.T) {
		h := newHarness(t)
		h.repo.Git("checkout", "-q", "-b", "dev")
		h.repo.Commit("dev", map[string]string{"dev.txt": "d"})
		h.repo.Git("checkout", "-q", "main")
		h.repo.Sync()

		h.clone()
		h.clone("--ref", "refs/heads/dev")

		stdout, _, err := h.run("workspace", "list")
		if err != nil {
			t.Fatal(err)
		}

		rows := tableRows(t, stdout)
		if len(rows) != 3 || rows[1][0] >= rows[2][0] {
			t.Errorf("rows are not sorted by id: %v", rows)
		}
	})

	t.Run("extra arguments are rejected", func(t *testing.T) {
		h := newHarness(t)

		if _, _, err := h.run("workspace", "list", "extra"); err == nil {
			t.Fatal("expected an error")
		}
	})
}

func TestWorkspaceShowCommand(t *testing.T) {
	h := newHarness(t)
	path, id := h.clone()

	t.Run("prints the details as JSON, found by id prefix", func(t *testing.T) {
		stdout, _, err := h.run("workspace", "show", id[:8])
		if err != nil {
			t.Fatal(err)
		}

		var details map[string]any
		if err := json.Unmarshal([]byte(stdout), &details); err != nil {
			t.Fatalf("output is not a JSON object: %v\n%s", err, stdout)
		}
		if !strings.Contains(stdout, id) || !strings.Contains(stdout, path) || !strings.Contains(stdout, h.head()) {
			t.Errorf("details are missing the id, path, or commit:\n%s", stdout)
		}
	})

	t.Run("errors", func(t *testing.T) {
		for _, tc := range []struct {
			args    []string
			wantErr string
		}{
			{[]string{"workspace", "show", "ffffffff"}, "workspace not found"},
			{[]string{"workspace", "show", "xyz"}, "lowercase hexadecimal"},
			{[]string{"workspace", "show"}, "accepts 1 arg(s), received 0"},
		} {
			stdout, _, err := h.run(tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || stdout != "" {
				t.Errorf("%v: stdout=%q err=%v", tc.args, stdout, err)
			}
		}
	})
}

func TestWorkspaceRefreshCommand(t *testing.T) {
	t.Run("fetches new commits and prints the path", func(t *testing.T) {
		h := newHarness(t)
		path, id := h.clone()

		h.repo.Commit("four", map[string]string{"four.txt": "4"})
		if err := os.WriteFile(filepath.Join(path, "scratch.txt"), []byte("local"), 0o600); err != nil {
			t.Fatal(err)
		}

		stdout, _, err := h.run("workspace", "refresh", id[:12])
		if err != nil || strings.TrimSpace(stdout) != path {
			t.Fatalf("stdout=%q err=%v, want %q", stdout, err, path)
		}

		if !pathExists(filepath.Join(path, "four.txt")) {
			t.Error("the refresh did not fetch the new commit")
		}
		if pathExists(filepath.Join(path, "scratch.txt")) {
			t.Error("the refresh did not discard local changes")
		}
	})

	t.Run("a workspace in use is reported", func(t *testing.T) {
		h := newHarness(t)
		_, id := h.clone()

		service, err := workspace.New(h.ws)
		if err != nil {
			t.Fatal(err)
		}
		held, err := service.Prepare(context.Background(), h.url(), "HEAD")
		if err != nil {
			t.Fatal(err)
		}

		_, _, err = h.run("workspace", "refresh", id[:12])
		if err == nil || !strings.Contains(err.Error(), "already in use") {
			t.Fatalf("err = %v", err)
		}

		if err := held.Close(); err != nil {
			t.Fatal(err)
		}
		if _, _, err := h.run("workspace", "refresh", id[:12]); err != nil {
			t.Fatalf("refresh after the lock was released: %v", err)
		}
	})

	t.Run("an unknown workspace is reported", func(t *testing.T) {
		h := newHarness(t)

		if _, _, err := h.run("workspace", "refresh", "ffffffff"); err == nil || !strings.Contains(err.Error(), "not found") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestWorkspaceRemoveCommand(t *testing.T) {
	t.Run("removes the checkout and its metadata silently", func(t *testing.T) {
		h := newHarness(t)
		path, id := h.clone()

		stdout, _, err := h.run("workspace", "remove", id[:12])
		if err != nil || stdout != "" {
			t.Fatalf("stdout=%q err=%v", stdout, err)
		}
		if pathExists(path) {
			t.Error("the checkout still exists")
		}

		stdout, _, err = h.run("workspace", "list", "--json")
		if err != nil || stdout != "[]\n" {
			t.Errorf("the workspace is still listed: stdout=%q err=%v", stdout, err)
		}
	})

	t.Run("the rm alias works and the workspace can be cloned again", func(t *testing.T) {
		h := newHarness(t)
		path, id := h.clone()

		if _, _, err := h.run("ws", "rm", id[:12]); err != nil {
			t.Fatal(err)
		}

		again, _ := h.clone()
		if again != path {
			t.Errorf("a re-clone used %q, want the same path %q", again, path)
		}
	})

	t.Run("errors", func(t *testing.T) {
		h := newHarness(t)

		if _, _, err := h.run("workspace", "remove", "ffffffff"); err == nil || !strings.Contains(err.Error(), "not found") {
			t.Errorf("unknown id: err = %v", err)
		}
		if _, _, err := h.run("workspace", "remove"); err == nil || !strings.Contains(err.Error(), "accepts 1 arg(s)") {
			t.Errorf("missing id: err = %v", err)
		}
	})
}
