package tools

import "testing"

func TestGrantAssetNames(t *testing.T) {
	spec := Grant("v0.8.0")

	if err := validateSpec(spec); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		goos, goarch, want string
		wantErr            bool
	}{
		{"linux", "amd64", "grant_0.8.0_linux_amd64.tar.gz", false},
		{"linux", "arm64", "grant_0.8.0_linux_arm64.tar.gz", false},
		{"darwin", "arm64", "grant_0.8.0_darwin_arm64.tar.gz", false},
		{"windows", "amd64", "grant_0.8.0_windows_amd64.zip", false},
		{"linux", "386", "", true},
		{"plan9", "amd64", "", true},
	} {
		got, err := spec.AssetName(spec.Version, tc.goos, tc.goarch)
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Errorf("%s/%s = %q, %v", tc.goos, tc.goarch, got, err)
		}
	}
}
