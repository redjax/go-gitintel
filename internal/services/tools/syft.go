package tools

import (
	"fmt"
	"strings"
)

func Syft(version string) Spec {
	return Spec{
		Name:        "syft",
		Owner:       "anchore",
		Repo:        "syft",
		Version:     version,
		AssetName:   syftAssetName,
		VersionArgs: []string{"version"},
	}
}

// Assets look like syft_1.57.2_linux_amd64.tar.gz. The tag has a "v"
// prefix, but the file name does not.
func syftAssetName(version, goos, goarch string) (string, error) {
	osName := map[string]string{
		"linux": "linux", "darwin": "darwin", "windows": "windows",
	}[goos]
	arch := map[string]string{
		"amd64": "amd64", "arm64": "arm64",
	}[goarch]

	if osName == "" || arch == "" {
		return "", fmt.Errorf("no syft release asset known for %s/%s", goos, goarch)
	}

	extension := ".tar.gz"
	if goos == "windows" {
		extension = ".zip"
	}

	return fmt.Sprintf(
		"syft_%s_%s_%s%s",
		strings.TrimPrefix(version, "v"), osName, arch, extension,
	), nil
}
