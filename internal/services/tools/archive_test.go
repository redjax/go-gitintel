package tools

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testExe = "faketool"

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestExtractTarGzSelectsOnlyTheExecutable(t *testing.T) {
	cases := []struct {
		name    string
		entries []tarEntry
		want    string
		wantErr string
	}{
		{"top-level file", []tarEntry{{Name: testExe, Data: "bin"}}, "bin", ""},
		{"nested file", []tarEntry{{Name: "pkg/dist/" + testExe, Data: "bin"}}, "bin", ""},
		{"other files are ignored", []tarEntry{
			{Name: "README", Data: "r"}, {Name: "LICENSE", Data: "l"}, {Name: "x/" + testExe, Data: "bin"},
		}, "bin", ""},
		{"first match wins", []tarEntry{
			{Name: "a/" + testExe, Data: "first"}, {Name: "b/" + testExe, Data: "second"},
		}, "first", ""},
		{"traversal paths are never used", []tarEntry{{Name: "../../escape/" + testExe, Data: "bin"}}, "bin", ""},
		{"absolute paths are never used", []tarEntry{{Name: "/gitintel-test-abs/" + testExe, Data: "bin"}}, "bin", ""},
		{"directories are skipped", []tarEntry{{Name: testExe, Type: tar.TypeDir}}, "", "was not found"},
		{"symlinks are skipped", []tarEntry{{Name: testExe, Type: tar.TypeSymlink, Link: "/bin/sh"}}, "", "was not found"},
		{"hard links are skipped", []tarEntry{{Name: testExe, Type: tar.TypeLink, Link: "other"}}, "", "was not found"},
		{"similar names do not match", []tarEntry{
			{Name: testExe + "-extra", Data: "x"}, {Name: "x" + testExe, Data: "x"},
		}, "", "was not found"},
		{"empty archive", nil, "", "was not found"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			work := t.TempDir()
			archive := filepath.Join(work, "a.tar.gz")
			dest := filepath.Join(work, "out")
			writeFile(t, archive, tarGz(t, tc.entries...))

			err := extractTarGz(archive, testExe, dest)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}

			if got := readFile(t, dest); got != tc.want {
				t.Errorf("content = %q, want %q", got, tc.want)
			}
			assertExecutable(t, dest)

			// Only the archive and the destination may exist, and nothing outside.
			if entries, _ := os.ReadDir(work); len(entries) != 2 {
				t.Errorf("unexpected files in work directory: %v", entries)
			}
			if exists(filepath.Join(filepath.Dir(work), "escape")) || exists("/gitintel-test-abs") {
				t.Error("an archive path was used on disk")
			}
		})
	}
}

func TestExtractZipSelectsOnlyTheExecutable(t *testing.T) {
	cases := []struct {
		name    string
		entries []zipEntry
		want    string
		wantErr string
	}{
		{"top-level file", []zipEntry{{Name: testExe, Data: "bin"}}, "bin", ""},
		{"nested file", []zipEntry{{Name: "pkg/dist/" + testExe, Data: "bin"}}, "bin", ""},
		{"other files are ignored", []zipEntry{
			{Name: "README", Data: "r"}, {Name: "x/" + testExe, Data: "bin"},
		}, "bin", ""},
		{"first match wins", []zipEntry{
			{Name: "a/" + testExe, Data: "first"}, {Name: "b/" + testExe, Data: "second"},
		}, "first", ""},
		{"traversal paths are never used", []zipEntry{{Name: "../../escape/" + testExe, Data: "bin"}}, "bin", ""},
		{"directory entries are skipped", []zipEntry{{Name: testExe + "/", Mode: os.ModeDir | 0o755}}, "", "was not found"},
		{"symlink entries are skipped", []zipEntry{{Name: testExe, Data: "/bin/sh", Mode: os.ModeSymlink | 0o777}}, "", "was not found"},
		{"similar names do not match", []zipEntry{{Name: testExe + "-extra", Data: "x"}}, "", "was not found"},
		{"empty archive", nil, "", "was not found"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			work := t.TempDir()
			archive := filepath.Join(work, "a.zip")
			dest := filepath.Join(work, "out")
			writeFile(t, archive, zipArchive(t, tc.entries...))

			err := extractZip(archive, testExe, dest)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}

			if got := readFile(t, dest); got != tc.want {
				t.Errorf("content = %q, want %q", got, tc.want)
			}
			assertExecutable(t, dest)

			if entries, _ := os.ReadDir(work); len(entries) != 2 {
				t.Errorf("unexpected files in work directory: %v", entries)
			}
			if exists(filepath.Join(filepath.Dir(work), "escape")) {
				t.Error("an archive path was used on disk")
			}
		})
	}
}

func TestExtractRejectsBrokenArchives(t *testing.T) {
	good := tarGz(t, tarEntry{Name: testExe, Data: strings.Repeat("payload", 200)})

	var plainGzip bytes.Buffer
	gz := gzip.NewWriter(&plainGzip)
	_, _ = gz.Write([]byte("hello, this is not a tar file"))
	_ = gz.Close()

	t.Run("not gzip", func(t *testing.T) {
		work := t.TempDir()
		writeFile(t, filepath.Join(work, "a"), []byte("plain text"))

		err := extractTarGz(filepath.Join(work, "a"), testExe, filepath.Join(work, "out"))
		if err == nil || !strings.Contains(err.Error(), "read gzip archive") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("gzip without a tar inside", func(t *testing.T) {
		work := t.TempDir()
		writeFile(t, filepath.Join(work, "a"), plainGzip.Bytes())

		err := extractTarGz(filepath.Join(work, "a"), testExe, filepath.Join(work, "out"))
		if err == nil || !strings.Contains(err.Error(), "read tar archive") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("truncated tar.gz", func(t *testing.T) {
		work := t.TempDir()
		writeFile(t, filepath.Join(work, "a"), good[:len(good)/2])

		if err := extractTarGz(filepath.Join(work, "a"), testExe, filepath.Join(work, "out")); err == nil {
			t.Fatal("a truncated archive must not extract successfully")
		}
	})

	t.Run("missing archive file", func(t *testing.T) {
		work := t.TempDir()

		err := extractTarGz(filepath.Join(work, "nope"), testExe, filepath.Join(work, "out"))
		if err == nil || !strings.Contains(err.Error(), "open archive") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("not a zip", func(t *testing.T) {
		work := t.TempDir()
		writeFile(t, filepath.Join(work, "a"), []byte("plain text"))

		err := extractZip(filepath.Join(work, "a"), testExe, filepath.Join(work, "out"))
		if err == nil || !strings.Contains(err.Error(), "open zip archive") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("destination already exists", func(t *testing.T) {
		work := t.TempDir()
		writeFile(t, filepath.Join(work, "a"), good)
		writeFile(t, filepath.Join(work, "out"), []byte("existing"))

		err := extractTarGz(filepath.Join(work, "a"), testExe, filepath.Join(work, "out"))
		if err == nil || !strings.Contains(err.Error(), "create executable") {
			t.Fatalf("err = %v", err)
		}
		if got := readFile(t, filepath.Join(work, "out")); got != "existing" {
			t.Errorf("existing file was overwritten: %q", got)
		}
	})
}

func TestExtractEnforcesTheBinarySizeLimit(t *testing.T) {
	setLimit(t, &maxBinaryBytes, 10)

	work := t.TempDir()
	tarPath, zipPath := filepath.Join(work, "a.tar.gz"), filepath.Join(work, "a.zip")
	writeFile(t, tarPath, tarGz(t, tarEntry{Name: testExe, Data: strings.Repeat("x", 100)}))
	writeFile(t, zipPath, zipArchive(t, zipEntry{Name: testExe, Data: strings.Repeat("x", 100)}))

	for name, run := range map[string]func() error{
		"tar.gz": func() error { return extractTarGz(tarPath, testExe, filepath.Join(work, "t")) },
		"zip":    func() error { return extractZip(zipPath, testExe, filepath.Join(work, "z")) },
	} {
		if err := run(); err == nil || !strings.Contains(err.Error(), "exceeded the allowed size") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestExtractChoosesTheReaderByAssetName(t *testing.T) {
	work := t.TempDir()
	tarData := tarGz(t, tarEntry{Name: testExe, Data: "from tar"})
	zipData := zipArchive(t, zipEntry{Name: testExe, Data: "from zip"})

	archive := filepath.Join(work, "download")

	for _, tc := range []struct {
		asset   string
		data    []byte
		want    string
		wantErr string
	}{
		{"tool_1.0.tar.gz", tarData, "from tar", ""},
		{"tool_1.0.zip", zipData, "from zip", ""},
		{"tool_1.0.tgz", tarData, "", "unsupported archive type"},
		{"tool_1.0.7z", tarData, "", "unsupported archive type"},
		{"tool", tarData, "", "unsupported archive type"},
		{"tool.zip", tarData, "", "open zip archive"},
		{"tool.tar.gz", zipData, "", "read gzip archive"},
	} {
		t.Run(tc.asset, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "out")
			writeFile(t, archive, tc.data)

			err := extract(archive, tc.asset, testExe, dest)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := readFile(t, dest); got != tc.want {
				t.Errorf("content = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPromoteRaw(t *testing.T) {
	work := t.TempDir()
	source, dest := filepath.Join(work, "download"), filepath.Join(work, "tool")
	writeFile(t, source, []byte("raw binary"))

	if err := promoteRaw(source, dest); err != nil {
		t.Fatal(err)
	}

	if got := readFile(t, dest); got != "raw binary" {
		t.Errorf("content = %q", got)
	}
	assertExecutable(t, dest)
	if exists(source) {
		t.Error("the download should have been moved, not copied")
	}

	if err := promoteRaw(filepath.Join(work, "missing"), filepath.Join(work, "x")); err == nil {
		t.Error("promoting a missing download should fail")
	}
}
