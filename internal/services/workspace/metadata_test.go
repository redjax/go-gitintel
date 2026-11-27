package workspace

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const testID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
const otherID = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

// A Service literal avoids needing git for tests that only touch metadata.
func newMetadataService(t *testing.T) *Service {
	t.Helper()
	return &Service{root: t.TempDir()}
}

func validEntry(id string) Entry {
	return Entry{
		Version:         metadataVersion,
		ID:              id,
		RepositoryLabel: "github.com/acme/widgets",
		Ref:             "HEAD",
		Commit:          "abc123",
		CreatedAt:       time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		RefreshedAt:     time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC),
	}
}

func entryJSON(t *testing.T, mutate func(*Entry)) string {
	t.Helper()

	entry := validEntry(testID)
	mutate(&entry)

	data, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeRawMetadata(t *testing.T, s *Service, id, content string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Join(s.root, ".metadata"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.metadataPath(id), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func sameEntry(a, b Entry) bool {
	return a.Version == b.Version && a.ID == b.ID &&
		a.RepositoryLabel == b.RepositoryLabel && a.Ref == b.Ref &&
		a.Commit == b.Commit && a.CreatedAt.Equal(b.CreatedAt) &&
		a.RefreshedAt.Equal(b.RefreshedAt)
}

func TestValidID(t *testing.T) {
	cases := []struct {
		name string
		id   string
		want bool
	}{
		{"64 lowercase hex", testID, true},
		{"another valid id", otherID, true},
		{"uppercase", strings.ToUpper(testID), false},
		{"too short", testID[:63], false},
		{"too long", testID + "0", false},
		{"non-hex character", strings.Repeat("g", 64), false},
		{"empty", "", false},
		{"path traversal", "../" + testID[:61], false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := validID(tc.id); got != tc.want {
				t.Errorf("validID(%q) = %v, want %v", tc.id, got, tc.want)
			}
		})
	}
}

func TestMetadataPathLayout(t *testing.T) {
	s := &Service{root: "/data/ws"}

	want := filepath.Join("/data/ws", ".metadata", testID+".json")
	if got := s.metadataPath(testID); got != want {
		t.Errorf("metadataPath = %q, want %q", got, want)
	}
}

// Field names are persisted on disk and printed by `workspace` commands.
func TestEntryJSONContract(t *testing.T) {
	data, err := json.Marshal(Details{Entry: validEntry(testID), Path: "/data/ws/x"})
	if err != nil {
		t.Fatal(err)
	}

	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}

	for _, key := range []string{
		"version", "id", "repository_label", "ref", "commit",
		"created_at", "refreshed_at", "path",
	} {
		if _, ok := fields[key]; !ok {
			t.Errorf("missing key %q in %s", key, data)
		}
	}
	if len(fields) != 8 {
		t.Errorf("unexpected extra keys in %s", data)
	}
}

func TestReadEntry(t *testing.T) {
	cases := []struct {
		name    string
		content string
		wantErr string // empty means success
	}{
		{"valid", entryJSON(t, func(*Entry) {}), ""},
		{"branch ref", entryJSON(t, func(e *Entry) { e.Ref = "refs/heads/main" }), ""},
		{"tag ref", entryJSON(t, func(e *Entry) { e.Ref = "refs/tags/v1.0.0" }), ""},
		{"malformed json", "{", "decode metadata"},
		{"unsupported version", entryJSON(t, func(e *Entry) { e.Version = 2 }), "unsupported or inconsistent"},
		{"zero version", entryJSON(t, func(e *Entry) { e.Version = 0 }), "unsupported or inconsistent"},
		{"id does not match filename", entryJSON(t, func(e *Entry) { e.ID = otherID }), "unsupported or inconsistent"},
		{"bare branch name", entryJSON(t, func(e *Entry) { e.Ref = "main" }), "invalid ref"},
		{"remote-tracking ref", entryJSON(t, func(e *Entry) { e.Ref = "refs/remotes/origin/main" }), "invalid ref"},
		{"empty ref", entryJSON(t, func(e *Entry) { e.Ref = "" }), "invalid ref"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newMetadataService(t)
			writeRawMetadata(t, s, testID, tc.content)

			got, err := s.readEntry(testID)
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tc.wantErr == "" && got.ID != testID:
				t.Fatalf("wrong entry: %+v", got)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
			}
		})
	}
}

func TestReadEntryFileProblems(t *testing.T) {
	t.Run("missing file keeps os.ErrNotExist", func(t *testing.T) {
		s := newMetadataService(t)

		_, err := s.readEntry(testID)
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("err = %v, want it to wrap os.ErrNotExist (recordPrepared relies on this)", err)
		}
	})

	t.Run("invalid id", func(t *testing.T) {
		s := newMetadataService(t)

		_, err := s.readEntry("short")
		if err == nil || !strings.Contains(err.Error(), "invalid workspace ID") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("directory instead of file", func(t *testing.T) {
		s := newMetadataService(t)
		if err := os.MkdirAll(s.metadataPath(testID), 0o700); err != nil {
			t.Fatal(err)
		}

		_, err := s.readEntry(testID)
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("symlink is not followed", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks need privileges on windows")
		}

		s := newMetadataService(t)

		target := filepath.Join(t.TempDir(), "real.json")
		if err := os.WriteFile(target, []byte(entryJSON(t, func(*Entry) {})), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(s.root, ".metadata"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, s.metadataPath(testID)); err != nil {
			t.Fatal(err)
		}

		_, err := s.readEntry(testID)
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestWriteEntry(t *testing.T) {
	t.Run("round trip", func(t *testing.T) {
		s := newMetadataService(t)
		want := validEntry(testID)

		if err := s.writeEntry(want); err != nil {
			t.Fatal(err)
		}

		got, err := s.readEntry(testID)
		if err != nil {
			t.Fatal(err)
		}
		if !sameEntry(got, want) {
			t.Errorf("got %+v, want %+v", got, want)
		}
	})

	t.Run("overwrites an existing entry", func(t *testing.T) {
		s := newMetadataService(t)

		first := validEntry(testID)
		if err := s.writeEntry(first); err != nil {
			t.Fatal(err)
		}

		second := first
		second.Commit = "def456"
		if err := s.writeEntry(second); err != nil {
			t.Fatal(err)
		}

		got, err := s.readEntry(testID)
		if err != nil || got.Commit != "def456" {
			t.Fatalf("commit=%q err=%v", got.Commit, err)
		}
	})

	t.Run("rejects an invalid id", func(t *testing.T) {
		s := newMetadataService(t)

		entry := validEntry("not-an-id")
		if err := s.writeEntry(entry); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("file format and leftovers", func(t *testing.T) {
		s := newMetadataService(t)
		if err := s.writeEntry(validEntry(testID)); err != nil {
			t.Fatal(err)
		}

		raw, err := os.ReadFile(s.metadataPath(testID))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(string(raw), "}\n") || !strings.Contains(string(raw), "\n  \"id\"") {
			t.Errorf("expected indented JSON with a trailing newline:\n%s", raw)
		}

		files, err := os.ReadDir(filepath.Join(s.root, ".metadata"))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if strings.HasPrefix(f.Name(), ".entry-") {
				t.Errorf("leftover temp file %q", f.Name())
			}
		}
	})

	t.Run("directory permissions", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("unix permissions")
		}

		s := newMetadataService(t)
		if err := s.writeEntry(validEntry(testID)); err != nil {
			t.Fatal(err)
		}

		info, err := os.Stat(filepath.Join(s.root, ".metadata"))
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o700 {
			t.Errorf("perm = %o, want 700", perm)
		}
	})
}

func TestRecordPrepared(t *testing.T) {
	t.Run("creates a new entry", func(t *testing.T) {
		s := newMetadataService(t)
		before := time.Now().UTC().Add(-time.Second)

		if err := s.recordPrepared(testID, "https://github.com/acme/widgets", "HEAD", "abc123\n"); err != nil {
			t.Fatal(err)
		}

		got, err := s.readEntry(testID)
		if err != nil {
			t.Fatal(err)
		}

		if got.Version != metadataVersion || got.ID != testID {
			t.Errorf("identity wrong: %+v", got)
		}
		if got.Commit != "abc123" {
			t.Errorf("commit = %q, want trimmed", got.Commit)
		}
		if got.RepositoryLabel != "github.com/acme/widgets" || got.Ref != "HEAD" {
			t.Errorf("label/ref wrong: %+v", got)
		}
		if got.CreatedAt.Before(before) || got.RefreshedAt.Before(got.CreatedAt) {
			t.Errorf("timestamps wrong: created=%v refreshed=%v", got.CreatedAt, got.RefreshedAt)
		}
	})

	t.Run("keeps created_at when updating", func(t *testing.T) {
		s := newMetadataService(t)
		original := validEntry(testID)
		if err := s.writeEntry(original); err != nil {
			t.Fatal(err)
		}

		if err := s.recordPrepared(testID, "git@github.com:acme/gadgets.git", "refs/heads/dev", "def456"); err != nil {
			t.Fatal(err)
		}

		got, err := s.readEntry(testID)
		if err != nil {
			t.Fatal(err)
		}
		if !got.CreatedAt.Equal(original.CreatedAt) {
			t.Errorf("created_at changed: %v -> %v", original.CreatedAt, got.CreatedAt)
		}
		if got.Commit != "def456" || got.Ref != "refs/heads/dev" || got.RepositoryLabel != "github.com/acme/gadgets.git" {
			t.Errorf("update not applied: %+v", got)
		}
		if !got.RefreshedAt.After(original.RefreshedAt) {
			t.Errorf("refreshed_at was not advanced: %v", got.RefreshedAt)
		}
	})

	t.Run("never stores credentials", func(t *testing.T) {
		s := newMetadataService(t)

		if err := s.recordPrepared(testID, "https://user:s3cret@github.com/acme/widgets?token=s3cret#frag", "HEAD", "abc"); err != nil {
			t.Fatal(err)
		}

		raw, err := os.ReadFile(s.metadataPath(testID))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "s3cret") {
			t.Errorf("credential leaked into metadata:\n%s", raw)
		}
	})

	t.Run("corrupt existing metadata is an error, not overwritten", func(t *testing.T) {
		s := newMetadataService(t)
		writeRawMetadata(t, s, testID, "{corrupt")

		if err := s.recordPrepared(testID, "https://github.com/a/b", "HEAD", "abc"); err == nil {
			t.Fatal("expected an error")
		}

		raw, err := os.ReadFile(s.metadataPath(testID))
		if err != nil || string(raw) != "{corrupt" {
			t.Errorf("corrupt file was modified: %q err=%v", raw, err)
		}
	})
}

func TestRepositoryLabel(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   string
	}{
		{"https", "https://github.com/acme/widgets", "github.com/acme/widgets"},
		{"https with .git", "https://github.com/acme/widgets.git", "github.com/acme/widgets.git"},
		{"userinfo removed", "https://user:pw@github.com/acme/widgets", "github.com/acme/widgets"},
		{"query and fragment removed", "https://github.com/acme/widgets?token=abc#frag", "github.com/acme/widgets"},
		{"host only", "https://example.com", "example.com"},
		{"escaped path kept escaped", "https://example.com/a%20b", "example.com/a%20b"},
		{"ssh url", "ssh://git@host.example/team/repo", "host.example/team/repo"},
		{"scp style", "git@github.com:acme/widgets.git", "github.com/acme/widgets.git"},
		{"scp style without user", "github.com:acme/widgets", "github.com/acme/widgets"},
		{"scp query removed", "git@host:team/repo?x=1", "host/team/repo"},
		{"file url is generic", "file:///tmp/repo", "repository"},
		{"local path is generic", "/home/me/repo", "repository"},
		{"empty is generic", "", "repository"},
		{"control characters removed", "git@host:team/re\tpo.git", "host/team/repo.git"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := repositoryLabel(tc.source); got != tc.want {
				t.Errorf("repositoryLabel(%q) = %q, want %q", tc.source, got, tc.want)
			}
		})
	}
}
