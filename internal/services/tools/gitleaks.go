package tools

import (
	"fmt"
	"strings"
)

func Gitleaks(version string) Spec {
	return Spec{
		Name:        "gitleaks",
		Owner:       "gitleaks",
		Repo:        "gitleaks",
		Version:     version,
		AssetName:   gitleaksAssetName,
		VersionArgs: []string{"version"},
	}
}

// Assets look like gitleaks_8.30.1_linux_x64.tar.gz. The tag has a "v"
// prefix, but the file name does not.
func gitleaksAssetName(version, goos, goarch string) (string, error) {
	osName := map[string]string{
		"linux": "linux", "darwin": "darwin", "windows": "windows",
	}[goos]
	arch := map[string]string{
		"amd64": "x64", "arm64": "arm64", "386": "x32",
	}[goarch]

	if osName == "" || arch == "" {
		return "", fmt.Errorf("no gitleaks release asset known for %s/%s", goos, goarch)
	}

	extension := ".tar.gz"
	if goos == "windows" {
		extension = ".zip"
	}

	return fmt.Sprintf(
		"gitleaks_%s_%s_%s%s",
		strings.TrimPrefix(version, "v"), osName, arch, extension,
	), nil
}
