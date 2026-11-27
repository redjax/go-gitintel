package tools

import "fmt"

func OSVScanner(version string) Spec {
	return Spec{
		Name:        "osv-scanner",
		Owner:       "google",
		Repo:        "osv-scanner",
		Version:     version,
		AssetName:   osvScannerAssetName,
		VersionArgs: []string{"--version"},
		RawBinary:   true,
	}
}

// Assets are bare binaries such as osv-scanner_linux_amd64, with no version
// in the file name.
func osvScannerAssetName(_ string, goos, goarch string) (string, error) {
	switch goos {
	case "linux", "darwin", "windows":
	default:
		return "", fmt.Errorf("no osv-scanner release asset known for %s/%s", goos, goarch)
	}

	switch goarch {
	case "amd64", "arm64":
	default:
		return "", fmt.Errorf("no osv-scanner release asset known for %s/%s", goos, goarch)
	}

	name := fmt.Sprintf("osv-scanner_%s_%s", goos, goarch)
	if goos == "windows" {
		name += ".exe"
	}

	return name, nil
}
