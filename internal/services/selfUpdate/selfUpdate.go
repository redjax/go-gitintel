// Package selfupdate replaces the running gitintel executable with a
// published release.
package selfupdate

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	minio "github.com/minio/selfupdate"
)

const (
	DefaultAPIBase = "https://ingit.dev/api/v1"
	DefaultOwner   = "redjax"
	DefaultRepo    = "go-gitintel"
	DefaultProject = "gitintel"

	checksumsName = "checksums.txt"
)

// The limits are variables so tests can lower them.
var (
	maxArchiveBytes  int64 = 200 << 20
	maxBinaryBytes   int64 = 500 << 20
	maxAPIBytes      int64 = 10 << 20
	maxChecksumBytes int64 = 1 << 20
)

var (
	versionTag = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)
	safeName   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
)

// ErrDevBuild is returned when the running binary has no release version.
var ErrDevBuild = errors.New(
	"this is a development build and cannot be compared with releases; " +
		"install a release build, or use --force to replace it anyway",
)

type Config struct {
	APIBase string // For example https://ingit.dev/api/v1
	Owner   string
	Repo    string
	Project string // Asset prefix and executable name, such as gitintel.
}

func DefaultConfig() Config {
	return Config{
		APIBase: DefaultAPIBase,
		Owner:   DefaultOwner,
		Repo:    DefaultRepo,
		Project: DefaultProject,
	}
}

type Request struct {
	Current   string // Running version, with or without a leading v.
	Target    string // Empty means the latest release.
	CheckOnly bool
	Force     bool
}

type Status string

const (
	StatusUpToDate  Status = "up-to-date"
	StatusAvailable Status = "available"
	StatusUpdated   Status = "updated"
)

type Result struct {
	Status  Status
	Current string // Empty when the running version is unknown (--force).
	Target  string
	Path    string // The replaced executable, when Status is StatusUpdated.
}

type Updater struct {
	cfg    Config
	client *http.Client

	goos, goarch string
	targetPath   string // Tests only; empty means the running executable.
	allowHTTP    bool   // Tests only.
}

func New(cfg Config) *Updater {
	return &Updater{
		cfg:    cfg,
		client: &http.Client{Timeout: 10 * time.Minute},
		goos:   runtime.GOOS,
		goarch: runtime.GOARCH,
	}
}

type asset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
	Size int64  `json:"size"`
}

type release struct {
	TagName string  `json:"tag_name"`
	Draft   bool    `json:"draft"`
	Assets  []asset `json:"assets"`
}

func (r release) find(name string) (asset, bool) {
	for _, a := range r.Assets {
		if a.Name == name {
			return a, true
		}
	}
	return asset{}, false
}

func (r release) names() []string {
	names := make([]string, 0, len(r.Assets))
	for _, a := range r.Assets {
		names = append(names, a.Name)
	}
	return names
}

// Run checks for, and unless req.CheckOnly is set, installs a release.
func (u *Updater) Run(ctx context.Context, req Request) (Result, error) {
	if err := u.validate(); err != nil {
		return Result{}, err
	}

	current, err := normalizeCurrent(req.Current, req.Force)
	if err != nil {
		return Result{}, err
	}

	explicit := req.Target != ""
	target := req.Target

	if explicit {
		if !versionTag.MatchString(target) {
			return Result{}, fmt.Errorf("version must look like v1.2.3 (got %q)", target)
		}
	} else if target, err = u.latest(ctx); err != nil {
		return Result{}, err
	}

	result := Result{Current: current, Target: target}

	if current != "" && !req.Force {
		cmp := compareVersions(target, current)
		// Never downgrade unless a version was asked for by name.
		if cmp == 0 || (cmp < 0 && !explicit) {
			result.Status = StatusUpToDate
			return result, nil
		}
	}

	if req.CheckOnly {
		result.Status = StatusAvailable
		return result, nil
	}

	rel, err := u.release(ctx, target)
	if err != nil {
		return result, err
	}

	archiveName := assetName(u.cfg.Project, target, u.goos, u.goarch)

	archive, ok := rel.find(archiveName)
	if !ok {
		return result, fmt.Errorf(
			"release %s has no asset %q; available assets: %v",
			target, archiveName, rel.names(),
		)
	}

	sums, ok := rel.find(checksumsName)
	if !ok {
		return result, fmt.Errorf(
			"release %s has no %s; refusing to install an unverified download",
			target, checksumsName,
		)
	}

	targetPath, err := u.resolveTarget()
	if err != nil {
		return result, err
	}

	permissions := minio.Options{TargetPath: targetPath}
	if err := permissions.CheckPermissions(); err != nil {
		return result, fmt.Errorf(
			"cannot replace %s: %w; re-run with the needed privileges "+
				"(for example sudo) or reinstall to a directory you own",
			targetPath, err,
		)
	}

	wantSHA, err := u.expectedChecksum(ctx, sums, archiveName)
	if err != nil {
		return result, err
	}

	staging, err := os.MkdirTemp("", "gitintel-update-")
	if err != nil {
		return result, fmt.Errorf("create staging directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()

	downloaded := filepath.Join(staging, "download")
	if err := u.download(ctx, archive, downloaded, wantSHA); err != nil {
		return result, err
	}

	executable := executableName(u.cfg.Project, u.goos)
	extracted := filepath.Join(staging, executable)

	if err := extract(downloaded, archiveName, executable, extracted); err != nil {
		return result, err
	}

	if err := replace(extracted, targetPath); err != nil {
		return result, err
	}

	result.Status = StatusUpdated
	result.Path = targetPath

	return result, nil
}

func (u *Updater) validate() error {
	base, err := url.Parse(u.cfg.APIBase)
	if err != nil || base.Host == "" {
		return fmt.Errorf("invalid update API URL %q", u.cfg.APIBase)
	}
	if base.Scheme != "https" && !u.allowHTTP {
		return errors.New("update API URL must use https")
	}

	for _, value := range []string{u.cfg.Owner, u.cfg.Repo, u.cfg.Project} {
		if !safeName.MatchString(value) {
			return errors.New("invalid update configuration")
		}
	}

	return nil
}

// checkURL only allows URLs on the same host as the API.
func (u *Updater) checkURL(raw string) error {
	base, err := url.Parse(u.cfg.APIBase)
	if err != nil {
		return err
	}

	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host != base.Host {
		return fmt.Errorf("refusing URL %q: it is not on %s", raw, base.Host)
	}
	if parsed.Scheme != "https" && !u.allowHTTP {
		return errors.New("release URLs must use https")
	}

	return nil
}

func (u *Updater) repoURL(suffix string) string {
	return fmt.Sprintf(
		"%s/repos/%s/%s/%s",
		strings.TrimRight(u.cfg.APIBase, "/"),
		url.PathEscape(u.cfg.Owner),
		url.PathEscape(u.cfg.Repo),
		suffix,
	)
}

func (u *Updater) latest(ctx context.Context) (string, error) {
	var rel release
	if err := u.getJSON(ctx, u.repoURL("releases/latest"), &rel); err != nil {
		return "", fmt.Errorf("fetch latest release: %w", err)
	}

	if !versionTag.MatchString(rel.TagName) {
		return "", fmt.Errorf(
			"latest release tag %q is not a vMAJOR.MINOR.PATCH version", rel.TagName,
		)
	}

	return rel.TagName, nil
}

func (u *Updater) release(ctx context.Context, tag string) (release, error) {
	var rel release
	if err := u.getJSON(ctx, u.repoURL("releases/tags/"+url.PathEscape(tag)), &rel); err != nil {
		return release{}, fmt.Errorf("fetch release %s: %w", tag, err)
	}

	if rel.Draft {
		return release{}, fmt.Errorf("release %s is a draft", tag)
	}

	return rel, nil
}

func (u *Updater) resolveTarget() (string, error) {
	if u.targetPath != "" {
		return u.targetPath, nil
	}

	executable, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("find the running executable: %w", err)
	}

	resolved, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return "", fmt.Errorf("resolve the running executable: %w", err)
	}

	return resolved, nil
}

func (u *Updater) get(ctx context.Context, rawURL, accept string) (*http.Response, error) {
	if err := u.checkURL(rawURL); err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "gitintel-updater")

	resp, err := u.client.Do(req)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}

	return resp, nil
}

func (u *Updater) getJSON(ctx context.Context, endpoint string, out any) error {
	resp, err := u.get(ctx, endpoint, "application/json")
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	return json.NewDecoder(io.LimitReader(resp.Body, maxAPIBytes)).Decode(out)
}

// expectedChecksum reads GoReleaser's checksums.txt ("<sha256>  <file>").
func (u *Updater) expectedChecksum(ctx context.Context, sums asset, name string) (string, error) {
	resp, err := u.get(ctx, sums.URL, "text/plain")
	if err != nil {
		return "", fmt.Errorf("download %s: %w", checksumsName, err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxChecksumBytes+1))
	if err != nil {
		return "", fmt.Errorf("read %s: %w", checksumsName, err)
	}
	if int64(len(data)) > maxChecksumBytes {
		return "", fmt.Errorf("%s exceeded the allowed size", checksumsName)
	}

	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || strings.TrimPrefix(fields[1], "*") != name {
			continue
		}

		sum := strings.ToLower(fields[0])
		if raw, err := hex.DecodeString(sum); err != nil || len(raw) != sha256.Size {
			return "", fmt.Errorf("%s has an invalid checksum for %s", checksumsName, name)
		}

		return sum, nil
	}

	return "", fmt.Errorf("%s has no checksum for %s", checksumsName, name)
}

func (u *Updater) download(ctx context.Context, a asset, destination, wantSHA string) error {
	if a.Size > maxArchiveBytes {
		return fmt.Errorf("release asset %s is larger than the allowed limit", a.Name)
	}

	resp, err := u.get(ctx, a.URL, "application/octet-stream")
	if err != nil {
		return fmt.Errorf("download %s: %w", a.Name, err)
	}
	defer resp.Body.Close()

	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create download file: %w", err)
	}

	hash := sha256.New()
	written, copyErr := io.Copy(
		io.MultiWriter(file, hash),
		io.LimitReader(resp.Body, maxArchiveBytes+1),
	)
	closeErr := file.Close()

	if copyErr != nil {
		return fmt.Errorf("download %s: %w", a.Name, copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("write download: %w", closeErr)
	}
	if written > maxArchiveBytes {
		return fmt.Errorf("download %s exceeded the allowed size", a.Name)
	}

	if got := hex.EncodeToString(hash.Sum(nil)); got != wantSHA {
		return fmt.Errorf("checksum mismatch for %s", a.Name)
	}

	return nil
}

// replace swaps the verified executable in for target, keeping its mode.
func replace(newBinary, target string) error {
	mode := os.FileMode(0o755)
	if info, err := os.Stat(target); err == nil {
		mode = info.Mode().Perm()
	}

	file, err := os.Open(newBinary)
	if err != nil {
		return fmt.Errorf("open new executable: %w", err)
	}
	defer file.Close()

	if err := minio.Apply(file, minio.Options{TargetPath: target, TargetMode: mode}); err != nil {
		if rollbackErr := minio.RollbackError(err); rollbackErr != nil {
			return fmt.Errorf(
				"update failed (%w) and the previous version could not be restored (%v); "+
					"reinstall gitintel", err, rollbackErr,
			)
		}
		return fmt.Errorf("replace %s: %w", target, err)
	}

	return nil
}

func assetName(project, tag, goos, goarch string) string {
	ext := "tar.gz"
	if goos == "windows" {
		ext = "zip"
	}

	return fmt.Sprintf(
		"%s_%s_%s_%s.%s", project, strings.TrimPrefix(tag, "v"), goos, goarch, ext,
	)
}

func executableName(project, goos string) string {
	if goos == "windows" {
		return project + ".exe"
	}
	return project
}

// normalizeCurrent returns the running version as vMAJOR.MINOR.PATCH, or ""
// when it is unknown and force is set.
func normalizeCurrent(raw string, force bool) (string, error) {
	version := strings.TrimSpace(raw)

	if version == "" || version == "dev" {
		if force {
			return "", nil
		}
		return "", ErrDevBuild
	}

	if !strings.HasPrefix(version, "v") {
		version = "v" + version
	}

	if !versionTag.MatchString(version) {
		if force {
			return "", nil
		}
		return "", fmt.Errorf(
			"cannot compare the running version %q with releases; use --force to update anyway",
			raw,
		)
	}

	return version, nil
}

func compareVersions(a, b string) int {
	pa, pb := versionParts(a), versionParts(b)
	for n := range pa {
		if pa[n] != pb[n] {
			if pa[n] < pb[n] {
				return -1
			}
			return 1
		}
	}
	return 0
}

func versionParts(version string) [3]int {
	var parts [3]int
	_, _ = fmt.Sscanf(version, "v%d.%d.%d", &parts[0], &parts[1], &parts[2])
	return parts
}

// extract copies only the named executable out of the archive, so archive
// paths are never used on disk.
func extract(archivePath, archiveName, executable, destination string) error {
	switch {
	case strings.HasSuffix(archiveName, ".tar.gz"):
		return extractTarGz(archivePath, executable, destination)
	case strings.HasSuffix(archiveName, ".zip"):
		return extractZip(archivePath, executable, destination)
	default:
		return fmt.Errorf("unsupported archive type for %s", archiveName)
	}
}

func extractTarGz(archivePath, executable, destination string) error {
	file, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open archive: %w", err)
	}
	defer file.Close()

	gz, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("read gzip archive: %w", err)
	}
	defer gz.Close()

	reader := tar.NewReader(gz)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read tar archive: %w", err)
		}

		if header.Typeflag == tar.TypeReg && path.Base(header.Name) == executable {
			return writeExecutable(reader, destination)
		}
	}

	return fmt.Errorf("%s was not found in the archive", executable)
}

func extractZip(archivePath, executable, destination string) error {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("open zip archive: %w", err)
	}
	defer reader.Close()

	for _, entry := range reader.File {
		if !entry.FileInfo().Mode().IsRegular() || path.Base(entry.Name) != executable {
			continue
		}

		rc, err := entry.Open()
		if err != nil {
			return fmt.Errorf("open archive entry: %w", err)
		}
		defer rc.Close()

		return writeExecutable(rc, destination)
	}

	return fmt.Errorf("%s was not found in the archive", executable)
}

func writeExecutable(source io.Reader, destination string) error {
	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return fmt.Errorf("create executable: %w", err)
	}

	written, copyErr := io.Copy(file, io.LimitReader(source, maxBinaryBytes+1))
	closeErr := file.Close()

	if copyErr != nil {
		return fmt.Errorf("extract executable: %w", copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("write executable: %w", closeErr)
	}
	if written > maxBinaryBytes {
		return errors.New("extracted executable exceeded the allowed size")
	}

	return nil
}
