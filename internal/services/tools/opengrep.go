package tools

import (
	"fmt"
	"strconv"
	"strings"
)

func Opengrep(version string) Spec {
	return Spec{
		Name:        "opengrep",
		Owner:       "opengrep",
		Repo:        "opengrep",
		Version:     version,
		AssetName:   opengrepAssetName,
		VersionArgs: []string{"--version"},
		RawBinary:   true,
	}
}

// Assets are bare executables named by platform, next to .sig and .cert files:
//
//	v2 and later: opengrep_linux_x86, opengrep_osx_arm64
//	v1:           opengrep_manylinux_x86
//
// Windows releases are a .zip archive, which a raw-binary spec cannot install,
// so Windows is not supported yet.
func opengrepAssetName(version, goos, goarch string) (string, error) {
	var osName, arch string

	switch goos {
	case "linux":
		osName = "linux"
		if opengrepMajor(version) < 2 {
			osName = "manylinux"
		}
		arch = map[string]string{"amd64": "x86", "arm64": "aarch64"}[goarch]
	case "darwin":
		osName = "osx"
		arch = map[string]string{"amd64": "x86", "arm64": "arm64"}[goarch]
	case "windows":
		return "", fmt.Errorf(
			"opengrep for %s/%s is not supported yet: its release is a zip archive; set tools.opengrep.path to an existing copy",
			goos, goarch,
		)
	}

	if osName == "" || arch == "" {
		return "", fmt.Errorf("no opengrep release asset known for %s/%s", goos, goarch)
	}

	return fmt.Sprintf("opengrep_%s_%s", osName, arch), nil
}

// opengrepMajor returns the major version, treating anything unreadable, such
// as an empty version, as the current layout.
func opengrepMajor(version string) int {
	major, _, _ := strings.Cut(strings.TrimPrefix(version, "v"), ".")

	n, err := strconv.Atoi(major)
	if err != nil {
		return 2
	}

	return n
}
