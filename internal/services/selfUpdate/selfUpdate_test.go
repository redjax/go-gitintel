package selfupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeArchive(tag string) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	for _, f := range []struct{ name, body string }{
		{"README.md", "docs"},
		{"gitintel", "binary-" + tag},
	} {
		header := &tar.Header{
			Name: f.name, Mode: 0o755, Size: int64(len(f.body)), Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(header); err != nil {
			panic(err)
		}
		if _, err := tw.Write([]byte(f.body)); err != nil {
			panic(err)
		}
	}

	if err := tw.Close(); err != nil {
		panic(err)
	}
	if err := gz.Close(); err != nil {
		panic(err)
	}

	return buf.Bytes()
}

type fakeForgejo struct {
	srv     *httptest.Server
	latest  string
	corrupt bool
}

// newFake starts a fake release server and returns an Updater aimed at it,
// plus the path of a stand-in executable containing "old".
func newFake(t *testing.T, latest string) (*fakeForgejo, *Updater, string) {
	t.Helper()

	f := &fakeForgejo{latest: latest}
	const api = "/api/v1/repos/redjax/go-gitintel/"

	mux := http.NewServeMux()

	mux.HandleFunc(api+"releases/latest", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": f.latest})
	})

	mux.HandleFunc(api+"releases/tags/", func(w http.ResponseWriter, r *http.Request) {
		tag := strings.TrimPrefix(r.URL.Path, api+"releases/tags/")
		name := assetName("gitintel", tag, "linux", "amd64")
		base := f.srv.URL + "/download/" + tag + "/"

		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": tag,
			"assets": []map[string]any{
				{"name": name, "browser_download_url": base + name, "size": 100},
				{"name": "checksums.txt", "browser_download_url": base + "checksums.txt", "size": 100},
			},
		})
	})

	mux.HandleFunc("/download/", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/download/"), "/", 2)
		tag, name := parts[0], parts[1]
		archive := makeArchive(tag)

		if name == "checksums.txt" {
			sum := sha256.Sum256(archive)
			digest := hex.EncodeToString(sum[:])
			if f.corrupt {
				digest = strings.Repeat("0", 64)
			}
			fmt.Fprintf(w, "%s  %s\n", digest, assetName("gitintel", tag, "linux", "amd64"))
			return
		}

		_, _ = w.Write(archive)
	})

	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)

	target := filepath.Join(t.TempDir(), "gitintel")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}

	u := New(Config{
		APIBase: f.srv.URL + "/api/v1",
		Owner:   "redjax",
		Repo:    "go-gitintel",
		Project: "gitintel",
	})
	u.client = f.srv.Client()
	u.goos, u.goarch = "linux", "amd64"
	u.targetPath = target
	u.allowHTTP = true

	return f, u, target
}

func contents(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

func TestRunReplacesTheExecutable(t *testing.T) {
	_, u, target := newFake(t, "v0.2.0")

	result, err := u.Run(context.Background(), Request{Current: "0.1.0"})
	if err != nil {
		t.Fatal(err)
	}

	if result.Status != StatusUpdated || result.Current != "v0.1.0" || result.Target != "v0.2.0" {
		t.Errorf("result = %+v", result)
	}
	if got := contents(t, target); got != "binary-v0.2.0" {
		t.Errorf("executable = %q", got)
	}
}

func TestRunReportsUpToDate(t *testing.T) {
	_, u, target := newFake(t, "v0.2.0")

	result, err := u.Run(context.Background(), Request{Current: "0.2.0"})
	if err != nil {
		t.Fatal(err)
	}

	if result.Status != StatusUpToDate || contents(t, target) != "old" {
		t.Errorf("result = %+v, executable = %q", result, contents(t, target))
	}
}

func TestRunCheckOnlyChangesNothing(t *testing.T) {
	_, u, target := newFake(t, "v0.2.0")

	result, err := u.Run(context.Background(), Request{Current: "0.1.0", CheckOnly: true})
	if err != nil {
		t.Fatal(err)
	}

	if result.Status != StatusAvailable || contents(t, target) != "old" {
		t.Errorf("result = %+v, executable = %q", result, contents(t, target))
	}
}

func TestRunRejectsAChecksumMismatch(t *testing.T) {
	f, u, target := newFake(t, "v0.2.0")
	f.corrupt = true

	_, err := u.Run(context.Background(), Request{Current: "0.1.0"})
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("err = %v", err)
	}
	if got := contents(t, target); got != "old" {
		t.Errorf("executable changed to %q", got)
	}
}

func TestRunRefusesDevBuildsUnlessForced(t *testing.T) {
	_, u, target := newFake(t, "v0.2.0")

	if _, err := u.Run(context.Background(), Request{Current: "dev"}); !errors.Is(err, ErrDevBuild) {
		t.Fatalf("err = %v, want ErrDevBuild", err)
	}
	if got := contents(t, target); got != "old" {
		t.Fatalf("executable changed to %q", got)
	}

	result, err := u.Run(context.Background(), Request{Current: "dev", Force: true})
	if err != nil || result.Status != StatusUpdated {
		t.Fatalf("forced: result = %+v, err = %v", result, err)
	}
}

func TestRunDowngradesOnlyWhenAskedByName(t *testing.T) {
	_, u, target := newFake(t, "v0.1.0")

	result, err := u.Run(context.Background(), Request{Current: "0.2.0"})
	if err != nil || result.Status != StatusUpToDate {
		t.Fatalf("implicit: result = %+v, err = %v", result, err)
	}

	result, err = u.Run(context.Background(), Request{Current: "0.2.0", Target: "v0.1.0"})
	if err != nil || result.Status != StatusUpdated {
		t.Fatalf("explicit: result = %+v, err = %v", result, err)
	}
	if got := contents(t, target); got != "binary-v0.1.0" {
		t.Errorf("executable = %q", got)
	}
}

func TestRunReportsAMissingPlatformAsset(t *testing.T) {
	_, u, target := newFake(t, "v0.2.0")
	u.goarch = "riscv64"

	_, err := u.Run(context.Background(), Request{Current: "0.1.0"})
	if err == nil || !strings.Contains(err.Error(), "no asset") {
		t.Fatalf("err = %v", err)
	}
	if got := contents(t, target); got != "old" {
		t.Errorf("executable changed to %q", got)
	}
}

func TestRunRejectsAssetsOnAnotherHost(t *testing.T) {
	_, u, _ := newFake(t, "v0.2.0")

	if err := u.checkURL("http://evil.example/gitintel.tar.gz"); err == nil {
		t.Error("expected a URL on a different host to be refused")
	}
}

func TestVersionHelpers(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		force   bool
		want    string
		wantErr bool
	}{
		{raw: "0.1.2", want: "v0.1.2"},
		{raw: "v0.1.2", want: "v0.1.2"},
		{raw: "dev", wantErr: true},
		{raw: "dev", force: true, want: ""},
		{raw: "0.1.3-next", wantErr: true},
		{raw: "0.1.3-next", force: true, want: ""},
	} {
		got, err := normalizeCurrent(tc.raw, tc.force)
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Errorf("normalizeCurrent(%q, %v) = %q, %v", tc.raw, tc.force, got, err)
		}
	}

	if compareVersions("v0.10.0", "v0.9.0") <= 0 || compareVersions("v1.0.0", "v1.0.0") != 0 {
		t.Error("compareVersions does not compare numerically")
	}
}
