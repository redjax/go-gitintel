package config

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestDataDir(t *testing.T) {
	home := t.TempDir()
	xdg := t.TempDir()
	localAppData := t.TempDir()

	withHome := func() (string, error) { return home, nil }
	noHome := func() (string, error) { return "", errors.New("no home directory") }
	env := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}

	cases := []struct {
		name   string
		goos   string
		env    map[string]string
		home   func() (string, error)
		want   string
		wantOK bool
	}{
		{"linux default", "linux", nil, withHome,
			filepath.Join(home, ".local", "share", "gitintel"), true},
		{"linux XDG_DATA_HOME", "linux", map[string]string{"XDG_DATA_HOME": xdg}, withHome,
			filepath.Join(xdg, "gitintel"), true},
		{"linux relative XDG_DATA_HOME is ignored", "linux", map[string]string{"XDG_DATA_HOME": "relative/dir"}, withHome,
			filepath.Join(home, ".local", "share", "gitintel"), true},
		{"darwin default", "darwin", nil, withHome,
			filepath.Join(home, "Library", "Application Support", "gitintel"), true},
		{"darwin XDG_DATA_HOME", "darwin", map[string]string{"XDG_DATA_HOME": xdg}, withHome,
			filepath.Join(xdg, "gitintel"), true},
		{"windows LocalAppData", "windows", map[string]string{"LocalAppData": localAppData}, withHome,
			filepath.Join(localAppData, "gitintel"), true},
		{"windows fallback", "windows", nil, withHome,
			filepath.Join(home, "AppData", "Local", "gitintel"), true},
		{"no home directory", "linux", nil, noHome, "", false},
		{"no home directory on windows", "windows", nil, noHome, "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := dataDir(tc.goos, env(tc.env), tc.home)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("dataDir() = %q, %v; want %q, %v", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestDefaultsShareOneDataDirectory(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("LocalAppData", t.TempDir())

	d := Defaults()
	base := DataDir()

	if !filepath.IsAbs(base) {
		t.Fatalf("data dir %q should be absolute", base)
	}
	if d.Workspace.Root != filepath.Join(base, "workspaces") ||
		d.Tools.Dir != filepath.Join(base, "tools") ||
		d.Runs.Dir != filepath.Join(base, "runs") {
		t.Errorf("defaults do not share %q: %+v", base, d)
	}
}
