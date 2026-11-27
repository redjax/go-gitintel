package tools

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func newTestManager(t *testing.T, g *fakeGitHub, settings map[string]Settings) (*Manager, string, string) {
	t.Helper()

	pathDir, extraDir := isolateTools(t)
	return &Manager{installer: g.installer(t), settings: settings}, pathDir, extraDir
}

func findStatus(t *testing.T, statuses []Status, name string) Status {
	t.Helper()

	for _, status := range statuses {
		if status.Name == name {
			return status
		}
	}
	t.Fatalf("no status for %s", name)
	return Status{}
}

func managedVersions(t *testing.T, m *Manager, name string) []string {
	t.Helper()

	build, _ := Lookup(name)
	versions, err := m.installer.InstalledVersions(build(""))
	if err != nil {
		t.Fatal(err)
	}
	return versions
}

// ---------------------------------------------------------------------------
// List
// ---------------------------------------------------------------------------

func TestListCoversEveryKnownTool(t *testing.T) {
	g := newFakeGitHub(t)
	m, _, _ := newTestManager(t, g, nil)

	statuses := m.List(context.Background(), false)

	names := make([]string, 0, len(statuses))
	for _, status := range statuses {
		names = append(names, status.Name)

		if status.Source != "none" {
			t.Errorf("%s: Source = %q, want none", status.Name, status.Source)
		}
		if status.Managed == nil || len(status.Managed) != 0 {
			t.Errorf("%s: Managed = %#v, want an empty non-nil slice", status.Name, status.Managed)
		}
	}

	if !slices.Equal(names, Names()) {
		t.Errorf("tools listed = %v, want %v", names, Names())
	}
	if g.total() != 0 {
		t.Error("List must not use the network unless asked")
	}
}

func TestListPicksTheBinaryEachToolWouldUse(t *testing.T) {
	ctx := context.Background()

	t.Run("a configured path wins over everything", func(t *testing.T) {
		g := newFakeGitHub(t)
		custom := writeScript(t, t.TempDir(), "custom-scc", "1.4.2")
		m, pathDir, _ := newTestManager(t, g, map[string]Settings{"scc": {Executable: custom}})
		writeScript(t, pathDir, "scc", "2.0.0")
		installScript(t, m.installer, SCC, "v3.0.0")

		got := findStatus(t, m.List(ctx, false), "scc")
		if got.Source != "configured" || got.Path != custom || got.Version != "v1.4.2" {
			t.Errorf("got %+v", got)
		}
	})

	t.Run("a configured path that does not exist", func(t *testing.T) {
		g := newFakeGitHub(t)
		m, _, _ := newTestManager(t, g, map[string]Settings{"scc": {Executable: "/nonexistent/scc"}})

		got := findStatus(t, m.List(ctx, false), "scc")
		if got.Source != "configured" || got.Path != "" || !strings.Contains(got.Note, "configured path was not found") {
			t.Errorf("got %+v", got)
		}
	})

	t.Run("a copy on PATH beats a managed copy", func(t *testing.T) {
		g := newFakeGitHub(t)
		m, pathDir, _ := newTestManager(t, g, nil)
		want := writeScript(t, pathDir, "scc", "2.0.0")
		installScript(t, m.installer, SCC, "v3.0.0")

		got := findStatus(t, m.List(ctx, false), "scc")
		if got.Source != "system" || got.Path != want || got.Version != "v2.0.0" {
			t.Errorf("got %+v", got)
		}
	})

	t.Run("a copy in a common directory counts as a system copy", func(t *testing.T) {
		g := newFakeGitHub(t)
		m, _, extraDir := newTestManager(t, g, nil)
		want := writeScript(t, extraDir, "scc", "2.1.0")

		got := findStatus(t, m.List(ctx, false), "scc")
		if got.Source != "system" || got.Path != want || got.Version != "v2.1.0" {
			t.Errorf("got %+v", got)
		}
	})

	t.Run("without a pin the newest managed copy is used", func(t *testing.T) {
		g := newFakeGitHub(t)
		m, _, _ := newTestManager(t, g, nil)
		installScript(t, m.installer, SCC, "v1.0.0")
		installScript(t, m.installer, SCC, "v1.5.0")

		got := findStatus(t, m.List(ctx, false), "scc")
		if got.Source != "managed" || got.Version != "v1.5.0" || got.Path != m.installer.binaryPath(SCC("v1.5.0")) {
			t.Errorf("got %+v", got)
		}
		if !slices.Equal(got.Managed, []string{"v1.0.0", "v1.5.0"}) {
			t.Errorf("Managed = %v", got.Managed)
		}
	})

	t.Run("a pinned managed version is used even when newer ones exist", func(t *testing.T) {
		g := newFakeGitHub(t)
		m, _, _ := newTestManager(t, g, map[string]Settings{"scc": {Version: "v1.0.0"}})
		installScript(t, m.installer, SCC, "v1.0.0")
		installScript(t, m.installer, SCC, "v1.5.0")

		got := findStatus(t, m.List(ctx, false), "scc")
		if got.Source != "managed" || got.Version != "v1.0.0" || got.Pinned != "v1.0.0" {
			t.Errorf("got %+v", got)
		}
	})

	t.Run("a pinned version that is not installed", func(t *testing.T) {
		g := newFakeGitHub(t)
		m, _, _ := newTestManager(t, g, map[string]Settings{"scc": {Version: "v9.0.0"}})
		installScript(t, m.installer, SCC, "v1.0.0")

		got := findStatus(t, m.List(ctx, false), "scc")
		if got.Source != "none" || got.Pinned != "v9.0.0" || !slices.Equal(got.Managed, []string{"v1.0.0"}) {
			t.Errorf("got %+v", got)
		}
	})
}

func TestListChecksTheLatestVersionOnlyWhenAsked(t *testing.T) {
	ctx := context.Background()

	g := newFakeGitHub(t)
	g.setLatest("boyter", "scc", "v9.9.9")
	m, _, _ := newTestManager(t, g, nil)

	for _, status := range m.List(ctx, false) {
		if status.Latest != "" {
			t.Errorf("%s: Latest = %q without checkLatest", status.Name, status.Latest)
		}
	}
	if g.total() != 0 {
		t.Fatal("List(false) used the network")
	}

	statuses := m.List(ctx, true)

	scc := findStatus(t, statuses, "scc")
	if scc.Latest != "v9.9.9" || scc.Note != "" {
		t.Errorf("scc = %+v", scc)
	}

	gitleaks := findStatus(t, statuses, "gitleaks")
	if gitleaks.Latest != "" || !strings.Contains(gitleaks.Note, "could not check the latest version") {
		t.Errorf("gitleaks = %+v", gitleaks)
	}

	if got := g.count("/releases/latest"); got != len(Names()) {
		t.Errorf("latest lookups = %d, want one per tool (%d)", got, len(Names()))
	}
}

func TestListFlagsAMalformedPinnedVersion(t *testing.T) {
	m, _, _ := newTestManager(t, newFakeGitHub(t), map[string]Settings{"scc": {Version: "4.1.0"}})

	got := findStatus(t, m.List(context.Background(), false), "scc")
	if got.Pinned != "4.1.0" || !strings.Contains(got.Note, "tools.scc.version is invalid") {
		t.Errorf("got %+v", got)
	}
}

// ---------------------------------------------------------------------------
// Install
// ---------------------------------------------------------------------------

func TestManagerInstall(t *testing.T) {
	ctx := context.Background()

	t.Run("unknown tool", func(t *testing.T) {
		m, _, _ := newTestManager(t, newFakeGitHub(t), nil)

		_, err := m.Install(ctx, "nope", "")
		if err == nil ||
			!strings.Contains(err.Error(), `unknown tool "nope"`) ||
			!strings.Contains(err.Error(), "known tools: git-sizer, gitleaks, osv-scanner, scc") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("a malformed configured version is rejected", func(t *testing.T) {
		g := newFakeGitHub(t)
		m, _, _ := newTestManager(t, g, map[string]Settings{"scc": {Version: "1.0.0"}})

		_, err := m.Install(ctx, "scc", "")
		if err == nil || !strings.Contains(err.Error(), "version must look like v1.2.3") {
			t.Fatalf("err = %v", err)
		}
		if g.total() != 0 {
			t.Error("a malformed configured version reached the network")
		}
	})

	t.Run("an explicit version installs once and is then reported as present", func(t *testing.T) {
		g := newFakeGitHub(t)
		g.publishTool(t, SCC, "v1.0.0")
		m, _, _ := newTestManager(t, g, nil)

		first, err := m.Install(ctx, "scc", "v1.0.0")
		if err != nil {
			t.Fatal(err)
		}
		if first.Name != "scc" || first.Version != "v1.0.0" || first.AlreadyInstalled ||
			first.Path != m.installer.binaryPath(SCC("v1.0.0")) {
			t.Errorf("first = %+v", first)
		}
		if v := installedVersion(t, first.Path); v != "v1.0.0" {
			t.Errorf("the installed binary reports %q", v)
		}

		second, err := m.Install(ctx, "scc", "v1.0.0")
		if err != nil || !second.AlreadyInstalled {
			t.Fatalf("second = %+v err=%v", second, err)
		}
		if g.count("/download/") != 1 {
			t.Errorf("downloads = %d, want 1", g.count("/download/"))
		}
	})

	t.Run("the configured version is used when none is given", func(t *testing.T) {
		g := newFakeGitHub(t)
		g.publishTool(t, SCC, "v1.0.0")
		g.publishTool(t, SCC, "v1.1.0")
		g.setLatest("boyter", "scc", "v1.1.0")
		m, _, _ := newTestManager(t, g, map[string]Settings{"scc": {Version: "v1.0.0"}})

		got, err := m.Install(ctx, "scc", "")
		if err != nil || got.Version != "v1.0.0" {
			t.Fatalf("got %+v err=%v", got, err)
		}
		if g.count("/releases/latest") != 0 {
			t.Error("a configured version must not trigger a latest lookup")
		}
	})

	t.Run("the latest release is used when nothing is configured", func(t *testing.T) {
		g := newFakeGitHub(t)
		g.publishTool(t, SCC, "v1.0.0")
		g.publishTool(t, SCC, "v1.1.0")
		g.setLatest("boyter", "scc", "v1.1.0")
		m, _, _ := newTestManager(t, g, nil)

		got, err := m.Install(ctx, "scc", "")
		if err != nil || got.Version != "v1.1.0" {
			t.Fatalf("got %+v err=%v", got, err)
		}
	})

	t.Run("a failed latest lookup is reported", func(t *testing.T) {
		m, _, _ := newTestManager(t, newFakeGitHub(t), nil)

		_, err := m.Install(ctx, "scc", "")
		if err == nil || !strings.Contains(err.Error(), "determine latest scc version") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestManagerInstallWorksForEveryKnownTool(t *testing.T) {
	for _, name := range Names() {
		t.Run(name, func(t *testing.T) {
			build, _ := Lookup(name)

			g := newFakeGitHub(t)
			g.publishTool(t, build, "v1.2.3")
			m, _, _ := newTestManager(t, g, nil)

			got, err := m.Install(context.Background(), name, "v1.2.3")
			if err != nil {
				t.Fatal(err)
			}

			if got.Name != name || got.Version != "v1.2.3" || got.AlreadyInstalled {
				t.Errorf("got %+v", got)
			}
			if got.Path != m.installer.binaryPath(build("v1.2.3")) {
				t.Errorf("path = %q", got.Path)
			}
			if v := installedVersion(t, got.Path); v != "v1.2.3" {
				t.Errorf("the installed binary reports %q", v)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Update
// ---------------------------------------------------------------------------

func TestManagerUpdate(t *testing.T) {
	ctx := context.Background()

	t.Run("nothing installed means nothing to update", func(t *testing.T) {
		g := newFakeGitHub(t)
		m, _, _ := newTestManager(t, g, nil)

		results, err := m.Update(ctx, nil, false)
		if err != nil || len(results) != 0 {
			t.Fatalf("results=%v err=%v", results, err)
		}
		if g.total() != 0 {
			t.Error("no network access is expected when nothing is managed")
		}
	})

	t.Run("managed tools are updated and others are left alone", func(t *testing.T) {
		g := newFakeGitHub(t)
		g.publishTool(t, SCC, "v1.1.0")
		g.setLatest("boyter", "scc", "v1.1.0")
		m, _, _ := newTestManager(t, g, nil)
		installScript(t, m.installer, SCC, "v1.0.0")

		results, err := m.Update(ctx, nil, false)
		if err != nil || len(results) != 1 {
			t.Fatalf("results=%v err=%v", results, err)
		}

		got := results[0]
		if got.Name != "scc" || got.Previous != "v1.0.0" || got.Latest != "v1.1.0" || !got.Updated {
			t.Errorf("got %+v", got)
		}
		if versions := managedVersions(t, m, "scc"); !slices.Equal(versions, []string{"v1.0.0", "v1.1.0"}) {
			t.Errorf("versions = %v", versions)
		}
		if g.count("gitleaks") != 0 || g.count("osv-scanner") != 0 || g.count("git-sizer") != 0 {
			t.Error("tools without a managed copy were contacted")
		}
	})

	t.Run("already up to date downloads nothing", func(t *testing.T) {
		g := newFakeGitHub(t)
		g.setLatest("boyter", "scc", "v1.1.0")
		m, _, _ := newTestManager(t, g, nil)
		installScript(t, m.installer, SCC, "v1.1.0")

		results, err := m.Update(ctx, []string{"scc"}, false)
		if err != nil || len(results) != 1 || results[0].Updated {
			t.Fatalf("results=%+v err=%v", results, err)
		}
		if g.count("/download/") != 0 || g.count("/releases/tags/") != 0 {
			t.Error("an up-to-date tool must not be downloaded again")
		}
	})

	t.Run("a named tool without a managed copy gets installed", func(t *testing.T) {
		g := newFakeGitHub(t)
		g.publishTool(t, SCC, "v1.1.0")
		g.setLatest("boyter", "scc", "v1.1.0")
		m, _, _ := newTestManager(t, g, nil)

		results, err := m.Update(ctx, []string{"scc"}, false)
		if err != nil || len(results) != 1 {
			t.Fatalf("results=%v err=%v", results, err)
		}
		if got := results[0]; got.Previous != "" || got.Latest != "v1.1.0" || !got.Updated {
			t.Errorf("got %+v", got)
		}
	})

	t.Run("prune removes only releases older than the latest", func(t *testing.T) {
		g := newFakeGitHub(t)
		g.setLatest("boyter", "scc", "v1.1.0")
		m, _, _ := newTestManager(t, g, nil)
		for _, v := range []string{"v1.0.0", "v1.1.0", "v9.0.0"} {
			installScript(t, m.installer, SCC, v)
		}

		results, err := m.Update(ctx, []string{"scc"}, true)
		if err != nil || len(results) != 1 {
			t.Fatalf("results=%v err=%v", results, err)
		}
		if !slices.Equal(results[0].Pruned, []string{"v1.0.0"}) {
			t.Errorf("Pruned = %v", results[0].Pruned)
		}
		if versions := managedVersions(t, m, "scc"); !slices.Equal(versions, []string{"v1.1.0", "v9.0.0"}) {
			t.Errorf("versions = %v", versions)
		}
	})

	t.Run("update then prune replaces the old version", func(t *testing.T) {
		g := newFakeGitHub(t)
		g.publishTool(t, SCC, "v1.2.0")
		g.setLatest("boyter", "scc", "v1.2.0")
		m, _, _ := newTestManager(t, g, nil)
		installScript(t, m.installer, SCC, "v1.0.0")

		results, err := m.Update(ctx, []string{"scc"}, true)
		if err != nil || len(results) != 1 {
			t.Fatalf("results=%v err=%v", results, err)
		}
		if got := results[0]; !got.Updated || !slices.Equal(got.Pruned, []string{"v1.0.0"}) {
			t.Errorf("got %+v", got)
		}
		if versions := managedVersions(t, m, "scc"); !slices.Equal(versions, []string{"v1.2.0"}) {
			t.Errorf("versions = %v", versions)
		}
	})

	t.Run("old versions are kept without prune", func(t *testing.T) {
		g := newFakeGitHub(t)
		g.publishTool(t, SCC, "v1.2.0")
		g.setLatest("boyter", "scc", "v1.2.0")
		m, _, _ := newTestManager(t, g, nil)
		installScript(t, m.installer, SCC, "v1.0.0")

		results, err := m.Update(ctx, []string{"scc"}, false)
		if err != nil || len(results) != 1 || len(results[0].Pruned) != 0 {
			t.Fatalf("results=%+v err=%v", results, err)
		}
		if versions := managedVersions(t, m, "scc"); !slices.Equal(versions, []string{"v1.0.0", "v1.2.0"}) {
			t.Errorf("versions = %v", versions)
		}
	})

	t.Run("one failing tool does not stop the others", func(t *testing.T) {
		g := newFakeGitHub(t)
		g.publishTool(t, SCC, "v1.1.0")
		g.setLatest("boyter", "scc", "v1.1.0") // gitleaks has no releases at all
		m, _, _ := newTestManager(t, g, nil)

		results, err := m.Update(ctx, []string{"gitleaks", "scc"}, false)
		if len(results) != 1 || results[0].Name != "scc" {
			t.Fatalf("results = %+v", results)
		}
		if err == nil || !strings.Contains(err.Error(), "gitleaks: determine latest version") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("unknown names are reported without blocking known ones", func(t *testing.T) {
		g := newFakeGitHub(t)
		g.publishTool(t, SCC, "v1.1.0")
		g.setLatest("boyter", "scc", "v1.1.0")
		m, _, _ := newTestManager(t, g, nil)

		results, err := m.Update(ctx, []string{"nope", "scc"}, false)
		if len(results) != 1 || results[0].Name != "scc" {
			t.Fatalf("results = %+v", results)
		}
		if err == nil || !strings.Contains(err.Error(), `nope: unknown tool "nope"`) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("a failed install keeps the old version and skips pruning", func(t *testing.T) {
		g := newFakeGitHub(t)
		g.publishTool(t, SCC, "v1.1.0")
		asset := toolAsset(t, SCC, "v1.1.0")
		asset.Digest = digestOf([]byte("different"))
		g.publish("boyter", "scc", "v1.1.0", asset)
		g.setLatest("boyter", "scc", "v1.1.0")

		m, _, _ := newTestManager(t, g, nil)
		installScript(t, m.installer, SCC, "v1.0.0")

		results, err := m.Update(ctx, []string{"scc"}, true)
		if len(results) != 0 {
			t.Errorf("results = %+v", results)
		}
		if err == nil || !strings.Contains(err.Error(), "scc:") || !strings.Contains(err.Error(), "checksum mismatch") {
			t.Fatalf("err = %v", err)
		}
		if versions := managedVersions(t, m, "scc"); !slices.Equal(versions, []string{"v1.0.0"}) {
			t.Errorf("versions = %v; the working install must survive a failed update", versions)
		}
	})

	t.Run("prune keeps the pinned version", func(t *testing.T) {
		g := newFakeGitHub(t)
		g.publishTool(t, SCC, "v1.1.0")
		g.setLatest("boyter", "scc", "v1.1.0")
		m, _, _ := newTestManager(t, g, map[string]Settings{"scc": {Version: "v1.0.0"}})
		installScript(t, m.installer, SCC, "v1.0.0")
		installScript(t, m.installer, SCC, "v1.0.5")

		results, err := m.Update(ctx, []string{"scc"}, true)
		if err != nil || len(results) != 1 {
			t.Fatalf("results=%v err=%v", results, err)
		}
		if got := results[0]; got.Pinned != "v1.0.0" || !slices.Equal(got.Pruned, []string{"v1.0.5"}) {
			t.Errorf("got %+v", got)
		}
		if versions := managedVersions(t, m, "scc"); !slices.Equal(versions, []string{"v1.0.0", "v1.1.0"}) {
			t.Errorf("versions = %v", versions)
		}

		// The pin must still resolve after pruning.
		got, err := Resolve(ctx, Request{Spec: SCC, Version: "v1.0.0", installer: m.installer})
		if want := m.installer.binaryPath(SCC("v1.0.0")); err != nil || got != want {
			t.Errorf("Resolve = (%q, %v), want (%q, nil)", got, err, want)
		}
	})
}

// ---------------------------------------------------------------------------
// Uninstall
// ---------------------------------------------------------------------------

func TestManagerUninstall(t *testing.T) {
	ctx := context.Background()

	t.Run("unknown tool", func(t *testing.T) {
		m, _, _ := newTestManager(t, newFakeGitHub(t), nil)

		if _, err := m.Uninstall(ctx, "nope", ""); err == nil || !strings.Contains(err.Error(), "unknown tool") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("nothing installed", func(t *testing.T) {
		m, _, _ := newTestManager(t, newFakeGitHub(t), nil)

		_, err := m.Uninstall(ctx, "scc", "")
		if err == nil || !strings.Contains(err.Error(), "no managed versions of scc are installed") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("malformed version", func(t *testing.T) {
		m, _, _ := newTestManager(t, newFakeGitHub(t), nil)
		installScript(t, m.installer, SCC, "v1.0.0")

		_, err := m.Uninstall(ctx, "scc", "1.0.0")
		if err == nil || !strings.Contains(err.Error(), "version must look like v1.2.3") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("version that is not installed", func(t *testing.T) {
		m, _, _ := newTestManager(t, newFakeGitHub(t), nil)
		installScript(t, m.installer, SCC, "v1.0.0")

		_, err := m.Uninstall(ctx, "scc", "v9.9.9")
		if err == nil || !strings.Contains(err.Error(), "scc v9.9.9 is not installed in the managed tools directory") {
			t.Fatalf("err = %v", err)
		}
		if versions := managedVersions(t, m, "scc"); !slices.Equal(versions, []string{"v1.0.0"}) {
			t.Errorf("versions = %v", versions)
		}
	})

	t.Run("removes one version", func(t *testing.T) {
		m, _, _ := newTestManager(t, newFakeGitHub(t), nil)
		installScript(t, m.installer, SCC, "v1.0.0")
		installScript(t, m.installer, SCC, "v1.1.0")

		removed, err := m.Uninstall(ctx, "scc", "v1.0.0")
		if err != nil || !slices.Equal(removed, []string{"v1.0.0"}) {
			t.Fatalf("removed=%v err=%v", removed, err)
		}
		if versions := managedVersions(t, m, "scc"); !slices.Equal(versions, []string{"v1.1.0"}) {
			t.Errorf("versions = %v", versions)
		}
	})

	t.Run("removes every version, oldest first, and never touches system copies", func(t *testing.T) {
		m, pathDir, _ := newTestManager(t, newFakeGitHub(t), nil)
		onPath := writeScript(t, pathDir, "scc", "2.0.0")
		installScript(t, m.installer, SCC, "v1.1.0")
		installScript(t, m.installer, SCC, "v1.0.0")

		removed, err := m.Uninstall(ctx, "scc", "")
		if err != nil || !slices.Equal(removed, []string{"v1.0.0", "v1.1.0"}) {
			t.Fatalf("removed=%v err=%v", removed, err)
		}
		if exists(filepath.Join(m.installer.root, "scc")) {
			t.Error("the tool directory should be gone")
		}
		if !exists(onPath) {
			t.Error("a copy outside the managed directory was removed")
		}
	})
}
