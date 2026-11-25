package tools

import "fmt"

func SCC(version string) Spec {
	return Spec{
		Name:        "scc",
		Owner:       "boyter",
		Repo:        "scc",
		Version:     version,
		AssetName:   sccAssetName,
		VersionArgs: []string{"--version"},
	}
}

func sccAssetName(_ string, goos, goarch string) (string, error) {
	osName := map[string]string{
		"linux": "Linux", "darwin": "Darwin", "windows": "Windows",
	}[goos]
	arch := map[string]string{
		"amd64": "x86_64", "arm64": "arm64", "386": "i386",
	}[goarch]

	if osName == "" || arch == "" {
		return "", fmt.Errorf("no scc release asset known for %s/%s", goos, goarch)
	}

	extension := ".tar.gz"
	if goos == "windows" {
		extension = ".zip"
	}

	return fmt.Sprintf("scc_%s_%s%s", osName, arch, extension), nil
}
