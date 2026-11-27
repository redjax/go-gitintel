package tools

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// newToolFixture publishes fake releases of a real registry tool and returns
// an installer wired to the fake server. The last tag becomes "latest".
func newToolFixture(t *testing.T, build func(string) Spec, tags ...string) (*fakeGitHub, *Installer) {
	t.Helper()

	g := newFakeGitHub(t)
	for _, tag := range tags {
		g.publishTool(t, build, tag)
	}
	if len(tags) > 0 {
		last := tags[len(tags)-1]
		spec := build(last)
		g.setLatest(spec.Owner, spec.Repo, last)
	}
	return g, g.installer(t)
}

// ---------------------------------------------------------------------------
// Resolve
// ---------------------------------------------------------------------------

func TestResolveUsesTheConfiguredExecutable(t *testing.T) {
	pathDir, _ := isolateTools(t)
	ctx := context.Background()

	custom := writeScript(t, t.TempDir(), "custom-scc", "9.9.9")
	writeScript(t, pathDir, "scc", "2.0.0") // a machine copy that must lose

	got, err := Resolve(ctx, Request{Spec: SCC, Executable: custom})
	if err != nil || got != custom {
		t.Fatalf("got (%q, %v), want (%q, nil)", got, err, custom)
	}

	// A bare name is looked up on PATH.
	writeScript(t, pathDir, "my-scc", "1.0.0")
	got, err = Resolve(ctx, Request{Spec: SCC, Executable: "my-scc"})
	if want := filepath.Join(pathDir, "my-scc"); err != nil || got != want {
		t.Fatalf("got (%q, %v), want (%q, nil)", got, err, want)
	}

	_, err = Resolve(ctx, Request{Spec: SCC, Executable: "does-not-exist"})
	if err == nil || !strings.Contains(err.Error(), `locate configured scc "does-not-exist"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestResolvePrefersAMachineCopyOverAManagedOne(t *testing.T) {
	pathDir, _ := isolateTools(t)
	g, inst := newToolFixture(t, SCC, "v1.1.0")

	installScript(t, inst, SCC, "v1.0.0")
	onPath := writeScript(t, pathDir, "scc", "3.0.0")

	got, err := Resolve(context.Background(), Request{Spec: SCC, AutoInstall: true, installer: inst})
	if err != nil || got != onPath {
		t.Fatalf("got (%q, %v), want (%q, nil)", got, err, onPath)
	}
	if g.total() != 0 {
		t.Error("finding a machine copy must not touch the network")
	}
}

func TestResolveFindsToolsInCommonDirectories(t *testing.T) {
	_, extraDir := isolateTools(t)
	want := writeScript(t, extraDir, "scc", "1.0.0")

	got, err := Resolve(context.Background(), Request{Spec: SCC, installer: &Installer{}})
	if err != nil || got != want {
		t.Fatalf("got (%q, %v), want (%q, nil)", got, err, want)
	}
}

func TestResolveManagedCopies(t *testing.T) {
	ctx := context.Background()

	t.Run("without auto-install it uses the newest managed copy", func(t *testing.T) {
		isolateTools(t)
		g, inst := newToolFixture(t, SCC)
		installScript(t, inst, SCC, "v1.0.0")
		installScript(t, inst, SCC, "v1.2.0")

		got, err := Resolve(ctx, Request{Spec: SCC, installer: inst})
		if want := inst.binaryPath(SCC("v1.2.0")); err != nil || got != want {
			t.Fatalf("got (%q, %v), want (%q, nil)", got, err, want)
		}
		if g.total() != 0 {
			t.Error("no network access is allowed without auto-install")
		}
	})

	t.Run("without auto-install and no copy it explains how to fix it", func(t *testing.T) {
		isolateTools(t)
		g, inst := newToolFixture(t, SCC, "v1.0.0")

		_, err := Resolve(ctx, Request{Spec: SCC, installer: inst})
		if err == nil {
			t.Fatal("expected an error")
		}
		for _, want := range []string{"was not found on this machine", "tools.scc.path", "tools.auto_install"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("err = %v, want it to mention %q", err, want)
			}
		}
		if g.total() != 0 {
			t.Error("no network access is allowed without auto-install")
		}
	})

	t.Run("a pinned version wins over newer copies", func(t *testing.T) {
		isolateTools(t)
		_, inst := newToolFixture(t, SCC)
		installScript(t, inst, SCC, "v1.0.0")
		installScript(t, inst, SCC, "v1.2.0")

		got, err := Resolve(ctx, Request{Spec: SCC, Version: "v1.0.0", installer: inst})
		if want := inst.binaryPath(SCC("v1.0.0")); err != nil || got != want {
			t.Fatalf("got (%q, %v), want (%q, nil)", got, err, want)
		}
	})

	t.Run("a pinned version that is missing is an error without auto-install", func(t *testing.T) {
		isolateTools(t)
		_, inst := newToolFixture(t, SCC)
		installScript(t, inst, SCC, "v1.2.0")

		_, err := Resolve(ctx, Request{Spec: SCC, Version: "v1.0.0", installer: inst})
		if err == nil || !strings.Contains(err.Error(), "was not found on this machine") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("auto-install downloads the latest release", func(t *testing.T) {
		isolateTools(t)
		g, inst := newToolFixture(t, SCC, "v1.1.0")

		got, err := Resolve(ctx, Request{Spec: SCC, AutoInstall: true, installer: inst})
		if err != nil {
			t.Fatal(err)
		}
		if want := inst.binaryPath(SCC("v1.1.0")); got != want {
			t.Errorf("path = %q, want %q", got, want)
		}
		if v := installedVersion(t, got); v != "v1.1.0" {
			t.Errorf("the installed binary reports %q", v)
		}
		if g.count("/releases/latest") != 1 || g.count("/download/") != 1 {
			t.Errorf("latest lookups=%d downloads=%d", g.count("/releases/latest"), g.count("/download/"))
		}
	})

	t.Run("auto-install reuses an installed latest release", func(t *testing.T) {
		isolateTools(t)
		g, inst := newToolFixture(t, SCC, "v1.1.0")
		want := installScript(t, inst, SCC, "v1.1.0")

		got, err := Resolve(ctx, Request{Spec: SCC, AutoInstall: true, installer: inst})
		if err != nil || got != want {
			t.Fatalf("got (%q, %v), want (%q, nil)", got, err, want)
		}
		if g.count("/download/") != 0 {
			t.Error("nothing should be downloaded")
		}
	})

	t.Run("auto-install of a pinned version skips the latest lookup", func(t *testing.T) {
		isolateTools(t)
		g, inst := newToolFixture(t, SCC, "v1.0.0")

		got, err := Resolve(ctx, Request{Spec: SCC, Version: "v1.0.0", AutoInstall: true, installer: inst})
		if err != nil || got != inst.binaryPath(SCC("v1.0.0")) {
			t.Fatalf("got (%q, %v)", got, err)
		}
		if g.count("/releases/latest") != 0 || g.count("/download/") != 1 {
			t.Errorf("latest lookups=%d downloads=%d", g.count("/releases/latest"), g.count("/download/"))
		}
	})

	t.Run("a failed latest check falls back to the newest managed copy", func(t *testing.T) {
		isolateTools(t)
		g, inst := newToolFixture(t, SCC)
		g.configure(func(g *fakeGitHub) { g.failLatest = 500 })
		want := installScript(t, inst, SCC, "v1.0.0")

		got, err := Resolve(ctx, Request{Spec: SCC, AutoInstall: true, installer: inst})
		if err != nil || got != want {
			t.Fatalf("got (%q, %v), want (%q, nil)", got, err, want)
		}
	})

	t.Run("a failed latest check with nothing installed is an error", func(t *testing.T) {
		isolateTools(t)
		g, inst := newToolFixture(t, SCC)
		g.configure(func(g *fakeGitHub) { g.failLatest = 500 })

		_, err := Resolve(ctx, Request{Spec: SCC, AutoInstall: true, installer: inst})
		if err == nil || !strings.Contains(err.Error(), "determine latest scc version") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("installation failures come with guidance", func(t *testing.T) {
		isolateTools(t)
		g, inst := newToolFixture(t, SCC, "v1.1.0")

		asset := toolAsset(t, SCC, "v1.1.0")
		asset.Digest = digestOf([]byte("different"))
		spec := SCC("v1.1.0")
		g.publish(spec.Owner, spec.Repo, "v1.1.0", asset)

		_, err := Resolve(ctx, Request{Spec: SCC, AutoInstall: true, installer: inst})
		if err == nil {
			t.Fatal("expected an error")
		}
		for _, want := range []string{"install scc v1.1.0", "checksum mismatch", "set tools.scc.path to use an existing copy"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("err = %v, want it to mention %q", err, want)
			}
		}
		if _, ok, _ := inst.Installed(spec); ok {
			t.Error("a tool failing verification was installed")
		}
	})
}

// ---------------------------------------------------------------------------
// Detect and CommonBinDirs
// ---------------------------------------------------------------------------

func TestDetect(t *testing.T) {
	t.Run("not found anywhere", func(t *testing.T) {
		isolateTools(t)

		path, found, err := Detect("scc")
		if path != "" || found || err != nil {
			t.Errorf("got (%q, %v, %v)", path, found, err)
		}
	})

	t.Run("found on PATH", func(t *testing.T) {
		pathDir, _ := isolateTools(t)
		want := writeScript(t, pathDir, "scc", "1.0.0")

		path, found, err := Detect("scc")
		if path != want || !found || err != nil {
			t.Errorf("got (%q, %v, %v), want (%q, true, nil)", path, found, err, want)
		}
	})

	t.Run("common directories are a fallback", func(t *testing.T) {
		_, extraDir := isolateTools(t)
		want := writeScript(t, extraDir, "scc", "1.0.0")

		path, found, err := Detect("scc")
		if path != want || !found || err != nil {
			t.Errorf("got (%q, %v, %v), want (%q, true, nil)", path, found, err, want)
		}
	})

	t.Run("PATH wins over common directories", func(t *testing.T) {
		pathDir, extraDir := isolateTools(t)
		want := writeScript(t, pathDir, "scc", "1.0.0")
		writeScript(t, extraDir, "scc", "2.0.0")

		path, _, err := Detect("scc")
		if path != want || err != nil {
			t.Errorf("got (%q, %v), want (%q, nil)", path, err, want)
		}
	})

	t.Run("files that are not executable are ignored", func(t *testing.T) {
		pathDir, _ := isolateTools(t)
		if err := os.WriteFile(filepath.Join(pathDir, "scc"), []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}

		if _, found, err := Detect("scc"); found || err != nil {
			t.Errorf("found=%v err=%v", found, err)
		}
	})

	t.Run("relative PATH entries are refused", func(t *testing.T) {
		isolateTools(t)

		dir := t.TempDir()
		writeScript(t, dir, "scc", "1.0.0")
		t.Chdir(dir)
		t.Setenv("PATH", ".")

		_, found, err := Detect("scc")
		if found || !errors.Is(err, exec.ErrDot) {
			t.Fatalf("found=%v err=%v, want exec.ErrDot", found, err)
		}
	})
}

func TestCommonBinDirs(t *testing.T) {
	requirePOSIX(t)

	home := t.TempDir()
	gobin := filepath.Join(home, "custom-gobin")
	gp1, gp2 := filepath.Join(home, "gp1"), filepath.Join(home, "gp2")

	t.Setenv("HOME", home)
	t.Setenv("GOBIN", gobin)
	t.Setenv("GOPATH", gp1+string(os.PathListSeparator)+gp2)

	dirs := CommonBinDirs()

	for _, want := range []string{
		gobin,
		filepath.Join(gp1, "bin"),
		filepath.Join(gp2, "bin"),
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, "bin"),
		"/usr/local/bin",
	} {
		if !slices.Contains(dirs, want) {
			t.Errorf("missing %s in %v", want, dirs)
		}
	}

	seen := map[string]bool{}
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) {
			t.Errorf("%q is not absolute", dir)
		}
		if seen[dir] {
			t.Errorf("%q is listed twice", dir)
		}
		seen[dir] = true
	}

	t.Run("a relative GOBIN is ignored", func(t *testing.T) {
		t.Setenv("GOBIN", "relative/bin")

		if slices.Contains(CommonBinDirs(), "relative/bin") {
			t.Error("a relative directory was accepted")
		}
	})

	t.Run("GOPATH defaults to ~/go", func(t *testing.T) {
		t.Setenv("GOPATH", "")

		if !slices.Contains(CommonBinDirs(), filepath.Join(home, "go", "bin")) {
			t.Error("the default GOPATH bin directory is missing")
		}
	})
}

func TestResolveRejectsMalformedPinnedVersions(t *testing.T) {
	pathDir, _ := isolateTools(t)
	g, inst := newToolFixture(t, SCC, "v1.1.0")

	// Even with a machine copy that would otherwise win, a bad pin is an error.
	writeScript(t, pathDir, "scc", "2.0.0")

	for _, version := range []string{"1.0.0", "v1.2", "latest", "v1.2.3-rc1"} {
		_, err := Resolve(context.Background(), Request{Spec: SCC, Version: version, AutoInstall: true, installer: inst})
		if err == nil ||
			!strings.Contains(err.Error(), "invalid tools.scc.version") ||
			!strings.Contains(err.Error(), "version must look like v1.2.3") {
			t.Errorf("%q: err = %v", version, err)
		}
	}

	if g.total() != 0 {
		t.Error("a malformed pin reached the network")
	}
}
