package tools

import (
	"fmt"
	"strings"
)

func GitSizer(version string) Spec {
	return Spec{
		Name:        "git-sizer",
		Owner:       "github",
		Repo:        "git-sizer",
		Version:     version,
		AssetName:   gitSizerAssetName,
		VersionArgs: []string{"--version"},
	}
}

// Assets look like git-sizer-1.5.0-darwin-amd64.zip.
func gitSizerAssetName(version, goos, goarch string) (string, error) {
	switch goos {
	case "linux", "darwin", "windows":
	default:
		return "", fmt.Errorf("no git-sizer release asset known for %s/%s", goos, goarch)
	}

	switch goarch {
	case "amd64", "arm64", "386":
	default:
		return "", fmt.Errorf("no git-sizer release asset known for %s/%s", goos, goarch)
	}

	return fmt.Sprintf(
		"git-sizer-%s-%s-%s.zip",
		strings.TrimPrefix(version, "v"), goos, goarch,
	), nil
}
