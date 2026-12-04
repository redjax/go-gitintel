package tools

import (
	"slices"
	"strings"
	"testing"
)

func TestAssetNames(t *testing.T) {
	cases := []struct {
		tool, version, goos, goarch, want string
	}{
		{"gitleaks", "v8.30.1", "linux", "amd64", "gitleaks_8.30.1_linux_x64.tar.gz"},
		{"gitleaks", "v8.30.1", "darwin", "arm64", "gitleaks_8.30.1_darwin_arm64.tar.gz"},
		{"gitleaks", "v8.30.1", "linux", "386", "gitleaks_8.30.1_linux_x32.tar.gz"},
		{"gitleaks", "v8.30.1", "windows", "amd64", "gitleaks_8.30.1_windows_x64.zip"},
		{"gitleaks", "8.30.1", "linux", "amd64", "gitleaks_8.30.1_linux_x64.tar.gz"},

		{"git-sizer", "v1.5.0", "darwin", "amd64", "git-sizer-1.5.0-darwin-amd64.zip"},
		{"git-sizer", "v1.5.0", "linux", "arm64", "git-sizer-1.5.0-linux-arm64.zip"},
		{"git-sizer", "v1.5.0", "windows", "386", "git-sizer-1.5.0-windows-386.zip"},

		{"grant", "v0.8.0", "linux", "amd64", "grant_0.8.0_linux_amd64.tar.gz"},
		{"grant", "v0.8.0", "linux", "arm64", "grant_0.8.0_linux_arm64.tar.gz"},
		{"grant", "v0.8.0", "darwin", "arm64", "grant_0.8.0_darwin_arm64.tar.gz"},
		{"grant", "v0.8.0", "windows", "amd64", "grant_0.8.0_windows_amd64.zip"},
		{"grant", "0.8.0", "linux", "amd64", "grant_0.8.0_linux_amd64.tar.gz"},

		{"opengrep", "v2.1.0", "linux", "amd64", "opengrep_linux_x86"},
		{"opengrep", "v2.1.0", "linux", "arm64", "opengrep_linux_aarch64"},
		{"opengrep", "v2.1.0", "darwin", "amd64", "opengrep_osx_x86"},
		{"opengrep", "v2.1.0", "darwin", "arm64", "opengrep_osx_arm64"},
		{"opengrep", "2.1.0", "linux", "amd64", "opengrep_linux_x86"},
		{"opengrep", "v1.12.0", "linux", "amd64", "opengrep_manylinux_x86"},
		{"opengrep", "v1.12.0", "linux", "arm64", "opengrep_manylinux_aarch64"},

		{"osv-scanner", "v2.0.0", "linux", "amd64", "osv-scanner_linux_amd64"},
		{"osv-scanner", "v2.0.0", "darwin", "arm64", "osv-scanner_darwin_arm64"},
		{"osv-scanner", "v2.0.0", "windows", "amd64", "osv-scanner_windows_amd64.exe"},

		{"scc", "v3.5.0", "linux", "amd64", "scc_Linux_x86_64.tar.gz"},
		{"scc", "v3.5.0", "darwin", "arm64", "scc_Darwin_arm64.tar.gz"},
		{"scc", "v3.5.0", "windows", "386", "scc_Windows_i386.zip"},

		{"syft", "v1.57.2", "linux", "amd64", "syft_1.57.2_linux_amd64.tar.gz"},
		{"syft", "v1.57.2", "darwin", "arm64", "syft_1.57.2_darwin_arm64.tar.gz"},
		{"syft", "v1.57.2", "windows", "amd64", "syft_1.57.2_windows_amd64.zip"},
		{"syft", "1.57.2", "linux", "amd64", "syft_1.57.2_linux_amd64.tar.gz"},

		{"trivy", "v0.76.2", "linux", "amd64", "trivy_0.76.2_Linux-64bit.tar.gz"},
		{"trivy", "v0.76.2", "linux", "arm64", "trivy_0.76.2_Linux-ARM64.tar.gz"},
		{"trivy", "v0.76.2", "darwin", "arm64", "trivy_0.76.2_macOS-ARM64.tar.gz"},
		{"trivy", "v0.76.2", "windows", "amd64", "trivy_0.76.2_windows-64bit.zip"},
		{"trivy", "0.76.2", "linux", "amd64", "trivy_0.76.2_Linux-64bit.tar.gz"},
	}

	for _, tc := range cases {
		t.Run(tc.tool+"/"+tc.goos+"_"+tc.goarch, func(t *testing.T) {
			build, ok := Lookup(tc.tool)
			if !ok {
				t.Fatalf("%s is not registered", tc.tool)
			}

			got, err := build(tc.version).AssetName(tc.version, tc.goos, tc.goarch)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAssetNamesRejectUnsupportedPlatforms(t *testing.T) {
	platforms := [][2]string{{"plan9", "amd64"}, {"freebsd", "amd64"}, {"linux", "riscv64"}}

	for _, name := range Names() {
		build, _ := Lookup(name)

		for _, p := range platforms {
			_, err := build("v1.0.0").AssetName("v1.0.0", p[0], p[1])
			if err == nil {
				t.Errorf("%s accepted %s/%s", name, p[0], p[1])
				continue
			}
			if !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), p[0]+"/"+p[1]) {
				t.Errorf("%s: error should name the tool and platform: %v", name, err)
			}
		}
	}

	osv, _ := Lookup("osv-scanner")
	if _, err := osv("v1.0.0").AssetName("v1.0.0", "linux", "386"); err == nil {
		t.Error("osv-scanner has no 32-bit release")
	}

	opengrep, _ := Lookup("opengrep")
	if _, err := opengrep("v2.1.0").AssetName("v2.1.0", "windows", "amd64"); err == nil {
		t.Error("opengrep ships Windows as a zip, which is not supported yet")
	}
}

func TestRegistry(t *testing.T) {
	if got, want := Names(), []string{
		"git-sizer",
		"gitleaks",
		"grant",
		"opengrep",
		"osv-scanner",
		"scc",
		"syft",
		"trivy",
	}; !slices.Equal(got, want) {
		t.Fatalf("Names() = %v, want %v", got, want)
	}

	sources := map[string][2]string{
		"scc":         {"boyter", "scc"},
		"gitleaks":    {"gitleaks", "gitleaks"},
		"git-sizer":   {"github", "git-sizer"},
		"grant":       {"anchore", "grant"},
		"opengrep":    {"opengrep", "opengrep"},
		"osv-scanner": {"google", "osv-scanner"},
		"syft":        {"anchore", "syft"},
		"trivy":       {"aquasecurity", "trivy"},
	}

	// Tools whose release asset is the executable itself, not an archive.
	rawBinaries := map[string]bool{
		"opengrep":    true,
		"osv-scanner": true,
	}

	for name, build := range registry {
		t.Run(name, func(t *testing.T) {
			spec := build("v1.2.3")

			if spec.Name != name {
				t.Errorf("Name = %q, registry key is %q", spec.Name, name)
			}
			if got := [2]string{spec.Owner, spec.Repo}; got != sources[name] {
				t.Errorf("source = %v, want %v", got, sources[name])
			}
			if spec.Version != "v1.2.3" || len(spec.VersionArgs) == 0 {
				t.Errorf("version or version args missing: %+v", spec)
			}
			if err := validateSpec(spec); err != nil {
				t.Errorf("registered spec is invalid: %v", err)
			}
			if spec.RawBinary != rawBinaries[name] {
				t.Errorf("RawBinary = %v, want %v", spec.RawBinary, rawBinaries[name])
			}
			if build("").Name != name {
				t.Error("building with an empty version must still identify the tool")
			}
		})
	}

	if _, ok := Lookup("nope"); ok {
		t.Error("Lookup accepted an unknown tool")
	}
}
