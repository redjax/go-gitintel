package tools

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Construction and validation
// ---------------------------------------------------------------------------

func TestNewInstaller(t *testing.T) {
	for _, root := range []string{"", "   "} {
		if _, err := NewInstaller(root); err == nil {
			t.Errorf("NewInstaller(%q) should fail", root)
		}
	}

	t.Chdir(t.TempDir())

	inst, err := NewInstaller("tools")
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(inst.root) || filepath.Base(inst.root) != "tools" {
		t.Errorf("root = %q, want an absolute path ending in tools", inst.root)
	}
	if inst.apiBase != githubAPI {
		t.Errorf("apiBase = %q", inst.apiBase)
	}
	if inst.client == nil || inst.client.Timeout <= 0 {
		t.Error("the HTTP client needs a timeout")
	}
}

func TestValidateSpec(t *testing.T) {
	if err := validateSpec(fakeSpec("v1.0.0")); err != nil {
		t.Fatalf("a valid spec was rejected: %v", err)
	}

	bad := []string{"", ".", "..", "../evil", "a/b", `a\b`, ".hidden", "-flag", "has space", "line\nbreak", "trailing\n"}
	fields := map[string]func(*Spec, string){
		"name":    func(s *Spec, v string) { s.Name = v },
		"owner":   func(s *Spec, v string) { s.Owner = v },
		"repo":    func(s *Spec, v string) { s.Repo = v },
		"version": func(s *Spec, v string) { s.Version = v },
	}

	for field, set := range fields {
		for _, value := range bad {
			spec := fakeSpec("v1.0.0")
			set(&spec, value)
			if validateSpec(spec) == nil {
				t.Errorf("%s=%q was accepted", field, value)
			}
		}
	}

	spec := fakeSpec("v1.0.0")
	spec.AssetName = nil
	if validateSpec(spec) == nil {
		t.Error("a spec without an AssetName function was accepted")
	}
}

func TestInstalled(t *testing.T) {
	inst, err := NewInstaller(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	t.Run("not installed", func(t *testing.T) {
		path, ok, err := inst.Installed(fakeSpec("v1.0.0"))
		if path != "" || ok || err != nil {
			t.Errorf("got (%q, %v, %v)", path, ok, err)
		}
	})

	t.Run("installed", func(t *testing.T) {
		spec := fakeSpec("v1.1.0")
		want := writeInstalled(t, inst, spec, "x")

		path, ok, err := inst.Installed(spec)
		if path != want || !ok || err != nil {
			t.Errorf("got (%q, %v, %v), want (%q, true, nil)", path, ok, err, want)
		}
	})

	t.Run("a directory in place of the binary", func(t *testing.T) {
		spec := fakeSpec("v1.2.0")
		if err := os.MkdirAll(inst.binaryPath(spec), 0o700); err != nil {
			t.Fatal(err)
		}

		if _, _, err := inst.Installed(spec); err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("a symlink in place of the binary", func(t *testing.T) {
		requirePOSIX(t)

		spec := fakeSpec("v1.3.0")
		target := filepath.Join(t.TempDir(), "elsewhere")
		writeFile(t, target, []byte("x"))

		if err := os.MkdirAll(filepath.Dir(inst.binaryPath(spec)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, inst.binaryPath(spec)); err != nil {
			t.Fatal(err)
		}

		if _, _, err := inst.Installed(spec); err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("a symlinked binary must be refused, err = %v", err)
		}
	})

	t.Run("invalid spec", func(t *testing.T) {
		spec := fakeSpec("v1.0.0")
		spec.Name = "../evil"

		if _, _, err := inst.Installed(spec); err == nil {
			t.Error("an invalid spec was accepted")
		}
	})
}

// ---------------------------------------------------------------------------
// Ensure: the happy paths
// ---------------------------------------------------------------------------

func TestEnsureInstallsEachAssetKind(t *testing.T) {
	exe := executableName("faketool")

	cases := []struct {
		name  string
		spec  func(string) Spec
		asset fakeAsset
	}{
		{"tar.gz", fakeSpec, fakeAsset{Name: "faketool.tar.gz", Data: fakeArchive(t)}},
		{"zip", fakeZipSpec, fakeAsset{Name: "faketool.zip", Data: zipArchive(t,
			zipEntry{Name: "docs/", Mode: os.ModeDir | 0o755},
			zipEntry{Name: "bin/" + exe, Data: fakeScript},
		)}},
		{"raw binary", fakeRawSpec, fakeAsset{Name: "faketool-raw", Data: []byte(fakeScript)}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := newFakeGitHub(t)
			g.publish("acme", "faketool", "v1.0.0", tc.asset)
			inst := g.installer(t)
			spec := tc.spec("v1.0.0")

			path, err := inst.Ensure(context.Background(), spec)
			if err != nil {
				t.Fatal(err)
			}

			if path != inst.binaryPath(spec) {
				t.Errorf("path = %q, want %q", path, inst.binaryPath(spec))
			}
			if got := readFile(t, path); got != fakeScript {
				t.Errorf("content = %q", got)
			}
			assertExecutable(t, path)
			assertNoStaging(t, inst.root)

			if g.count("/releases/tags/") != 1 || g.count("/download/") != 1 || g.count("/releases/latest") != 0 {
				t.Errorf("unexpected request counts: tags=%d downloads=%d latest=%d",
					g.count("/releases/tags/"), g.count("/download/"), g.count("/releases/latest"))
			}

			before := g.total()
			if _, err := inst.Ensure(context.Background(), spec); err != nil {
				t.Fatal(err)
			}
			if g.total() != before {
				t.Error("an installed tool must not touch the network again")
			}
		})
	}
}

func TestEnsureAcceptsAnUppercaseDigest(t *testing.T) {
	g := newFakeGitHub(t)
	data := fakeArchive(t)
	g.publish("acme", "faketool", "v1.0.0", fakeAsset{
		Name: "faketool.tar.gz", Data: data,
		Digest: "sha256:" + strings.ToUpper(strings.TrimPrefix(digestOf(data), "sha256:")),
	})

	if _, err := g.installer(t).Ensure(context.Background(), fakeSpec("v1.0.0")); err != nil {
		t.Fatal(err)
	}
}

func TestEnsureKeepsVersionsSeparate(t *testing.T) {
	g := newFakeGitHub(t)
	for _, tag := range []string{"v1.0.0", "v1.1.0"} {
		g.publish("acme", "faketool", tag, fakeAsset{Name: "faketool.tar.gz", Data: fakeArchive(t)})
	}
	inst := g.installer(t)

	a, err := inst.Ensure(context.Background(), fakeSpec("v1.0.0"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := inst.Ensure(context.Background(), fakeSpec("v1.1.0"))
	if err != nil {
		t.Fatal(err)
	}

	if a == b {
		t.Fatal("versions must install to different paths")
	}

	versions, err := inst.InstalledVersions(fakeSpec(""))
	if err != nil || !slices.Equal(versions, []string{"v1.0.0", "v1.1.0"}) {
		t.Errorf("versions = %v err=%v", versions, err)
	}
}

// Documents CURRENT behavior: Ensure only validates that a version is a safe
// file name, while listing and pruning only understand vMAJOR.MINOR.PATCH. A
// pinned version without the "v" installs, but is then invisible to
// InstalledVersions, `tools list`, update, and uninstall. Update this test if
// you validate tools.<tool>.version up front.
func TestEnsureRejectsVersionsThatAreNotReleaseTags(t *testing.T) {
	ctx := context.Background()

	g := newFakeGitHub(t)
	inst := g.installer(t)

	for _, version := range []string{"1.0.0", "v1.2", "v1.2.3-rc1", "v1.2.3.4", "latest", "V1.2.3"} {
		spec := fakeSpec(version)

		if _, err := inst.Ensure(ctx, spec); err == nil || !strings.Contains(err.Error(), "version must look like v1.2.3") {
			t.Errorf("Ensure(%q): err = %v", version, err)
		}
		if _, _, err := inst.Installed(spec); err == nil {
			t.Errorf("Installed(%q) accepted the version", version)
		}
		if err := inst.Uninstall(ctx, spec); err == nil {
			t.Errorf("Uninstall(%q) accepted the version", version)
		}
	}

	if g.total() != 0 {
		t.Error("an invalid version reached the network")
	}
	if exists(filepath.Join(inst.root, "faketool")) {
		t.Error("an invalid version created files on disk")
	}
}

func TestValidateVersion(t *testing.T) {
	for _, valid := range []string{"v0.0.0", "v1.2.3", "v10.20.30"} {
		if err := ValidateVersion(valid); err != nil {
			t.Errorf("ValidateVersion(%q) = %v", valid, err)
		}
	}

	for _, invalid := range []string{"", "1.2.3", "v1", "v1.2", "v1.2.3-rc1", "v1.2.3.4", "latest", "V1.2.3", " v1.2.3", "v1.2.3\n"} {
		err := ValidateVersion(invalid)
		if err == nil || !strings.Contains(err.Error(), "version must look like v1.2.3") {
			t.Errorf("ValidateVersion(%q) = %v", invalid, err)
		}
	}
}

// ---------------------------------------------------------------------------
// Ensure: refusing bad or unverifiable downloads
// ---------------------------------------------------------------------------

func TestEnsureRefusesUnverifiedDownloads(t *testing.T) {
	good := fakeArchive(t)

	cases := []struct {
		name      string
		asset     fakeAsset
		wantErr   string
		downloads int
	}{
		{"no digest published", fakeAsset{Name: "faketool.tar.gz", Data: good, NoDigest: true}, "no published sha256 digest", 0},
		{"empty sha256 value", fakeAsset{Name: "faketool.tar.gz", Data: good, Digest: "sha256:"}, "no published sha256 digest", 0},
		{"different algorithm", fakeAsset{Name: "faketool.tar.gz", Data: good, Digest: "md5:d41d8cd98f00b204e9800998ecf8427e"}, "no published sha256 digest", 0},
		{"digest of other content", fakeAsset{Name: "faketool.tar.gz", Data: good, Digest: digestOf([]byte("something else"))}, "checksum mismatch", 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := newFakeGitHub(t)
			g.publish("acme", "faketool", "v1.0.0", tc.asset)
			inst := g.installer(t)
			spec := fakeSpec("v1.0.0")

			_, err := inst.Ensure(context.Background(), spec)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
			}

			if got := g.count("/download/"); got != tc.downloads {
				t.Errorf("downloads = %d, want %d", got, tc.downloads)
			}
			if _, ok, _ := inst.Installed(spec); ok {
				t.Error("the tool was installed despite the failure")
			}
			if exists(filepath.Join(inst.root, "faketool", "v1.0.0")) {
				t.Error("a version directory was created for a failed install")
			}
			assertNoStaging(t, inst.root)
		})
	}
}

func TestEnsureReportsAMissingAsset(t *testing.T) {
	g := newFakeGitHub(t)
	g.publish("acme", "faketool", "v1.0.0", fakeAsset{Name: "other.zip", Data: []byte("x")})

	_, err := g.installer(t).Ensure(context.Background(), fakeSpec("v1.0.0"))
	if err == nil ||
		!strings.Contains(err.Error(), `no asset "faketool.tar.gz"`) ||
		!strings.Contains(err.Error(), "other.zip") {
		t.Fatalf("err = %v, want it to name the missing asset and list what exists", err)
	}
}

func TestEnsureRejectsInsecureAssetURLs(t *testing.T) {
	g := newFakeGitHub(t)
	inst := g.installer(t)

	for _, link := range []string{
		"http://example.invalid/faketool.tar.gz",
		"file:///etc/passwd",
		"ftp://example.invalid/faketool.tar.gz",
		"/relative/path",
	} {
		g.publish("acme", "faketool", "v1.0.0", fakeAsset{Name: "faketool.tar.gz", Data: fakeArchive(t), URL: link})

		_, err := inst.Ensure(context.Background(), fakeSpec("v1.0.0"))
		if err == nil || !strings.Contains(err.Error(), "must use https") {
			t.Errorf("%s: err = %v", link, err)
		}
	}

	if g.count("/download/") != 0 {
		t.Error("an insecure URL must never be requested")
	}
}

func TestEnsureReportsHTTPFailures(t *testing.T) {
	cases := []struct {
		name    string
		setup   func(t *testing.T, g *fakeGitHub)
		wantErr []string
	}{
		{"release is not published", func(t *testing.T, g *fakeGitHub) {
			g.configure(func(g *fakeGitHub) { delete(g.releases, "acme/faketool/v1.0.0") })
		}, []string{"fetch release metadata", "404"}},

		{"API error", func(t *testing.T, g *fakeGitHub) {
			g.configure(func(g *fakeGitHub) { g.failRelease = http.StatusInternalServerError })
		}, []string{"fetch release metadata", "500"}},

		{"API returns garbage", func(t *testing.T, g *fakeGitHub) {
			g.configure(func(g *fakeGitHub) { g.releaseBody = "{not json" })
		}, []string{"fetch release metadata"}},

		{"download is missing", func(t *testing.T, g *fakeGitHub) {
			g.publish("acme", "faketool", "v1.0.0", fakeAsset{Name: "faketool.tar.gz", Data: fakeArchive(t), Status: http.StatusNotFound})
		}, []string{"download faketool.tar.gz", "404"}},

		{"download fails", func(t *testing.T, g *fakeGitHub) {
			g.publish("acme", "faketool", "v1.0.0", fakeAsset{Name: "faketool.tar.gz", Data: fakeArchive(t), Status: http.StatusInternalServerError})
		}, []string{"download faketool.tar.gz", "500"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g, inst, spec := newFakeInstall(t, "v1.0.0")
			tc.setup(t, g)

			_, err := inst.Ensure(context.Background(), spec)
			if err == nil {
				t.Fatal("expected an error")
			}
			for _, want := range tc.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("err = %v, want it to mention %q", err, want)
				}
			}

			if _, ok, _ := inst.Installed(spec); ok {
				t.Error("the tool was installed despite the failure")
			}
			assertNoStaging(t, inst.root)
		})
	}
}

func TestEnsureEnforcesSizeLimits(t *testing.T) {
	ctx := context.Background()

	t.Run("declared size over the limit", func(t *testing.T) {
		setLimit(t, &maxDownloadBytes, 1024)

		g := newFakeGitHub(t)
		g.publish("acme", "faketool", "v1.0.0", fakeAsset{Name: "faketool.tar.gz", Data: fakeArchive(t), Size: 5000})

		_, err := g.installer(t).Ensure(ctx, fakeSpec("v1.0.0"))
		if err == nil || !strings.Contains(err.Error(), "larger than the allowed limit") {
			t.Fatalf("err = %v", err)
		}
		if g.count("/download/") != 0 {
			t.Error("an oversized asset must not be downloaded")
		}
	})

	t.Run("body over the limit despite a small declared size", func(t *testing.T) {
		setLimit(t, &maxDownloadBytes, 100)

		g := newFakeGitHub(t)
		g.publish("acme", "faketool", "v1.0.0", fakeAsset{
			Name: "faketool.tar.gz", Data: bytes.Repeat([]byte("A"), 500), Size: 10,
		})
		inst := g.installer(t)

		_, err := inst.Ensure(ctx, fakeSpec("v1.0.0"))
		if err == nil || !strings.Contains(err.Error(), "exceeded the allowed size") {
			t.Fatalf("err = %v", err)
		}
		assertNoStaging(t, inst.root)
	})

	t.Run("extracted binary over the limit", func(t *testing.T) {
		setLimit(t, &maxBinaryBytes, 10)

		_, inst, spec := newFakeInstall(t, "v1.0.0")

		_, err := inst.Ensure(ctx, spec)
		if err == nil || !strings.Contains(err.Error(), "exceeded the allowed size") {
			t.Fatalf("err = %v", err)
		}
		if _, ok, _ := inst.Installed(spec); ok {
			t.Error("an oversized binary was installed")
		}
		assertNoStaging(t, inst.root)
	})

	t.Run("API response over the limit", func(t *testing.T) {
		setLimit(t, &maxAPIBytes, 10)

		g, inst, spec := newFakeInstall(t, "v1.0.0")

		_, err := inst.Ensure(ctx, spec)
		if err == nil || !strings.Contains(err.Error(), "fetch release metadata") {
			t.Fatalf("err = %v", err)
		}
		if g.count("/download/") != 0 {
			t.Error("nothing should be downloaded after a bad API response")
		}
	})
}

func TestEnsureDetectsTruncatedDownloads(t *testing.T) {
	g, inst, spec := newFakeInstall(t, "v1.0.0")
	g.configure(func(g *fakeGitHub) {
		g.downloadHook = func(w http.ResponseWriter, r *http.Request) bool {
			w.Header().Set("Content-Length", "100000")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("short"))
			return true
		}
	})

	if _, err := inst.Ensure(context.Background(), spec); err == nil {
		t.Fatal("a truncated download must fail")
	}
	if _, ok, _ := inst.Installed(spec); ok {
		t.Error("a truncated download was installed")
	}
	assertNoStaging(t, inst.root)
}

// ---------------------------------------------------------------------------
// Ensure: cancellation, locking, concurrency, recovery
// ---------------------------------------------------------------------------

func TestEnsureHonorsContext(t *testing.T) {
	t.Run("already cancelled", func(t *testing.T) {
		g, inst, spec := newFakeInstall(t, "v1.0.0")

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		if _, err := inst.Ensure(ctx, spec); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if g.total() != 0 {
			t.Error("a cancelled install must not contact the network")
		}
	})

	t.Run("stalled download", func(t *testing.T) {
		g, inst, spec := newFakeInstall(t, "v1.0.0")
		g.configure(func(g *fakeGitHub) {
			g.downloadHook = func(w http.ResponseWriter, r *http.Request) bool {
				<-r.Context().Done()
				return true
			}
		})

		ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
		defer cancel()

		start := time.Now()
		_, err := inst.Ensure(ctx, spec)

		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want context.DeadlineExceeded", err)
		}
		if time.Since(start) > 5*time.Second {
			t.Error("the timeout was not honored promptly")
		}
		if _, ok, _ := inst.Installed(spec); ok {
			t.Error("an interrupted install left a binary behind")
		}
		assertNoStaging(t, inst.root)
	})
}

func TestEnsureReusesAnInstallFinishedWhileWaitingForTheLock(t *testing.T) {
	g, inst, spec := newFakeInstall(t, "v1.0.0")
	lock := holdToolLock(t, inst, spec)

	type outcome struct {
		path string
		err  error
	}
	done := make(chan outcome, 1)

	go func() {
		path, err := inst.Ensure(context.Background(), spec)
		done <- outcome{path, err}
	}()

	// Let Ensure notice the tool is missing and start waiting, then play the
	// part of another process that finishes the install and releases the lock.
	time.Sleep(200 * time.Millisecond)
	want := writeInstalled(t, inst, spec, "installed by someone else")
	if err := lock.Unlock(); err != nil {
		t.Fatal(err)
	}

	select {
	case got := <-done:
		if got.err != nil || got.path != want {
			t.Fatalf("got (%q, %v), want (%q, nil)", got.path, got.err, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Ensure did not return after the lock was released")
	}

	if got := readFile(t, want); got != "installed by someone else" {
		t.Errorf("the other install was overwritten: %q", got)
	}
	if g.total() != 0 {
		t.Error("nothing should be downloaded when another process already installed the tool")
	}
}

func TestEnsureTimesOutWhileAnotherInstallHoldsTheLock(t *testing.T) {
	g, inst, spec := newFakeInstall(t, "v1.0.0")
	lock := holdToolLock(t, inst, spec)

	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()

	_, err := inst.Ensure(ctx, spec)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "lock faketool installation") {
		t.Fatalf("err = %v", err)
	}
	if g.total() != 0 {
		t.Error("nothing should be downloaded without the lock")
	}

	if err := lock.Unlock(); err != nil {
		t.Fatal(err)
	}
	if _, err := inst.Ensure(context.Background(), spec); err != nil {
		t.Fatalf("Ensure after the lock was released: %v", err)
	}
}

func TestEnsureConcurrentCallsDownloadOnce(t *testing.T) {
	g, first, spec := newFakeInstall(t, "v1.0.0")

	const workers = 5
	var wg sync.WaitGroup
	paths := make([]string, workers)
	errs := make([]error, workers)

	for n := 0; n < workers; n++ {
		inst := g.installerAt(t, first.root)

		wg.Add(1)
		go func(n int, inst *Installer) {
			defer wg.Done()
			paths[n], errs[n] = inst.Ensure(context.Background(), spec)
		}(n, inst)
	}
	wg.Wait()

	for n := range workers {
		if errs[n] != nil {
			t.Fatalf("worker %d: %v", n, errs[n])
		}
		if paths[n] != paths[0] {
			t.Errorf("worker %d got %q, worker 0 got %q", n, paths[n], paths[0])
		}
	}

	if got := g.count("/download/"); got != 1 {
		t.Errorf("the archive was downloaded %d times, want 1", got)
	}
	if got := g.count("/releases/tags/"); got != 1 {
		t.Errorf("release metadata was fetched %d times, want 1", got)
	}
}

func TestEnsureRecoversAfterAFailedInstall(t *testing.T) {
	g, inst, spec := newFakeInstall(t, "v1.0.0")

	g.publish("acme", "faketool", "v1.0.0", fakeAsset{
		Name: "faketool.tar.gz", Data: fakeArchive(t), Digest: digestOf([]byte("wrong")),
	})
	if _, err := inst.Ensure(context.Background(), spec); err == nil {
		t.Fatal("the corrupted release should have failed")
	}

	// The lock was released and nothing partial remains, so a fixed release installs.
	g.publish("acme", "faketool", "v1.0.0", fakeAsset{Name: "faketool.tar.gz", Data: fakeArchive(t)})

	path, err := inst.Ensure(context.Background(), spec)
	if err != nil {
		t.Fatalf("retry after failure: %v", err)
	}
	if got := readFile(t, path); got != fakeScript {
		t.Errorf("content = %q", got)
	}
}

func TestEnsureFastPathNeedsNoNetwork(t *testing.T) {
	inst, err := NewInstaller(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	inst.apiBase = "https://127.0.0.1:1" // nothing listens here

	spec := fakeSpec("v1.0.0")
	want := writeInstalled(t, inst, spec, "x")

	got, err := inst.Ensure(context.Background(), spec)
	if err != nil || got != want {
		t.Fatalf("got (%q, %v), want (%q, nil)", got, err, want)
	}
}

// ---------------------------------------------------------------------------
// LatestVersion
// ---------------------------------------------------------------------------

func TestLatestVersion(t *testing.T) {
	ctx := context.Background()

	t.Run("returns the tag and sends the expected headers", func(t *testing.T) {
		g := newFakeGitHub(t)
		g.setLatest("acme", "faketool", "v2.3.4")

		got, err := g.installer(t).LatestVersion(ctx, fakeSpec(""))
		if err != nil || got != "v2.3.4" {
			t.Fatalf("got (%q, %v)", got, err)
		}

		if g.count("/repos/acme/faketool/releases/latest") != 1 {
			t.Error("the latest-release endpoint was not requested exactly once")
		}

		header := g.lastAPIHeader()
		if header.Get("User-Agent") != "gitintel" || header.Get("Accept") != "application/vnd.github+json" {
			t.Errorf("unexpected headers: %v", header)
		}
	})

	t.Run("rejects tags that are not vMAJOR.MINOR.PATCH", func(t *testing.T) {
		g := newFakeGitHub(t)
		inst := g.installer(t)

		for _, tag := range []string{"v1.2.3-rc1", "1.2.3", "v1.2", "latest", "v1.2.3.4", ""} {
			g.setLatest("acme", "faketool", tag)

			_, err := inst.LatestVersion(ctx, fakeSpec(""))
			if err == nil || !strings.Contains(err.Error(), "is not a vMAJOR.MINOR.PATCH version") {
				t.Errorf("tag %q: err = %v", tag, err)
			}
		}
	})

	t.Run("reports API failures", func(t *testing.T) {
		g := newFakeGitHub(t)
		inst := g.installer(t)

		_, err := inst.LatestVersion(ctx, fakeSpec(""))
		if err == nil || !strings.Contains(err.Error(), "fetch latest release") || !strings.Contains(err.Error(), "404") {
			t.Errorf("unknown repository: err = %v", err)
		}

		for _, status := range []int{http.StatusForbidden, http.StatusInternalServerError} {
			g.configure(func(g *fakeGitHub) { g.failLatest = status })

			_, err := inst.LatestVersion(ctx, fakeSpec(""))
			if err == nil || !strings.Contains(err.Error(), "fetch latest release") {
				t.Errorf("status %d: err = %v", status, err)
			}
		}
	})

	t.Run("rejects an unsafe owner or repository before any request", func(t *testing.T) {
		g := newFakeGitHub(t)
		inst := g.installer(t)

		for _, mutate := range []func(*Spec){
			func(s *Spec) { s.Owner = "../x" },
			func(s *Spec) { s.Repo = "a/b" },
		} {
			spec := fakeSpec("")
			mutate(&spec)

			if _, err := inst.LatestVersion(ctx, spec); err == nil || !strings.Contains(err.Error(), "invalid tool specification") {
				t.Errorf("err = %v", err)
			}
		}
		if g.total() != 0 {
			t.Error("an invalid spec must not reach the network")
		}
	})

	t.Run("honors cancellation", func(t *testing.T) {
		g := newFakeGitHub(t)
		g.setLatest("acme", "faketool", "v1.0.0")

		cancelled, cancel := context.WithCancel(ctx)
		cancel()

		if _, err := g.installer(t).LatestVersion(cancelled, fakeSpec("")); !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v", err)
		}
	})
}

// ---------------------------------------------------------------------------
// Version ordering and listing
// ---------------------------------------------------------------------------

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v1.2.3", "v1.2.3", 0},
		{"v1.2.3", "v1.2.4", -1},
		{"v1.2.4", "v1.2.3", 1},
		{"v1.9.0", "v1.10.0", -1}, // numeric, not lexical
		{"v1.10.0", "v1.9.0", 1},
		{"v2.0.0", "v1.99.99", 1},
		{"v0.9.9", "v1.0.0", -1},
	}

	for _, tc := range cases {
		if got := compareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("compareVersions(%s, %s) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestInstalledVersionsAndNewestInstalled(t *testing.T) {
	inst, err := NewInstaller(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := fakeSpec("")

	versions, err := inst.InstalledVersions(base)
	if err != nil || versions == nil || len(versions) != 0 {
		t.Fatalf("nothing installed: got %#v err=%v, want an empty non-nil slice", versions, err)
	}
	if _, _, ok, err := inst.NewestInstalled(base); ok || err != nil {
		t.Fatalf("NewestInstalled with nothing installed: ok=%v err=%v", ok, err)
	}

	for _, v := range []string{"v1.10.0", "v1.9.0", "v2.0.0", "v1.2.3"} {
		writeInstalled(t, inst, fakeSpec(v), "x")
	}

	// Entries that must be ignored.
	toolDir := filepath.Join(inst.root, "faketool")
	writeInstalled(t, inst, fakeSpec("4.1.0"), "x")  // no v prefix
	writeInstalled(t, inst, fakeSpec("latest"), "x") // not a version
	if err := os.MkdirAll(filepath.Join(toolDir, "v1.0.0"), 0o700); err != nil {
		t.Fatal(err) // directory without a binary
	}
	writeFile(t, filepath.Join(toolDir, "v3.0.0"), []byte("x")) // a plain file
	if err := os.MkdirAll(inst.binaryPath(fakeSpec("v1.0.1")), 0o700); err != nil {
		t.Fatal(err) // the "binary" is a directory
	}

	want := []string{"v1.2.3", "v1.9.0", "v1.10.0", "v2.0.0"}

	versions, err = inst.InstalledVersions(base)
	if err != nil || !slices.Equal(versions, want) {
		t.Fatalf("versions = %v err=%v, want %v", versions, err, want)
	}

	version, path, ok, err := inst.NewestInstalled(base)
	if err != nil || !ok || version != "v2.0.0" || path != inst.binaryPath(fakeSpec("v2.0.0")) {
		t.Errorf("NewestInstalled = (%q, %q, %v, %v)", version, path, ok, err)
	}

	bad := fakeSpec("")
	bad.Name = "../evil"
	if _, err := inst.InstalledVersions(bad); err == nil {
		t.Error("an unsafe tool name was accepted")
	}
}

// ---------------------------------------------------------------------------
// Uninstall
// ---------------------------------------------------------------------------

func TestUninstall(t *testing.T) {
	ctx := context.Background()

	newInstaller := func(t *testing.T) *Installer {
		t.Helper()
		inst, err := NewInstaller(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return inst
	}

	t.Run("removes only the requested version", func(t *testing.T) {
		inst := newInstaller(t)
		a := writeInstalled(t, inst, fakeSpec("v1.0.0"), "x")
		b := writeInstalled(t, inst, fakeSpec("v1.1.0"), "x")

		if err := inst.Uninstall(ctx, fakeSpec("v1.0.0")); err != nil {
			t.Fatal(err)
		}
		if exists(a) || !exists(b) {
			t.Fatalf("a exists=%v, b exists=%v; want a removed and b kept", exists(a), exists(b))
		}

		if err := inst.Uninstall(ctx, fakeSpec("v1.1.0")); err != nil {
			t.Fatal(err)
		}
		if exists(filepath.Join(inst.root, "faketool")) {
			t.Error("the tool directory should be removed once its last version is gone")
		}
	})

	t.Run("something that is not installed is not an error", func(t *testing.T) {
		if err := newInstaller(t).Uninstall(ctx, fakeSpec("v9.9.9")); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("leaves other tools alone", func(t *testing.T) {
		inst := newInstaller(t)
		other := fakeSpec("v1.0.0")
		other.Name = "othertool"

		kept := writeInstalled(t, inst, other, "x")
		writeInstalled(t, inst, fakeSpec("v1.0.0"), "x")

		if err := inst.Uninstall(ctx, fakeSpec("v1.0.0")); err != nil {
			t.Fatal(err)
		}
		if !exists(kept) {
			t.Error("another tool was removed")
		}
	})

	t.Run("refuses a file in place of the version directory", func(t *testing.T) {
		inst := newInstaller(t)
		if err := os.MkdirAll(filepath.Join(inst.root, "faketool"), 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(inst.root, "faketool", "v1.0.0")
		writeFile(t, path, []byte("x"))

		err := inst.Uninstall(ctx, fakeSpec("v1.0.0"))
		if err == nil || !strings.Contains(err.Error(), "not a directory") || !exists(path) {
			t.Fatalf("err = %v, file exists=%v", err, exists(path))
		}
	})

	t.Run("does not follow a symlinked version directory", func(t *testing.T) {
		requirePOSIX(t)

		inst := newInstaller(t)
		outside := t.TempDir()
		marker := filepath.Join(outside, "marker")
		writeFile(t, marker, []byte("keep"))

		if err := os.MkdirAll(filepath.Join(inst.root, "faketool"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(inst.root, "faketool", "v1.0.0")); err != nil {
			t.Fatal(err)
		}

		err := inst.Uninstall(ctx, fakeSpec("v1.0.0"))
		if err == nil || !strings.Contains(err.Error(), "not a directory") {
			t.Fatalf("err = %v", err)
		}
		if !exists(marker) {
			t.Fatal("Uninstall followed a symlink and deleted files outside the tools directory")
		}
	})

	t.Run("rejects an invalid spec", func(t *testing.T) {
		spec := fakeSpec("v1.0.0")
		spec.Name = "../evil"

		if err := newInstaller(t).Uninstall(ctx, spec); err == nil {
			t.Error("an unsafe name was accepted")
		}
	})

	t.Run("respects the install lock", func(t *testing.T) {
		inst := newInstaller(t)
		spec := fakeSpec("v1.0.0")
		binary := writeInstalled(t, inst, spec, "x")
		lock := holdToolLock(t, inst, spec)

		timeout, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
		defer cancel()

		err := inst.Uninstall(timeout, spec)
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "lock faketool") {
			t.Fatalf("err = %v", err)
		}
		if !exists(binary) {
			t.Fatal("a locked tool was removed")
		}

		if err := lock.Unlock(); err != nil {
			t.Fatal(err)
		}
		if err := inst.Uninstall(ctx, spec); err != nil || exists(binary) {
			t.Fatalf("Uninstall after unlock: err=%v, binary exists=%v", err, exists(binary))
		}
	})

	t.Run("honors cancellation", func(t *testing.T) {
		inst := newInstaller(t)
		spec := fakeSpec("v1.0.0")
		binary := writeInstalled(t, inst, spec, "x")

		cancelled, cancel := context.WithCancel(ctx)
		cancel()

		if err := inst.Uninstall(cancelled, spec); !errors.Is(err, context.Canceled) || !exists(binary) {
			t.Fatalf("err = %v, binary exists=%v", err, exists(binary))
		}
	})
}
