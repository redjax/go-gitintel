package tools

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
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/gofrs/flock"
)

// The limits are variables so tests can lower them.
var (
	maxDownloadBytes int64 = 200 << 20
	maxBinaryBytes   int64 = 500 << 20
	maxAPIBytes      int64 = 10 << 20
)

const githubAPI = "https://api.github.com"

var safeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
var versionTag = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)

// Spec describes a tool published as GitHub release assets.
type Spec struct {
	Name        string // Also the executable name, without extension.
	Owner       string
	Repo        string
	Version     string // Release tag, such as v4.1.0.
	AssetName   func(version, goos, goarch string) (string, error)
	VersionArgs []string // Arguments that make the tool print its version.

	// RawBinary is true when the release asset is the executable itself
	// rather than an archive containing it.
	RawBinary bool

	// BlockedVersions maps release tags that must never be installed or run
	// to the reason, such as a compromised release.
	BlockedVersions map[string]string
}

type Installer struct {
	root    string
	client  *http.Client
	apiBase string
}

type release struct {
	Assets []releaseAsset `json:"assets"`
}

type releaseAsset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

func NewInstaller(root string) (*Installer, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("tools directory must not be empty")
	}

	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve tools directory: %w", err)
	}

	return &Installer{
		root:    absolute,
		client:  &http.Client{Timeout: 10 * time.Minute},
		apiBase: githubAPI,
	}, nil
}

func executableName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func (i *Installer) binaryPath(spec Spec) string {
	return filepath.Join(
		i.root, spec.Name, spec.Version, executableName(spec.Name),
	)
}

func validateSpec(spec Spec) error {
	if !safeName.MatchString(spec.Name) ||
		!safeName.MatchString(spec.Owner) ||
		!safeName.MatchString(spec.Repo) ||
		spec.AssetName == nil {
		return errors.New("invalid tool specification")
	}

	if err := ValidateVersion(spec.Version); err != nil {
		return err
	}

	if reason, blocked := spec.BlockedVersions[spec.Version]; blocked {
		return fmt.Errorf("%s %s is blocked: %s", spec.Name, spec.Version, reason)
	}

	return nil
}

// ValidateVersion reports whether version is a release tag the tool manager
// can install, list, update, and remove: exactly vMAJOR.MINOR.PATCH.
func ValidateVersion(version string) error {
	if !versionTag.MatchString(version) {
		return fmt.Errorf("version must look like v1.2.3 (got %q)", version)
	}
	return nil
}

// Installed reports whether the pinned version is already installed.
func (i *Installer) Installed(spec Spec) (string, bool, error) {
	if err := validateSpec(spec); err != nil {
		return "", false, err
	}

	binary := i.binaryPath(spec)

	info, err := os.Lstat(binary)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "", false, nil
	case err != nil:
		return "", false, fmt.Errorf("inspect installed %s: %w", spec.Name, err)
	case !info.Mode().IsRegular():
		return "", false, fmt.Errorf("installed %s is not a regular file", spec.Name)
	}

	return binary, true, nil
}

// Ensure returns the installed executable, installing it first if needed.
func (i *Installer) Ensure(ctx context.Context, spec Spec) (_ string, err error) {
	if binary, ok, err := i.Installed(spec); err != nil || ok {
		return binary, err
	}

	lockDir := filepath.Join(i.root, ".locks")
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		return "", fmt.Errorf("create tools lock directory: %w", err)
	}

	lock := flock.New(
		filepath.Join(lockDir, spec.Name+"-"+spec.Version+".lock"),
	)

	locked, err := lock.TryLockContext(ctx, 250*time.Millisecond)
	if err != nil {
		return "", fmt.Errorf("lock %s installation: %w", spec.Name, err)
	}
	if !locked {
		return "", fmt.Errorf("could not lock %s installation", spec.Name)
	}

	defer func() {
		if unlockErr := lock.Unlock(); unlockErr != nil {
			err = errors.Join(err, fmt.Errorf("unlock installation: %w", unlockErr))
		}
	}()

	// Another process may have finished while we waited for the lock.
	if binary, ok, err := i.Installed(spec); err != nil || ok {
		return binary, err
	}

	return i.install(ctx, spec)
}

// LatestVersion returns the tag of the newest published, non-prerelease release.
func (i *Installer) LatestVersion(ctx context.Context, spec Spec) (string, error) {
	if !safeName.MatchString(spec.Owner) || !safeName.MatchString(spec.Repo) {
		return "", errors.New("invalid tool specification")
	}

	endpoint := fmt.Sprintf(
		"%s/repos/%s/%s/releases/latest",
		i.apiBase,
		url.PathEscape(spec.Owner),
		url.PathEscape(spec.Repo),
	)

	var latest struct {
		TagName string `json:"tag_name"`
	}
	if err := i.getJSON(ctx, endpoint, &latest); err != nil {
		return "", fmt.Errorf("fetch latest release: %w", err)
	}

	if !versionTag.MatchString(latest.TagName) {
		return "", fmt.Errorf(
			"latest release tag %q is not a vMAJOR.MINOR.PATCH version",
			latest.TagName,
		)
	}

	return latest.TagName, nil
}

// NewestInstalled finds the highest managed version without using the network.
func (i *Installer) NewestInstalled(spec Spec) (string, string, bool, error) {
	versions, err := i.InstalledVersions(spec)
	if err != nil || len(versions) == 0 {
		return "", "", false, err
	}

	spec.Version = versions[len(versions)-1]
	return spec.Version, i.binaryPath(spec), true, nil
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
	// Inputs are already validated by versionTag.
	_, _ = fmt.Sscanf(version, "v%d.%d.%d", &parts[0], &parts[1], &parts[2])
	return parts
}

func (i *Installer) install(ctx context.Context, spec Spec) (_ string, err error) {
	assetName, err := spec.AssetName(spec.Version, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return "", err
	}

	slog.Info("installing tool", "tool", spec.Name, "version", spec.Version)

	rel, err := i.fetchRelease(ctx, spec)
	if err != nil {
		return "", err
	}

	var asset *releaseAsset
	available := make([]string, 0, len(rel.Assets))
	for n := range rel.Assets {
		available = append(available, rel.Assets[n].Name)
		if rel.Assets[n].Name == assetName {
			asset = &rel.Assets[n]
		}
	}
	if asset == nil {
		return "", fmt.Errorf(
			"release %s has no asset %q; available assets: %v",
			spec.Version, assetName, available,
		)
	}

	wantSHA, ok := strings.CutPrefix(asset.Digest, "sha256:")
	if !ok || wantSHA == "" {
		return "", fmt.Errorf(
			"asset %s has no published sha256 digest; refusing to install an unverified download",
			asset.Name,
		)
	}

	if err := os.MkdirAll(i.root, 0o700); err != nil {
		return "", fmt.Errorf("create tools directory: %w", err)
	}

	staging, err := os.MkdirTemp(i.root, ".install-")
	if err != nil {
		return "", fmt.Errorf("create staging directory: %w", err)
	}
	defer func() {
		if removeErr := os.RemoveAll(staging); removeErr != nil {
			err = errors.Join(err, fmt.Errorf("remove staging directory: %w", removeErr))
		}
	}()

	archive := filepath.Join(staging, "download")
	if err := i.download(ctx, *asset, archive, wantSHA); err != nil {
		return "", err
	}

	extracted := filepath.Join(staging, executableName(spec.Name))
	if spec.RawBinary {
		if err := promoteRaw(archive, extracted); err != nil {
			return "", err
		}
	} else if err := extract(archive, asset.Name, executableName(spec.Name), extracted); err != nil {
		return "", err
	}

	final := i.binaryPath(spec)
	if err := os.MkdirAll(filepath.Dir(final), 0o700); err != nil {
		return "", fmt.Errorf("create install directory: %w", err)
	}
	if err := os.Rename(extracted, final); err != nil {
		return "", fmt.Errorf("publish installed %s: %w", spec.Name, err)
	}

	slog.Info("installed tool", "tool", spec.Name, "version", spec.Version, "path", final)

	return final, nil
}

func (i *Installer) fetchRelease(ctx context.Context, spec Spec) (release, error) {
	endpoint := fmt.Sprintf(
		"%s/repos/%s/%s/releases/tags/%s",
		i.apiBase,
		url.PathEscape(spec.Owner),
		url.PathEscape(spec.Repo),
		url.PathEscape(spec.Version),
	)

	var rel release
	if err := i.getJSON(ctx, endpoint, &rel); err != nil {
		return release{}, fmt.Errorf("fetch release metadata: %w", err)
	}

	return rel, nil
}

func (i *Installer) download(
	ctx context.Context,
	asset releaseAsset,
	destination string,
	wantSHA string,
) error {
	parsed, err := url.Parse(asset.URL)
	if err != nil || parsed.Scheme != "https" {
		return errors.New("release asset URL must use https")
	}
	if asset.Size > maxDownloadBytes {
		return fmt.Errorf("release asset %s is larger than the allowed limit", asset.Name)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "gitintel")

	resp, err := i.client.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", asset.Name, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: unexpected HTTP status %d", asset.Name, resp.StatusCode)
	}

	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create download file: %w", err)
	}

	hash := sha256.New()
	written, copyErr := io.Copy(
		io.MultiWriter(file, hash),
		io.LimitReader(resp.Body, maxDownloadBytes+1),
	)
	closeErr := file.Close()

	if copyErr != nil {
		return fmt.Errorf("download %s: %w", asset.Name, copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("write download: %w", closeErr)
	}
	if written > maxDownloadBytes {
		return fmt.Errorf("download %s exceeded the allowed size", asset.Name)
	}

	if got := hex.EncodeToString(hash.Sum(nil)); !strings.EqualFold(got, wantSHA) {
		return fmt.Errorf("checksum mismatch for %s", asset.Name)
	}

	return nil
}

// extract copies only the named executable from the archive, ignoring
// every other entry, so archive paths are never used on disk.
func extract(archivePath, assetName, executable, destination string) error {
	switch {
	case strings.HasSuffix(assetName, ".tar.gz"):
		return extractTarGz(archivePath, executable, destination)
	case strings.HasSuffix(assetName, ".zip"):
		return extractZip(archivePath, executable, destination)
	default:
		return fmt.Errorf("unsupported archive type for %s", assetName)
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

// promoteRaw turns a verified download that is itself the executable into
// the staged binary. The SHA-256 check in download() has already passed.
func promoteRaw(downloaded, destination string) error {
	if err := os.Chmod(downloaded, 0o700); err != nil {
		return fmt.Errorf("make download executable: %w", err)
	}

	if err := os.Rename(downloaded, destination); err != nil {
		return fmt.Errorf("stage executable: %w", err)
	}

	return nil
}

func (i *Installer) getJSON(ctx context.Context, endpoint string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "gitintel")

	resp, err := i.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}

	return json.NewDecoder(io.LimitReader(resp.Body, maxAPIBytes)).Decode(out)
}

// InstalledVersions lists managed versions, oldest first.
func (i *Installer) InstalledVersions(spec Spec) ([]string, error) {
	if !safeName.MatchString(spec.Name) {
		return nil, errors.New("invalid tool specification")
	}

	entries, err := os.ReadDir(filepath.Join(i.root, spec.Name))
	if errors.Is(err, os.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list installed %s versions: %w", spec.Name, err)
	}

	versions := []string{}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || !versionTag.MatchString(name) {
			continue
		}

		candidate := spec
		candidate.Version = name

		if _, ok, err := i.Installed(candidate); err != nil || !ok {
			continue
		}
		versions = append(versions, name)
	}

	sort.Slice(versions, func(a, b int) bool {
		return compareVersions(versions[a], versions[b]) < 0
	})

	return versions, nil
}

// Uninstall removes one managed version.
func (i *Installer) Uninstall(ctx context.Context, spec Spec) (err error) {
	if err := validateSpec(spec); err != nil {
		return err
	}

	lockDir := filepath.Join(i.root, ".locks")
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		return fmt.Errorf("create tools lock directory: %w", err)
	}

	lock := flock.New(
		filepath.Join(lockDir, spec.Name+"-"+spec.Version+".lock"),
	)

	locked, err := lock.TryLockContext(ctx, 250*time.Millisecond)
	if err != nil {
		return fmt.Errorf("lock %s: %w", spec.Name, err)
	}
	if !locked {
		return fmt.Errorf("could not lock %s %s", spec.Name, spec.Version)
	}

	defer func() {
		if unlockErr := lock.Unlock(); unlockErr != nil {
			err = errors.Join(err, fmt.Errorf("unlock %s: %w", spec.Name, unlockErr))
		}
	}()

	dir := filepath.Join(i.root, spec.Name, spec.Version)

	info, err := os.Lstat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("inspect %s: %w", dir, err)
	case !info.IsDir():
		return fmt.Errorf("%s is not a directory", dir)
	}

	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove %s %s: %w", spec.Name, spec.Version, err)
	}

	// Remove the tool directory if it is now empty. A failure here is harmless.
	_ = os.Remove(filepath.Join(i.root, spec.Name))

	return nil
}
