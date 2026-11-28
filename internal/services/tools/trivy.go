package tools

import (
	"fmt"
	"strings"
)

func Trivy(version string) Spec {
	return Spec{
		Name:        "trivy",
		Owner:       "aquasecurity",
		Repo:        "trivy",
		Version:     version,
		AssetName:   trivyAssetName,
		VersionArgs: []string{"--version"},
		BlockedVersions: map[string]string{
			"v0.69.4": "malicious release published in the March 2026 supply-chain compromise",
		},
	}
}

func trivyAssetName(version, goos, goarch string) (string, error) {
	platform := map[string]string{
		"linux/amd64":   "Linux-64bit",
		"linux/arm64":   "Linux-ARM64",
		"linux/arm":     "Linux-ARM",
		"linux/386":     "Linux-32bit",
		"darwin/amd64":  "macOS-64bit",
		"darwin/arm64":  "macOS-ARM64",
		"windows/amd64": "windows-64bit",
	}[goos+"/"+goarch]

	if platform == "" {
		return "", fmt.Errorf("no trivy release asset known for %s/%s", goos, goarch)
	}

	extension := ".tar.gz"
	if goos == "windows" {
		extension = ".zip"
	}

	return fmt.Sprintf(
		"trivy_%s_%s%s", strings.TrimPrefix(version, "v"), platform, extension,
	), nil
}
