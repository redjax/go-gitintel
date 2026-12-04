package tools

import (
	"fmt"
	"strings"
)

// Grant is anchore/grant, a license scanner.
func Grant(version string) Spec {
	return Spec{
		Name:        "grant",
		Owner:       "anchore",
		Repo:        "grant",
		Version:     version,
		VersionArgs: []string{"version"},
		AssetName: func(version, goos, goarch string) (string, error) {
			switch goos {
			case "linux", "darwin", "windows":
			default:
				return "", fmt.Errorf("grant has no release for %s/%s", goos, goarch)
			}

			switch goarch {
			case "amd64", "arm64":
			default:
				return "", fmt.Errorf("grant has no release for %s/%s", goos, goarch)
			}

			// Windows archives are assumed to be zips; verify against a
			// release's asset list.
			extension := "tar.gz"
			if goos == "windows" {
				extension = "zip"
			}

			return fmt.Sprintf(
				"grant_%s_%s_%s.%s",
				strings.TrimPrefix(version, "v"), goos, goarch, extension,
			), nil
		},
	}
}
