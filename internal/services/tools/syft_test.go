package tools

import "testing"

func TestSyftAssetName(t *testing.T) {
	cases := []struct {
		version, goos, goarch string
		want                  string
		wantErr               bool
	}{
		{"v1.57.2", "linux", "amd64", "syft_1.57.2_linux_amd64.tar.gz", false},
		{"v1.57.2", "darwin", "arm64", "syft_1.57.2_darwin_arm64.tar.gz", false},
		{"v1.57.2", "windows", "amd64", "syft_1.57.2_windows_amd64.zip", false},
		{"v1.57.2", "plan9", "amd64", "", true},
		{"v1.57.2", "linux", "386", "", true},
	}

	for _, tc := range cases {
		got, err := syftAssetName(tc.version, tc.goos, tc.goarch)

		if tc.wantErr {
			if err == nil {
				t.Errorf("%s/%s: expected an error", tc.goos, tc.goarch)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%s/%s = %q, %v; want %q", tc.goos, tc.goarch, got, err, tc.want)
		}
	}
}
