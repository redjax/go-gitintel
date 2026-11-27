package tools

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/gofrs/flock"
)

const fakeScript = "#!/bin/sh\necho 'faketool version 1.0.0'\n"

func requirePOSIX(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("this test needs POSIX shell scripts and permissions")
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func assertExecutable(t *testing.T, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o100 == 0 {
		t.Errorf("%s is not executable (mode %v)", path, info.Mode())
	}
}

func assertNoStaging(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".install-") {
			t.Errorf("staging directory left behind: %s", entry.Name())
		}
	}
}

func setLimit(t *testing.T, target *int64, value int64) {
	t.Helper()
	old := *target
	*target = value
	t.Cleanup(func() { *target = old })
}

func scriptFor(name, version string) string {
	return "#!/bin/sh\necho '" + name + " version " + version + "'\n"
}

func digestOf(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func installedVersion(t *testing.T, path string) string {
	t.Helper()
	return detectVersion(context.Background(), path, []string{"--version"})
}

// ---------------------------------------------------------------------------
// Archives
// ---------------------------------------------------------------------------

type tarEntry struct {
	Name string
	Data string
	Type byte // zero means a regular file
	Link string
}

func tarGz(t *testing.T, entries ...tarEntry) []byte {
	t.Helper()

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	for _, e := range entries {
		typ := e.Type
		if typ == 0 {
			typ = tar.TypeReg
		}

		header := &tar.Header{Name: e.Name, Typeflag: typ, Mode: 0o755, Linkname: e.Link}
		if typ == tar.TypeReg {
			header.Size = int64(len(e.Data))
		}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			if _, err := tw.Write([]byte(e.Data)); err != nil {
				t.Fatal(err)
			}
		}
	}

	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type zipEntry struct {
	Name string
	Data string
	Mode os.FileMode // zero means 0o755
}

func zipArchive(t *testing.T, entries ...zipEntry) []byte {
	t.Helper()

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	for _, e := range entries {
		mode := e.Mode
		if mode == 0 {
			mode = 0o755
		}

		header := &zip.FileHeader{Name: e.Name, Method: zip.Deflate}
		header.SetMode(mode)

		w, err := zw.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(e.Name, "/") {
			if _, err := io.WriteString(w, e.Data); err != nil {
				t.Fatal(err)
			}
		}
	}

	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// ---------------------------------------------------------------------------
// Fake GitHub (TLS, so the https-only download rule stays in force)
// ---------------------------------------------------------------------------

type fakeAsset struct {
	Name     string
	Data     []byte
	Digest   string // used verbatim when set; computed from Data otherwise
	NoDigest bool   // omit the digest field
	Size     int64  // declared size; defaults to len(Data)
	URL      string // download URL override
	Status   int    // download status override
}

type fakeGitHub struct {
	t   *testing.T
	srv *httptest.Server

	mu           sync.Mutex
	latest       map[string]string
	releases     map[string][]fakeAsset
	requests     []string
	apiHeader    http.Header
	failLatest   int
	failRelease  int
	releaseBody  string
	downloadHook func(w http.ResponseWriter, r *http.Request) bool
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()

	g := &fakeGitHub{
		t:        t,
		latest:   map[string]string{},
		releases: map[string][]fakeAsset{},
	}

	srv := httptest.NewUnstartedServer(http.HandlerFunc(g.serve))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	g.srv = srv
	srv.StartTLS()
	t.Cleanup(srv.Close)

	return g
}

func (g *fakeGitHub) configure(update func(*fakeGitHub)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	update(g)
}

func (g *fakeGitHub) setLatest(owner, repo, tag string) {
	g.configure(func(g *fakeGitHub) { g.latest[owner+"/"+repo] = tag })
}

func (g *fakeGitHub) publish(owner, repo, tag string, assets ...fakeAsset) {
	prepared := make([]fakeAsset, len(assets))
	for n, asset := range assets {
		if asset.Digest == "" && !asset.NoDigest {
			asset.Digest = digestOf(asset.Data)
		}
		prepared[n] = asset
	}
	g.configure(func(g *fakeGitHub) { g.releases[owner+"/"+repo+"/"+tag] = prepared })
}

func (g *fakeGitHub) count(fragment string) int {
	g.mu.Lock()
	defer g.mu.Unlock()

	n := 0
	for _, path := range g.requests {
		if strings.Contains(path, fragment) {
			n++
		}
	}
	return n
}

func (g *fakeGitHub) total() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.requests)
}

func (g *fakeGitHub) lastAPIHeader() http.Header {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.apiHeader
}

func (g *fakeGitHub) assetsFor(key string) ([]fakeAsset, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	assets, ok := g.releases[key]
	return assets, ok
}

func (g *fakeGitHub) serve(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	g.requests = append(g.requests, r.URL.Path)
	if !strings.HasPrefix(r.URL.Path, "/download/") {
		g.apiHeader = r.Header.Clone()
	}
	failLatest, failRelease := g.failLatest, g.failRelease
	body, hook := g.releaseBody, g.downloadHook
	g.mu.Unlock()

	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")

	switch {
	case len(parts) == 5 && parts[0] == "repos" && parts[3] == "releases" && parts[4] == "latest":
		if failLatest != 0 {
			http.Error(w, "forced failure", failLatest)
			return
		}
		g.mu.Lock()
		tag, ok := g.latest[parts[1]+"/"+parts[2]]
		g.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"tag_name": tag})

	case len(parts) == 6 && parts[0] == "repos" && parts[3] == "releases" && parts[4] == "tags":
		if failRelease != 0 {
			http.Error(w, "forced failure", failRelease)
			return
		}
		if body != "" {
			_, _ = io.WriteString(w, body)
			return
		}

		assets, ok := g.assetsFor(parts[1] + "/" + parts[2] + "/" + parts[5])
		if !ok {
			http.NotFound(w, r)
			return
		}

		out := make([]map[string]any, 0, len(assets))
		for _, asset := range assets {
			size := asset.Size
			if size == 0 {
				size = int64(len(asset.Data))
			}
			link := asset.URL
			if link == "" {
				link = g.srv.URL + "/download/" + parts[1] + "/" + parts[2] + "/" + parts[5] + "/" + asset.Name
			}

			entry := map[string]any{"name": asset.Name, "browser_download_url": link, "size": size}
			if !asset.NoDigest {
				entry["digest"] = asset.Digest
			}
			out = append(out, entry)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"assets": out})

	case len(parts) == 5 && parts[0] == "download":
		if hook != nil && hook(w, r) {
			return
		}

		assets, _ := g.assetsFor(parts[1] + "/" + parts[2] + "/" + parts[3])
		for _, asset := range assets {
			if asset.Name != parts[4] {
				continue
			}
			if asset.Status != 0 && asset.Status != http.StatusOK {
				http.Error(w, "forced failure", asset.Status)
				return
			}
			_, _ = w.Write(asset.Data)
			return
		}
		http.NotFound(w, r)

	default:
		http.NotFound(w, r)
	}
}

func (g *fakeGitHub) installerAt(t *testing.T, root string) *Installer {
	t.Helper()

	inst, err := NewInstaller(root)
	if err != nil {
		t.Fatal(err)
	}
	inst.client = g.srv.Client()
	inst.apiBase = g.srv.URL
	return inst
}

func (g *fakeGitHub) installer(t *testing.T) *Installer {
	t.Helper()
	return g.installerAt(t, t.TempDir())
}

// ---------------------------------------------------------------------------
// Fake tools
// ---------------------------------------------------------------------------

func fakeSpecWith(version, asset string, raw bool) Spec {
	return Spec{
		Name:    "faketool",
		Owner:   "acme",
		Repo:    "faketool",
		Version: version,
		AssetName: func(string, string, string) (string, error) {
			return asset, nil
		},
		VersionArgs: []string{"--version"},
		RawBinary:   raw,
	}
}

func fakeSpec(version string) Spec    { return fakeSpecWith(version, "faketool.tar.gz", false) }
func fakeZipSpec(version string) Spec { return fakeSpecWith(version, "faketool.zip", false) }
func fakeRawSpec(version string) Spec { return fakeSpecWith(version, "faketool-raw", true) }

func fakeArchive(t *testing.T) []byte {
	t.Helper()
	return tarGz(t,
		tarEntry{Name: "README.md", Data: "docs"},
		tarEntry{Name: "pkg/" + executableName("faketool"), Data: fakeScript},
	)
}

// newFakeInstall publishes a tar.gz release of "faketool" and returns an
// installer wired to the fake server.
func newFakeInstall(t *testing.T, tag string) (*fakeGitHub, *Installer, Spec) {
	t.Helper()

	g := newFakeGitHub(t)
	g.publish("acme", "faketool", tag, fakeAsset{Name: "faketool.tar.gz", Data: fakeArchive(t)})
	return g, g.installer(t), fakeSpec(tag)
}

// writeInstalled places a binary where the installer expects a managed copy.
func writeInstalled(t *testing.T, inst *Installer, spec Spec, content string) string {
	t.Helper()

	path := inst.binaryPath(spec)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func holdToolLock(t *testing.T, inst *Installer, spec Spec) *flock.Flock {
	t.Helper()

	dir := filepath.Join(inst.root, ".locks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	lock := flock.New(filepath.Join(dir, spec.Name+"-"+spec.Version+".lock"))
	locked, err := lock.TryLock()
	if err != nil || !locked {
		t.Fatalf("could not take lock: locked=%v err=%v", locked, err)
	}
	t.Cleanup(func() { _ = lock.Unlock() })
	return lock
}

// toolAsset builds a release asset for a real registry tool on this platform.
func toolAsset(t *testing.T, build func(string) Spec, tag string) fakeAsset {
	t.Helper()

	spec := build(tag)
	name, err := spec.AssetName(tag, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skipf("no %s release asset for %s/%s", spec.Name, runtime.GOOS, runtime.GOARCH)
	}

	script := scriptFor(spec.Name, strings.TrimPrefix(tag, "v"))
	exe := executableName(spec.Name)

	switch {
	case spec.RawBinary:
		return fakeAsset{Name: name, Data: []byte(script)}
	case strings.HasSuffix(name, ".zip"):
		return fakeAsset{Name: name, Data: zipArchive(t,
			zipEntry{Name: "LICENSE", Data: "license"},
			zipEntry{Name: "bin/" + exe, Data: script},
		)}
	default:
		return fakeAsset{Name: name, Data: tarGz(t,
			tarEntry{Name: "LICENSE", Data: "license"},
			tarEntry{Name: "bin/" + exe, Data: script},
		)}
	}
}

func (g *fakeGitHub) publishTool(t *testing.T, build func(string) Spec, tag string) {
	t.Helper()
	spec := build(tag)
	g.publish(spec.Owner, spec.Repo, tag, toolAsset(t, build, tag))
}

// installScript puts a runnable fake of a registry tool on disk as a managed copy.
func installScript(t *testing.T, inst *Installer, build func(string) Spec, tag string) string {
	t.Helper()
	spec := build(tag)
	return writeInstalled(t, inst, spec, scriptFor(spec.Name, strings.TrimPrefix(tag, "v")))
}

// ---------------------------------------------------------------------------
// Environment isolation
// ---------------------------------------------------------------------------

// isolateTools hides the host's tools from Detect and returns two empty
// directories: one on PATH and one standing in for the "common" locations.
func isolateTools(t *testing.T) (pathDir, extraDir string) {
	t.Helper()
	requirePOSIX(t)

	pathDir, extraDir = t.TempDir(), t.TempDir()

	t.Setenv("PATH", pathDir)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GOBIN", "")
	t.Setenv("GOPATH", "")

	old := commonBinDirs
	commonBinDirs = func() []string { return []string{extraDir} }
	t.Cleanup(func() { commonBinDirs = old })

	return pathDir, extraDir
}

func writeScript(t *testing.T, dir, name, version string) string {
	t.Helper()

	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(scriptFor(name, version)), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}
