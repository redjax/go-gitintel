package runs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func requirePOSIX(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("this test needs POSIX file permissions")
	}
}

func sample(tool string, started time.Time) Manifest {
	return Manifest{
		Tool:       tool,
		Mode:       "tree",
		Repository: "https://example.com/a/b",
		Ref:        "HEAD",
		Status:     StatusSuccess,
		StartedAt:  started,
		DurationMS: 12,
	}
}

func newRecorder(t *testing.T) (*Recorder, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "runs")
	return New(dir), dir
}

func TestStatusValues(t *testing.T) {
	// These strings are stored on disk and read by the `runs` command and by CI.
	for got, want := range map[string]string{
		StatusSuccess:    "success",
		StatusFindings:   "findings",
		StatusError:      "error",
		StatusNoPackages: "no_packages",
	} {
		if got != want {
			t.Errorf("status %q changed, want %q", got, want)
		}
	}
	if SchemaVersion != 1 {
		t.Errorf("SchemaVersion = %d; bump it deliberately and update readers", SchemaVersion)
	}
}

func TestWriteAssignsIdentity(t *testing.T) {
	r, _ := newRecorder(t)

	est := time.FixedZone("EST", -5*60*60)
	started := time.Date(2026, 11, 26, 20, 2, 3, 0, est) // 01:02:03Z on the 27th

	id, err := r.Write(sample("gitleaks", started))
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^20261127T010203Z-gitleaks-[0-9a-f]{6}$`).MatchString(id) {
		t.Fatalf("id = %q, want a UTC timestamp, the tool, and a random suffix", id)
	}

	got, err := r.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != id || got.SchemaVersion != SchemaVersion || !got.StartedAt.Equal(started) {
		t.Errorf("got %+v", got)
	}

	t.Run("caller-supplied identity is ignored", func(t *testing.T) {
		forged := sample("scc", started)
		forged.ID, forged.SchemaVersion = "forged", 99

		id, err := r.Write(forged)
		if err != nil {
			t.Fatal(err)
		}
		got, err := r.Get(id)
		if err != nil || got.ID == "forged" || got.SchemaVersion != SchemaVersion {
			t.Errorf("got %+v err=%v", got, err)
		}
	})

	t.Run("identical manifests get different ids", func(t *testing.T) {
		a, errA := r.Write(sample("scc", started))
		b, errB := r.Write(sample("scc", started))
		if errA != nil || errB != nil || a == b {
			t.Errorf("ids %q and %q (errors %v, %v)", a, b, errA, errB)
		}
	})
}

func TestEveryFieldRoundTrips(t *testing.T) {
	r, _ := newRecorder(t)

	want := Manifest{
		Tool:         "gitleaks",
		ToolVersion:  "v8.30.1",
		ToolPath:     "/usr/bin/gitleaks",
		Mode:         "history",
		Format:       "sarif",
		Repository:   "https://example.com/a/b",
		Ref:          "refs/heads/main",
		Commit:       strings.Repeat("a", 40),
		HistoryCount: 123,
		Workspace:    "/tmp/ws/abc",
		Report:       "/tmp/report.sarif",
		Status:       StatusFindings,
		Error:        "something happened",
		StartedAt:    time.Date(2026, 11, 27, 1, 2, 3, 456789000, time.UTC),
		DurationMS:   4567,
	}

	id, err := r.Write(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.Get(id)
	if err != nil {
		t.Fatal(err)
	}

	want.ID, want.SchemaVersion = id, SchemaVersion
	if !got.StartedAt.Equal(want.StartedAt) {
		t.Errorf("started_at = %v, want %v", got.StartedAt, want.StartedAt)
	}
	got.StartedAt = want.StartedAt
	if got != want {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

// The JSON field names are a contract with anything that reads the files.
func TestOnDiskFormat(t *testing.T) {
	r, dir := newRecorder(t)

	readKeys := func(m Manifest) (map[string]any, string) {
		t.Helper()
		id, err := r.Write(m)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(dir, id+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var keys map[string]any
		if err := json.Unmarshal(raw, &keys); err != nil {
			t.Fatal(err)
		}
		return keys, string(raw)
	}

	t.Run("optional fields are omitted when empty", func(t *testing.T) {
		keys, raw := readKeys(sample("scc", time.Now()))

		for _, key := range []string{"schema_version", "id", "tool", "mode", "repository", "ref", "status", "started_at", "duration_ms"} {
			if _, ok := keys[key]; !ok {
				t.Errorf("missing key %q", key)
			}
		}
		for _, key := range []string{"tool_version", "tool_path", "format", "commit", "history_commits", "workspace", "report", "error"} {
			if _, ok := keys[key]; ok {
				t.Errorf("empty field %q should be omitted", key)
			}
		}

		if !strings.HasPrefix(raw, "{\n  ") || !strings.HasSuffix(raw, "}\n") {
			t.Errorf("manifest should be indented JSON ending in a newline:\n%s", raw)
		}
	})

	t.Run("populated fields use the documented names", func(t *testing.T) {
		full := sample("gitleaks", time.Now())
		full.ToolVersion, full.ToolPath, full.Format = "v1", "/x", "json"
		full.Commit, full.HistoryCount, full.Workspace = "abc", 3, "/w"
		full.Report, full.Error = "/r", "boom"

		keys, _ := readKeys(full)
		for _, key := range []string{
			"schema_version", "id", "tool", "tool_version", "tool_path", "mode", "format",
			"repository", "ref", "commit", "history_commits", "workspace", "report",
			"status", "error", "started_at", "duration_ms",
		} {
			if _, ok := keys[key]; !ok {
				t.Errorf("missing key %q", key)
			}
		}
	})
}

func TestWriteIsPrivateAndLeavesNoTemporaryFiles(t *testing.T) {
	requirePOSIX(t)

	dir := filepath.Join(t.TempDir(), "nested", "runs")
	r := New(dir)

	id, err := r.Write(sample("scc", time.Now()))
	if err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Errorf("runs directory mode = %v err=%v, want owner-only", info.Mode(), err)
	}

	file, err := os.Stat(filepath.Join(dir, id+".json"))
	if err != nil || file.Mode().Perm()&0o077 != 0 {
		t.Errorf("manifest mode = %v err=%v, want owner-only", file.Mode(), err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != id+".json" {
		t.Errorf("directory contents = %v err=%v, want only the manifest", entries, err)
	}
}

func TestWriteScrubsCredentials(t *testing.T) {
	r, dir := newRecorder(t)

	m := sample("gitleaks", time.Now())
	m.Repository = "https://user:s3cret@github.com/a/b.git"
	m.Error = "fetch https://tok:abc123@host.example/x failed"
	m.Ref, m.Workspace = "refs/heads/main", "/tmp/ws"

	id, err := r.Write(m)
	if err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"s3cret", "abc123", "user:", "tok:"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("%q leaked into the manifest:\n%s", secret, raw)
		}
	}

	got, err := r.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Repository != "https://***@github.com/a/b.git" ||
		got.Error != "fetch https://***@host.example/x failed" ||
		got.Ref != "refs/heads/main" || got.Workspace != "/tmp/ws" {
		t.Errorf("got %+v", got)
	}
}

func TestScrub(t *testing.T) {
	cases := []struct{ in, want string }{
		{"https://user:pw@host/p", "https://***@host/p"},
		{"https://token@host/p", "https://***@host/p"},
		{"http://a:b@h1/x and https://c:d@h2/y", "http://***@h1/x and https://***@h2/y"},
		{"https://host/path@thing", "https://host/path@thing"},
		{"git@github.com:a/b.git", "git@github.com:a/b.git"},
		{"no urls here", "no urls here"},
		{"", ""},
		// Documents CURRENT behavior: any userinfo is replaced, even a bare user name.
		{"ssh://git@host/repo", "ssh://***@host/repo"},
	}

	for _, tc := range cases {
		if got := scrub(tc.in); got != tc.want {
			t.Errorf("scrub(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestWriteFailures(t *testing.T) {
	t.Run("the runs directory path is a file", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}

		_, err := New(file).Write(sample("scc", time.Now()))
		if err == nil || !strings.Contains(err.Error(), "create runs directory") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("the runs directory is not writable", func(t *testing.T) {
		requirePOSIX(t)
		if os.Geteuid() == 0 {
			t.Skip("root ignores directory permissions")
		}

		dir := filepath.Join(t.TempDir(), "runs")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

		_, err := New(dir).Write(sample("scc", time.Now()))
		if err == nil || !strings.Contains(err.Error(), "create run manifest") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestGetErrors(t *testing.T) {
	r, dir := newRecorder(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"", "../x", "a/b", `a\b`, ".hidden", "-x", "x y", "x\n"} {
		if _, err := r.Get(id); err == nil || !strings.Contains(err.Error(), "invalid run id") {
			t.Errorf("Get(%q): err = %v", id, err)
		}
	}

	if _, err := r.Get("missing"); err == nil || !strings.Contains(err.Error(), `run "missing" not found`) {
		t.Errorf("missing run: err = %v", err)
	}

	if err := os.WriteFile(filepath.Join(dir, "corrupt.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Get("corrupt"); err == nil || !strings.Contains(err.Error(), `parse run "corrupt"`) {
		t.Errorf("corrupt run: err = %v", err)
	}

	if err := os.Mkdir(filepath.Join(dir, "isdir.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Get("isdir"); err == nil || !strings.Contains(err.Error(), `read run "isdir"`) {
		t.Errorf("unreadable run: err = %v", err)
	}
}

func TestListOrdersNewestFirstAndAppliesLimits(t *testing.T) {
	r, _ := newRecorder(t)
	base := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)

	for tool, hours := range map[string]int{"scc": 1, "gitleaks": 3, "osv-scanner": 2} {
		if _, err := r.Write(sample(tool, base.Add(time.Duration(hours)*time.Hour))); err != nil {
			t.Fatal(err)
		}
	}

	tools := func(manifests []Manifest) []string {
		var out []string
		for _, m := range manifests {
			out = append(out, m.Tool)
		}
		return out
	}

	for _, tc := range []struct {
		limit int
		want  []string
	}{
		{0, []string{"gitleaks", "osv-scanner", "scc"}},
		{-1, []string{"gitleaks", "osv-scanner", "scc"}},
		{10, []string{"gitleaks", "osv-scanner", "scc"}},
		{2, []string{"gitleaks", "osv-scanner"}},
		{1, []string{"gitleaks"}},
	} {
		got, err := r.List(tc.limit)
		if err != nil || strings.Join(tools(got), ",") != strings.Join(tc.want, ",") {
			t.Errorf("List(%d) = %v err=%v, want %v", tc.limit, tools(got), err, tc.want)
		}
	}
}

func TestListWithNothingToList(t *testing.T) {
	t.Run("missing directory", func(t *testing.T) {
		r, _ := newRecorder(t)

		got, err := r.List(0)
		if err != nil || len(got) != 0 {
			t.Errorf("got %v err=%v", got, err)
		}
	})

	t.Run("empty directory", func(t *testing.T) {
		r, dir := newRecorder(t)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}

		got, err := r.List(0)
		if err != nil || len(got) != 0 {
			t.Errorf("got %v err=%v", got, err)
		}
	})

	t.Run("the path is a file", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}

		if _, err := New(file).List(0); err == nil || !strings.Contains(err.Error(), "read runs directory") {
			t.Errorf("err = %v", err)
		}
	})
}

// Documents CURRENT behavior: anything that is not a readable manifest is
// skipped without a warning. A corrupt manifest therefore disappears from
// the listing instead of being reported.
func TestListSkipsFilesThatAreNotManifests(t *testing.T) {
	r, dir := newRecorder(t)

	id, err := r.Write(sample("scc", time.Now()))
	if err != nil {
		t.Fatal(err)
	}

	for name, content := range map[string]string{
		".manifest-123.tmp": "partial",
		"notes.txt":         "hello",
		"corrupt.json":      "{",
		"bad name.json":     "{}",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "dir.json"), 0o700); err != nil {
		t.Fatal(err)
	}

	got, err := r.List(0)
	if err != nil || len(got) != 1 || got[0].ID != id {
		t.Fatalf("got %+v err=%v, want only %s", got, err, id)
	}
}

func TestConcurrentWritesDoNotInterfere(t *testing.T) {
	r, dir := newRecorder(t)
	base := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)

	const writers = 20
	ids := make([]string, writers)
	errs := make([]error, writers)

	var wg sync.WaitGroup
	for n := 0; n < writers; n++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			ids[n], errs[n] = r.Write(sample("scc", base.Add(time.Duration(n)*time.Second)))
		}(n)
	}
	wg.Wait()

	seen := map[string]bool{}
	for n := range ids {
		if errs[n] != nil {
			t.Fatalf("writer %d: %v", n, errs[n])
		}
		seen[ids[n]] = true
	}
	if len(seen) != writers {
		t.Errorf("%d distinct ids, want %d", len(seen), writers)
	}

	got, err := r.List(0)
	if err != nil || len(got) != writers {
		t.Errorf("List returned %d manifests err=%v, want %d", len(got), err, writers)
	}

	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".manifest-") {
			t.Errorf("temporary file left behind: %s", entry.Name())
		}
	}
}
