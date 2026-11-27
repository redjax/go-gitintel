package runs

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const SchemaVersion = 1

const (
	StatusSuccess    = "success"
	StatusFindings   = "findings"
	StatusError      = "error"
	StatusNoPackages = "no_packages"
)

type Manifest struct {
	SchemaVersion int       `json:"schema_version"`
	ID            string    `json:"id"`
	Tool          string    `json:"tool"`
	ToolVersion   string    `json:"tool_version,omitempty"`
	ToolPath      string    `json:"tool_path,omitempty"`
	Mode          string    `json:"mode"` // tree or history
	Format        string    `json:"format,omitempty"`
	Repository    string    `json:"repository"`
	Ref           string    `json:"ref,omitempty"`
	Commit        string    `json:"commit,omitempty"`
	HistoryCount  int       `json:"history_commits,omitempty"` // git rev-list --count HEAD
	Workspace     string    `json:"workspace,omitempty"`
	Report        string    `json:"report,omitempty"`
	Status        string    `json:"status"`
	Error         string    `json:"error,omitempty"`
	StartedAt     time.Time `json:"started_at"`
	DurationMS    int64     `json:"duration_ms"`
}

var (
	credentials = regexp.MustCompile(`(://)[^/@\s]+@`)
	validID     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
)

func scrub(value string) string {
	return credentials.ReplaceAllString(value, "${1}***@")
}

type Recorder struct {
	dir string
}

func New(dir string) *Recorder {
	return &Recorder{dir: dir}
}

// Write assigns an ID and saves the manifest atomically. It returns the ID.
func (r *Recorder) Write(manifest Manifest) (string, error) {
	suffix := make([]byte, 3)
	if _, err := rand.Read(suffix); err != nil {
		return "", fmt.Errorf("generate run id: %w", err)
	}

	manifest.SchemaVersion = SchemaVersion
	manifest.ID = fmt.Sprintf(
		"%s-%s-%s",
		manifest.StartedAt.UTC().Format("20060102T150405Z"),
		manifest.Tool,
		hex.EncodeToString(suffix),
	)
	manifest.Repository = scrub(manifest.Repository)
	manifest.Error = scrub(manifest.Error)

	if !validID.MatchString(manifest.ID) {
		return "", fmt.Errorf("invalid run id %q", manifest.ID)
	}

	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		return "", fmt.Errorf("create runs directory: %w", err)
	}

	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode run manifest: %w", err)
	}
	data = append(data, '\n')

	temp, err := os.CreateTemp(r.dir, ".manifest-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create run manifest: %w", err)
	}
	tempName := temp.Name()

	_, writeErr := temp.Write(data)
	closeErr := temp.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		_ = os.Remove(tempName)
		return "", fmt.Errorf("write run manifest: %w", err)
	}

	final := filepath.Join(r.dir, manifest.ID+".json")
	if err := os.Rename(tempName, final); err != nil {
		_ = os.Remove(tempName)
		return "", fmt.Errorf("save run manifest: %w", err)
	}

	return manifest.ID, nil
}

func (r *Recorder) Get(id string) (Manifest, error) {
	if !validID.MatchString(id) {
		return Manifest{}, fmt.Errorf("invalid run id %q", id)
	}

	data, err := os.ReadFile(filepath.Join(r.dir, id+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return Manifest{}, fmt.Errorf("run %q not found", id)
	}
	if err != nil {
		return Manifest{}, fmt.Errorf("read run %q: %w", id, err)
	}

	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return Manifest{}, fmt.Errorf("parse run %q: %w", id, err)
	}

	return manifest, nil
}

// List returns manifests newest first. A limit of zero or less means no limit.
// Unreadable files are skipped.
func (r *Recorder) List(limit int) ([]Manifest, error) {
	entries, err := os.ReadDir(r.dir)
	if errors.Is(err, os.ErrNotExist) {
		return []Manifest{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read runs directory: %w", err)
	}

	manifests := []Manifest{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}

		manifest, err := r.Get(strings.TrimSuffix(name, ".json"))
		if err != nil {
			continue
		}
		manifests = append(manifests, manifest)
	}

	sort.Slice(manifests, func(a, b int) bool {
		return manifests[a].StartedAt.After(manifests[b].StartedAt)
	})

	if limit > 0 && len(manifests) > limit {
		manifests = manifests[:limit]
	}

	return manifests, nil
}
