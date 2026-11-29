package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/pflag"
)

// isolate removes GITINTEL_* variables from the environment and moves the
// test into an empty directory, so the host machine cannot affect results.
func isolate(t *testing.T) string {
	t.Helper()

	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(key, "GITINTEL_") {
			t.Setenv(key, "") // registers restoration of the original value
			_ = os.Unsetenv(key)
		}
	}

	dir := t.TempDir()
	t.Chdir(dir)
	return dir
}

func writeFile(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// ---------------------------------------------------------------------------
// Defaults and shape
// ---------------------------------------------------------------------------

func TestDefaultsAreValid(t *testing.T) {
	if err := Defaults().Validate(); err != nil {
		t.Fatalf("defaults must validate: %v", err)
	}
}

func TestDefaultsWithLogFileAreValid(t *testing.T) {
	cfg := Defaults()
	cfg.Log.File = "logs/gitintel.log"

	if err := cfg.Validate(); err != nil {
		t.Fatalf("default rotation settings must be valid once a log file is set: %v", err)
	}
}

// The JSON shape is what `gitintel config` prints, so scripts may depend on it.
func TestConfigJSONShape(t *testing.T) {
	data, err := json.Marshal(Defaults())
	if err != nil {
		t.Fatal(err)
	}

	var top map[string]any
	if err := json.Unmarshal(data, &top); err != nil {
		t.Fatal(err)
	}

	object := func(parent map[string]any, key string) map[string]any {
		t.Helper()
		child, ok := parent[key].(map[string]any)
		if !ok {
			t.Fatalf("%q is missing or not an object in %s", key, data)
		}
		return child
	}

	requireKeys := func(name string, got map[string]any, keys ...string) {
		t.Helper()
		for _, key := range keys {
			if _, ok := got[key]; !ok {
				t.Errorf("%s: missing key %q", name, key)
			}
		}
	}

	requireKeys("root", top, "log", "workspace", "tools", "runs")

	logConfig := object(top, "log")
	requireKeys("log", logConfig, "level", "file", "rotation")
	requireKeys("log.rotation", object(logConfig, "rotation"),
		"max_size_mb", "max_backups", "max_age_days", "compress")

	requireKeys("workspace", object(top, "workspace"), "root")
	requireKeys("runs", object(top, "runs"), "enabled", "dir")

	tools := object(top, "tools")
	requireKeys("tools", tools, "dir", "auto_install", "scc", "gitleaks", "git_sizer", "opengrep", "osv_scanner", "trivy", "syft")
	for _, name := range []string{"scc", "gitleaks", "git_sizer", "opengrep", "osv_scanner", "trivy", "syft"} {
		requireKeys("tools."+name, object(tools, name), "path", "version")
	}
	requireKeys("tools.opengrep", object(tools, "opengrep"), "rules", "ignore_file")
}

func TestExampleConfigIsValid(t *testing.T) {
	candidates := []string{
		"../../gitintel.example.yml",
		"../../gitintel.example.yaml",
		"../../examples/gitintel.yml",
		"../../gitintel.yml",
	}

	path := ""
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			absolute, err := filepath.Abs(candidate)
			if err != nil {
				t.Fatal(err)
			}
			path = absolute
			break
		}
	}
	if path == "" {
		t.Skipf("no example config found; add its path to the candidates in this test (%v)", candidates)
	}

	isolate(t)

	if _, err := Load(path, nil); err != nil {
		t.Fatalf("example config %s must load and validate: %v", path, err)
	}
}

// ---------------------------------------------------------------------------
// Loading
// ---------------------------------------------------------------------------

func TestLoadWithoutSourcesReturnsDefaults(t *testing.T) {
	isolate(t)

	got, err := Load("", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got != Defaults() {
		t.Errorf("got %+v, want defaults %+v", got, Defaults())
	}
}

func TestLoadDoesNotTouchGlobalState(t *testing.T) {
	isolate(t)

	old := Current
	t.Cleanup(func() { Current = old })

	Current = Config{Workspace: WorkspaceConfig{Root: "sentinel"}}
	t.Setenv("GITINTEL_WORKSPACE__ROOT", "changed")

	if _, err := Load("", nil); err != nil {
		t.Fatal(err)
	}
	if Current.Workspace.Root != "sentinel" {
		t.Errorf("Load modified Current: %+v", Current)
	}
}

func TestLoadYAMLOverridesOnlyWhatItSets(t *testing.T) {
	isolate(t)
	writeFile(t, "gitintel.yml", `
log:
  level: debug
workspace:
  root: custom/workspaces
tools:
  auto_install: true
  gitleaks:
    version: v8.30.1
  git_sizer:
    path: /opt/git-sizer
  osv_scanner:
    version: v2.7.1
runs:
  enabled: false
  dir: custom/runs
`)

	got, err := Load("", nil)
	if err != nil {
		t.Fatal(err)
	}

	defaults := Defaults()

	if got.Log.Level != "debug" {
		t.Errorf("log.level = %q", got.Log.Level)
	}
	if got.Workspace.Root != "custom/workspaces" {
		t.Errorf("workspace.root = %q", got.Workspace.Root)
	}
	if !got.Tools.AutoInstall {
		t.Error("tools.auto_install should be true")
	}
	if got.Tools.Gitleaks.Version != "v8.30.1" ||
		got.Tools.GitSizer.Path != "/opt/git-sizer" ||
		got.Tools.OSVScanner.Version != "v2.7.1" {
		t.Errorf("tool settings not loaded: %+v", got.Tools)
	}
	if got.Runs.Enabled || got.Runs.Dir != "custom/runs" {
		t.Errorf("runs = %+v", got.Runs)
	}

	// Keys the file does not mention keep their defaults.
	if got.Tools.Dir != defaults.Tools.Dir {
		t.Errorf("tools.dir = %q, want default %q", got.Tools.Dir, defaults.Tools.Dir)
	}
	if got.Log.Rotation != defaults.Log.Rotation {
		t.Errorf("log.rotation = %+v, want default", got.Log.Rotation)
	}
	if got.Tools.SCC != defaults.Tools.SCC {
		t.Errorf("tools.scc = %+v, want default", got.Tools.SCC)
	}
}

func TestLoadEmptyYAMLFileKeepsDefaults(t *testing.T) {
	isolate(t)
	writeFile(t, "gitintel.yml", "")

	got, err := Load("", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got != Defaults() {
		t.Errorf("an empty config file must not change anything: %+v", got)
	}
}

func TestLoadExplicitConfigPath(t *testing.T) {
	dir := isolate(t)

	path := filepath.Join(dir, "elsewhere.yaml")
	writeFile(t, path, "workspace:\n  root: from-explicit\n")
	// A discoverable file must be ignored when a path is given.
	writeFile(t, "gitintel.yml", "workspace:\n  root: from-discovery\n")

	got, err := Load(path, nil)
	if err != nil || got.Workspace.Root != "from-explicit" {
		t.Fatalf("root=%q err=%v", got.Workspace.Root, err)
	}
}

// Documents current behavior: misspelled keys are ignored, not rejected.
// If Load ever becomes strict, update this test deliberately.
func TestUnknownKeysAreIgnored(t *testing.T) {
	t.Run("yaml", func(t *testing.T) {
		isolate(t)
		writeFile(t, "gitintel.yml", "totally_unknown: true\ntools:\n  gitleeks:\n    version: v1.0.0\n")

		got, err := Load("", nil)
		if err != nil {
			t.Fatalf("unknown yaml keys should not fail loading: %v", err)
		}
		if got != Defaults() {
			t.Errorf("unknown keys changed the config: %+v", got)
		}
	})

	t.Run("environment", func(t *testing.T) {
		isolate(t)
		t.Setenv("GITINTEL_NOT__A__SETTING", "1")

		if _, err := Load("", nil); err != nil {
			t.Fatalf("unknown GITINTEL_ variables should not fail loading: %v", err)
		}
	})
}

func TestUnprefixedEnvironmentIsIgnored(t *testing.T) {
	isolate(t)
	t.Setenv("LOG__LEVEL", "debug")

	got, err := Load("", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Log.Level != Defaults().Log.Level {
		t.Errorf("a variable without the GITINTEL_ prefix changed log.level to %q", got.Log.Level)
	}
}

// ---------------------------------------------------------------------------
// Environment key mapping
// ---------------------------------------------------------------------------

func TestLoadEnvironmentKeyMapping(t *testing.T) {
	cases := []struct {
		env   string
		value string
		get   func(Config) any
		want  any
	}{
		{"GITINTEL_LOG__LEVEL", "warn", func(c Config) any { return c.Log.Level }, "warn"},
		{"GITINTEL_LOG__FILE", "x.log", func(c Config) any { return c.Log.File }, "x.log"},
		{"GITINTEL_LOG__ROTATION__MAX_SIZE_MB", "25", func(c Config) any { return c.Log.Rotation.MaxSizeMB }, 25},
		{"GITINTEL_LOG__ROTATION__MAX_BACKUPS", "7", func(c Config) any { return c.Log.Rotation.MaxBackups }, 7},
		{"GITINTEL_LOG__ROTATION__MAX_AGE_DAYS", "90", func(c Config) any { return c.Log.Rotation.MaxAgeDays }, 90},
		{"GITINTEL_LOG__ROTATION__COMPRESS", "false", func(c Config) any { return c.Log.Rotation.Compress }, false},
		{"GITINTEL_WORKSPACE__ROOT", "/data/ws", func(c Config) any { return c.Workspace.Root }, "/data/ws"},
		{"GITINTEL_TOOLS__DIR", "/data/tools", func(c Config) any { return c.Tools.Dir }, "/data/tools"},
		{"GITINTEL_TOOLS__AUTO_INSTALL", "true", func(c Config) any { return c.Tools.AutoInstall }, true},
		{"GITINTEL_TOOLS__SCC__PATH", "/bin/scc", func(c Config) any { return c.Tools.SCC.Path }, "/bin/scc"},
		{"GITINTEL_TOOLS__SCC__VERSION", "v4.1.0", func(c Config) any { return c.Tools.SCC.Version }, "v4.1.0"},
		{"GITINTEL_TOOLS__GITLEAKS__PATH", "/bin/gl", func(c Config) any { return c.Tools.Gitleaks.Path }, "/bin/gl"},
		{"GITINTEL_TOOLS__GITLEAKS__VERSION", "v8.30.1", func(c Config) any { return c.Tools.Gitleaks.Version }, "v8.30.1"},
		{"GITINTEL_TOOLS__GIT_SIZER__PATH", "/bin/gs", func(c Config) any { return c.Tools.GitSizer.Path }, "/bin/gs"},
		{"GITINTEL_TOOLS__GIT_SIZER__VERSION", "v1.5.0", func(c Config) any { return c.Tools.GitSizer.Version }, "v1.5.0"},
		{"GITINTEL_TOOLS__OPENGREP__PATH", "/bin/og", func(c Config) any { return c.Tools.Opengrep.Path }, "/bin/og"},
		{"GITINTEL_TOOLS__OPENGREP__VERSION", "v1.12.0", func(c Config) any { return c.Tools.Opengrep.Version }, "v1.12.0"},
		{"GITINTEL_TOOLS__OPENGREP__RULES", "/data/rules", func(c Config) any { return c.Tools.Opengrep.Rules }, "/data/rules"},
		{"GITINTEL_TOOLS__OPENGREP__IGNORE_FILE", "/data/ignore.txt", func(c Config) any { return c.Tools.Opengrep.IgnoreFile }, "/data/ignore.txt"},
		{"GITINTEL_TOOLS__OSV_SCANNER__PATH", "/bin/osv", func(c Config) any { return c.Tools.OSVScanner.Path }, "/bin/osv"},
		{"GITINTEL_TOOLS__OSV_SCANNER__VERSION", "v2.7.1", func(c Config) any { return c.Tools.OSVScanner.Version }, "v2.7.1"},
		{"GITINTEL_TOOLS__TRIVY__PATH", "/bin/trivy", func(c Config) any { return c.Tools.Trivy.Path }, "/bin/trivy"},
		{"GITINTEL_TOOLS__TRIVY__VERSION", "v0.76.2", func(c Config) any { return c.Tools.Trivy.Version }, "v0.76.2"},
		{"GITINTEL_TOOLS__SYFT__PATH", "/bin/syft", func(c Config) any { return c.Tools.Syft.Path }, "/bin/syft"},
		{"GITINTEL_TOOLS__SYFT__VERSION", "v1.57.2", func(c Config) any { return c.Tools.Syft.Version }, "v1.57.2"},
		{"GITINTEL_RUNS__ENABLED", "false", func(c Config) any { return c.Runs.Enabled }, false},
		{"GITINTEL_RUNS__DIR", "/data/runs", func(c Config) any { return c.Runs.Dir }, "/data/runs"},
	}

	for _, tc := range cases {
		t.Run(tc.env, func(t *testing.T) {
			isolate(t)
			t.Setenv(tc.env, tc.value)

			got, err := Load("", nil)
			if err != nil {
				t.Fatal(err)
			}
			if v := tc.get(got); v != tc.want {
				t.Errorf("got %v (%T), want %v (%T)", v, v, tc.want, tc.want)
			}
		})
	}
}

func TestLoadRejectsMalformedValues(t *testing.T) {
	t.Run("environment bool", func(t *testing.T) {
		isolate(t)
		t.Setenv("GITINTEL_TOOLS__AUTO_INSTALL", "definitely-not-a-bool")

		if _, err := Load("", nil); err == nil {
			t.Fatal("expected a decode error")
		}
	})

	t.Run("environment int", func(t *testing.T) {
		isolate(t)
		t.Setenv("GITINTEL_LOG__ROTATION__MAX_SIZE_MB", "ten")

		if _, err := Load("", nil); err == nil {
			t.Fatal("expected a decode error")
		}
	})

	t.Run("yaml bool", func(t *testing.T) {
		isolate(t)
		writeFile(t, "gitintel.yml", "tools:\n  auto_install: maybe\n")

		_, err := Load("", nil)
		if err == nil || !strings.Contains(err.Error(), "decode configuration") {
			t.Fatalf("err = %v", err)
		}
	})
}

// ---------------------------------------------------------------------------
// Precedence: defaults < yaml < environment < explicit flags
// ---------------------------------------------------------------------------

func TestPrecedence(t *testing.T) {
	newFlags := func() *pflag.FlagSet {
		flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
		flags.String("log.level", "info", "")
		return flags
	}

	t.Run("yaml beats defaults", func(t *testing.T) {
		isolate(t)
		writeFile(t, "gitintel.yml", "log:\n  level: debug\n")

		got, err := Load("", nil)
		if err != nil || got.Log.Level != "debug" {
			t.Fatalf("level=%q err=%v", got.Log.Level, err)
		}
	})

	t.Run("env beats yaml", func(t *testing.T) {
		isolate(t)
		writeFile(t, "gitintel.yml", "log:\n  level: debug\n")
		t.Setenv("GITINTEL_LOG__LEVEL", "warn")

		got, err := Load("", nil)
		if err != nil || got.Log.Level != "warn" {
			t.Fatalf("level=%q err=%v", got.Log.Level, err)
		}
	})

	t.Run("unchanged flag default does not override yaml", func(t *testing.T) {
		isolate(t)
		writeFile(t, "gitintel.yml", "log:\n  level: debug\n")

		got, err := Load("", newFlags())
		if err != nil || got.Log.Level != "debug" {
			t.Fatalf("level=%q err=%v", got.Log.Level, err)
		}
	})

	t.Run("unchanged flag default does not override env", func(t *testing.T) {
		isolate(t)
		writeFile(t, "gitintel.yml", "log:\n  level: debug\n")
		t.Setenv("GITINTEL_LOG__LEVEL", "warn")

		got, err := Load("", newFlags())
		if err != nil || got.Log.Level != "warn" {
			t.Fatalf("level=%q err=%v", got.Log.Level, err)
		}
	})

	t.Run("explicit flag beats env and yaml", func(t *testing.T) {
		isolate(t)
		writeFile(t, "gitintel.yml", "log:\n  level: debug\n")
		t.Setenv("GITINTEL_LOG__LEVEL", "warn")

		flags := newFlags()
		if err := flags.Set("log.level", "error"); err != nil {
			t.Fatal(err)
		}

		got, err := Load("", flags)
		if err != nil || got.Log.Level != "error" {
			t.Fatalf("level=%q err=%v", got.Log.Level, err)
		}
	})

	t.Run("explicit flag beats the built-in default", func(t *testing.T) {
		isolate(t)

		flags := newFlags()
		if err := flags.Set("log.level", "debug"); err != nil {
			t.Fatal(err)
		}

		got, err := Load("", flags)
		if err != nil || got.Log.Level != "debug" {
			t.Fatalf("level=%q err=%v", got.Log.Level, err)
		}
	})
}

// Flag names with dots must map onto nested keys, and bool flags must not
// reset a value that came from another source when left unchanged.
func TestNestedAndBoolFlags(t *testing.T) {
	t.Run("nested string flag", func(t *testing.T) {
		isolate(t)

		flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
		flags.String("workspace.root", ".gitintel/workspaces", "")
		if err := flags.Set("workspace.root", "from-flag"); err != nil {
			t.Fatal(err)
		}

		got, err := Load("", flags)
		if err != nil || got.Workspace.Root != "from-flag" {
			t.Fatalf("root=%q err=%v", got.Workspace.Root, err)
		}
	})

	t.Run("unchanged bool flag keeps env value", func(t *testing.T) {
		isolate(t)
		t.Setenv("GITINTEL_TOOLS__AUTO_INSTALL", "true")

		flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
		flags.Bool("tools.auto_install", false, "")

		got, err := Load("", flags)
		if err != nil || !got.Tools.AutoInstall {
			t.Fatalf("auto_install=%v err=%v", got.Tools.AutoInstall, err)
		}
	})

	t.Run("changed bool flag overrides env", func(t *testing.T) {
		isolate(t)
		t.Setenv("GITINTEL_TOOLS__AUTO_INSTALL", "true")

		flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
		flags.Bool("tools.auto_install", false, "")
		if err := flags.Set("tools.auto_install", "false"); err != nil {
			t.Fatal(err)
		}

		got, err := Load("", flags)
		if err != nil || got.Tools.AutoInstall {
			t.Fatalf("auto_install=%v err=%v", got.Tools.AutoInstall, err)
		}
	})
}

// ---------------------------------------------------------------------------
// Errors
// ---------------------------------------------------------------------------

func TestLoadErrors(t *testing.T) {
	t.Run("missing explicit file", func(t *testing.T) {
		isolate(t)
		if _, err := Load("does-not-exist.yml", nil); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("malformed yaml", func(t *testing.T) {
		isolate(t)
		writeFile(t, "gitintel.yml", "log: [unclosed\n")

		_, err := Load("", nil)
		if err == nil || !strings.Contains(err.Error(), "load config") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("invalid value is rejected by validation", func(t *testing.T) {
		isolate(t)
		t.Setenv("GITINTEL_LOG__LEVEL", "loud")

		_, err := Load("", nil)
		if err == nil || !strings.Contains(err.Error(), "log.level") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("invalid pinned version from the environment", func(t *testing.T) {
		isolate(t)
		t.Setenv("GITINTEL_TOOLS__OSV_SCANNER__VERSION", "2.7.1")

		_, err := Load("", nil)
		if err == nil || !strings.Contains(err.Error(), "tools.osv_scanner.version") {
			t.Fatalf("err = %v", err)
		}
	})
}

// ---------------------------------------------------------------------------
// findConfig
// ---------------------------------------------------------------------------

func TestFindConfigPriority(t *testing.T) {
	order := []string{"gitintel.yml", "gitintel.yaml", ".gitintel.yml", ".gitintel.yaml"}

	for i, want := range order {
		t.Run(want, func(t *testing.T) {
			isolate(t)
			for _, name := range order[i:] {
				writeFile(t, name, "")
			}

			got, err := findConfig("")
			if err != nil || got != want {
				t.Fatalf("got %q err=%v, want %q", got, err, want)
			}
		})
	}
}

func TestFindConfigEdgeCases(t *testing.T) {
	t.Run("none found", func(t *testing.T) {
		isolate(t)
		if got, err := findConfig(""); err != nil || got != "" {
			t.Fatalf("got %q err=%v", got, err)
		}
	})

	t.Run("explicit path is returned untouched", func(t *testing.T) {
		isolate(t)
		if got, err := findConfig("anything.yml"); err != nil || got != "anything.yml" {
			t.Fatalf("got %q err=%v", got, err)
		}
	})

	t.Run("directory with a config name is rejected", func(t *testing.T) {
		isolate(t)
		if err := os.Mkdir("gitintel.yml", 0o755); err != nil {
			t.Fatal(err)
		}

		_, err := findConfig("")
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("err = %v", err)
		}
	})
}

// ---------------------------------------------------------------------------
// Validate
// ---------------------------------------------------------------------------

func TestValidate(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*Config)
		wantErr string // empty means the config must be valid
	}{
		{"defaults", func(*Config) {}, ""},

		{"unknown log level", func(c *Config) { c.Log.Level = "loud" }, "log.level"},
		{"fatal is not an slog level", func(c *Config) { c.Log.Level = "fatal" }, "log.level"},
		{"empty log level", func(c *Config) { c.Log.Level = "" }, "log.level"},
		{"debug level", func(c *Config) { c.Log.Level = "debug" }, ""},
		{"warn level", func(c *Config) { c.Log.Level = "warn" }, ""},
		{"error level", func(c *Config) { c.Log.Level = "error" }, ""},

		{"blank workspace root", func(c *Config) { c.Workspace.Root = "   " }, "workspace.root"},
		{"empty workspace root", func(c *Config) { c.Workspace.Root = "" }, "workspace.root"},

		{"rotation ignored without log file", func(c *Config) { c.Log.Rotation.MaxSizeMB = 0 }, ""},
		{"rotation size required with log file", func(c *Config) {
			c.Log.File = "x.log"
			c.Log.Rotation.MaxSizeMB = 0
		}, "max_size_mb"},
		{"negative rotation size", func(c *Config) {
			c.Log.File = "x.log"
			c.Log.Rotation.MaxSizeMB = -5
		}, "max_size_mb"},
		{"negative backups", func(c *Config) {
			c.Log.File = "x.log"
			c.Log.Rotation.MaxBackups = -1
		}, "max_backups"},
		{"zero backups is allowed", func(c *Config) {
			c.Log.File = "x.log"
			c.Log.Rotation.MaxBackups = 0
		}, ""},
		{"negative age", func(c *Config) {
			c.Log.File = "x.log"
			c.Log.Rotation.MaxAgeDays = -1
		}, "max_age_days"},
		{"zero age is allowed", func(c *Config) {
			c.Log.File = "x.log"
			c.Log.Rotation.MaxAgeDays = 0
		}, ""},

		{"log levels are case-insensitive", func(c *Config) { c.Log.Level = "WARN" }, ""},
		{"log levels accept offsets", func(c *Config) { c.Log.Level = "info+2" }, ""},

		{"scc version without v", func(c *Config) { c.Tools.SCC.Version = "4.1.0" }, "tools.scc.version"},
		{"gitleaks version too short", func(c *Config) { c.Tools.Gitleaks.Version = "v8.30" }, "tools.gitleaks.version"},
		{"git-sizer version latest", func(c *Config) { c.Tools.GitSizer.Version = "latest" }, "tools.git_sizer.version"},
		{"osv-scanner prerelease", func(c *Config) { c.Tools.OSVScanner.Version = "v2.7.1-rc1" }, "tools.osv_scanner.version"},
		{"trivy version without v", func(c *Config) { c.Tools.Trivy.Version = "0.76.2" }, "tools.trivy.version"},
		{"syft version without v", func(c *Config) { c.Tools.Syft.Version = "1.57.2" }, "tools.syft.version"},
		{"syft version latest", func(c *Config) { c.Tools.Syft.Version = "latest" }, "tools.syft.version"},
		{"opengrep version without v", func(c *Config) { c.Tools.Opengrep.Version = "1.12.0" }, "tools.opengrep.version"},
		{"opengrep version latest", func(c *Config) { c.Tools.Opengrep.Version = "latest" }, "tools.opengrep.version"},
		{"opengrep prerelease", func(c *Config) { c.Tools.Opengrep.Version = "v2.0.0-alpha.3" }, "tools.opengrep.version"},
		{"opengrep rules and ignore file are not validated", func(c *Config) {
			c.Tools.Opengrep.Rules = "any source, checked when opengrep runs"
			c.Tools.Opengrep.IgnoreFile = "any/path"
		}, ""},
		{"version with four parts", func(c *Config) { c.Tools.SCC.Version = "v1.2.3.4" }, "tools.scc.version"},
		{"version uppercase V", func(c *Config) { c.Tools.SCC.Version = "V1.2.3" }, "tools.scc.version"},
		{"version with trailing space", func(c *Config) { c.Tools.SCC.Version = "v1.2.3 " }, "tools.scc.version"},
		{"version with leading space", func(c *Config) { c.Tools.SCC.Version = " v1.2.3" }, "tools.scc.version"},
		{"version with trailing newline", func(c *Config) { c.Tools.SCC.Version = "v1.2.3\n" }, "tools.scc.version"},
		{"version zero", func(c *Config) { c.Tools.SCC.Version = "v0.0.0" }, ""},
		{"valid pinned versions", func(c *Config) {
			c.Tools.SCC.Version = "v4.1.0"
			c.Tools.Gitleaks.Version = "v8.30.1"
			c.Tools.GitSizer.Version = "v1.5.0"
			c.Tools.Opengrep.Version = "v1.12.0"
			c.Tools.OSVScanner.Version = "v2.7.1"
			c.Tools.Trivy.Version = "v0.76.2"
			c.Tools.Syft.Version = "v1.57.2"
		}, ""},

		{"runs enabled without dir", func(c *Config) { c.Runs.Dir = "" }, "runs.dir"},
		{"runs enabled with blank dir", func(c *Config) { c.Runs.Dir = "  " }, "runs.dir"},
		{"runs disabled without dir", func(c *Config) {
			c.Runs.Enabled = false
			c.Runs.Dir = ""
		}, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Defaults()
			tc.mutate(&cfg)

			err := cfg.Validate()
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func TestRunsDirHelper(t *testing.T) {
	old := Current
	t.Cleanup(func() { Current = old })

	Current = Config{Runs: RunsConfig{Enabled: true, Dir: "somewhere"}}
	if got := RunsDir(); got != "somewhere" {
		t.Errorf("enabled: got %q", got)
	}

	Current.Runs.Enabled = false
	if got := RunsDir(); got != "" {
		t.Errorf("disabled: got %q, want empty", got)
	}
}

// Each source sets different keys; none of them may replace a sibling section.
func TestLoadMergesSourcesKeyByKey(t *testing.T) {
	isolate(t)

	writeFile(t, "gitintel.yml", "workspace:\n  root: /yaml/ws\ntools:\n  scc:\n    version: v3.5.0\n")
	t.Setenv("GITINTEL_TOOLS__GITLEAKS__VERSION", "v8.30.1")
	t.Setenv("GITINTEL_RUNS__DIR", "/env/runs")

	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	flags.Bool("tools.auto_install", false, "")
	if err := flags.Set("tools.auto_install", "true"); err != nil {
		t.Fatal(err)
	}

	got, err := Load("", flags)
	if err != nil {
		t.Fatal(err)
	}

	if got.Workspace.Root != "/yaml/ws" || got.Tools.SCC.Version != "v3.5.0" {
		t.Errorf("YAML values lost: %+v", got)
	}
	if got.Tools.Gitleaks.Version != "v8.30.1" || got.Runs.Dir != "/env/runs" {
		t.Errorf("environment values lost: %+v", got)
	}
	if !got.Tools.AutoInstall {
		t.Error("the flag value was lost")
	}

	d := Defaults()
	if got.Tools.Dir != d.Tools.Dir || got.Tools.OSVScanner != d.Tools.OSVScanner ||
		got.Runs.Enabled != d.Runs.Enabled || got.Log != d.Log {
		t.Errorf("unrelated defaults were replaced: %+v", got)
	}
}

// pflag marks a flag as changed whenever it is set, even to its default
// value, so an explicitly passed flag must still beat the environment.
func TestFlagSetToItsDefaultValueStillWins(t *testing.T) {
	isolate(t)
	t.Setenv("GITINTEL_LOG__LEVEL", "error")

	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	flags.String("log.level", "info", "")
	if err := flags.Set("log.level", "info"); err != nil {
		t.Fatal(err)
	}

	got, err := Load("", flags)
	if err != nil || got.Log.Level != "info" {
		t.Fatalf("level=%q err=%v", got.Log.Level, err)
	}
}

func TestLoadExplicitPathProblems(t *testing.T) {
	t.Run("a missing file names the path", func(t *testing.T) {
		isolate(t)

		_, err := Load("nope.yml", nil)
		if err == nil || !strings.Contains(err.Error(), "load config") || !strings.Contains(err.Error(), "nope.yml") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("a directory is rejected", func(t *testing.T) {
		isolate(t)
		if err := os.Mkdir("a-directory", 0o755); err != nil {
			t.Fatal(err)
		}

		if _, err := Load("a-directory", nil); err == nil || !strings.Contains(err.Error(), "load config") {
			t.Fatalf("err = %v", err)
		}
	})
}

// Documents current behavior: only the double underscore separates levels, so
// a single-underscore typo is silently ignored.
func TestSingleUnderscoreEnvironmentTyposAreIgnored(t *testing.T) {
	isolate(t)
	t.Setenv("GITINTEL_LOG_LEVEL", "debug")
	t.Setenv("GITINTEL_TOOLS_AUTO_INSTALL", "true")

	got, err := Load("", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got != Defaults() {
		t.Errorf("got %+v, want the defaults", got)
	}
}

// The default locations are part of the CLI's behavior; change them on purpose.
func TestDefaultValuesArePinned(t *testing.T) {
	d := Defaults()
	base := DataDir()

	if d.Log.Level != "info" || d.Log.File != "" {
		t.Errorf("log = %+v", d.Log)
	}
	if want := (RotationConfig{MaxSizeMB: 10, MaxBackups: 5, MaxAgeDays: 30, Compress: true}); d.Log.Rotation != want {
		t.Errorf("rotation = %+v, want %+v", d.Log.Rotation, want)
	}
	if d.Workspace.Root != filepath.Join(base, "workspaces") {
		t.Errorf("workspace.root = %q, want it under %q", d.Workspace.Root, base)
	}
	if d.Tools.Dir != filepath.Join(base, "tools") || d.Tools.AutoInstall {
		t.Errorf("tools = %+v", d.Tools)
	}
	for name, tool := range map[string][2]string{
		"scc":         {d.Tools.SCC.Path, d.Tools.SCC.Version},
		"gitleaks":    {d.Tools.Gitleaks.Path, d.Tools.Gitleaks.Version},
		"git_sizer":   {d.Tools.GitSizer.Path, d.Tools.GitSizer.Version},
		"opengrep":    {d.Tools.Opengrep.Path, d.Tools.Opengrep.Version},
		"osv_scanner": {d.Tools.OSVScanner.Path, d.Tools.OSVScanner.Version},
		"trivy":       {d.Tools.Trivy.Path, d.Tools.Trivy.Version},
		"syft":        {d.Tools.Syft.Path, d.Tools.Syft.Version},
	} {
		if tool != [2]string{"", ""} {
			t.Errorf("tools.%s should default to auto-detect and the latest version, got %v", name, tool)
		}
	}
	if d.Tools.Opengrep != (OpengrepConfig{}) {
		t.Errorf("opengrep must not default to any rule source, got %+v", d.Tools.Opengrep)
	}
	if !d.Runs.Enabled || d.Runs.Dir != filepath.Join(base, "runs") {
		t.Errorf("runs = %+v", d.Runs)
	}
}

func TestTrivyConfig(t *testing.T) {
	if got := Defaults().Tools.Trivy; got != (TrivyConfig{}) {
		t.Fatalf("defaults = %+v", got)
	}

	for version, valid := range map[string]bool{
		"": true, "v0.76.2": true, "0.76.2": false, "latest": false,
	} {
		cfg := Defaults()
		cfg.Tools.Trivy.Version = version

		err := cfg.Validate()
		if valid && err != nil {
			t.Errorf("%q: unexpected error: %v", version, err)
		}
		if !valid && (err == nil || !strings.Contains(err.Error(), "tools.trivy.version")) {
			t.Errorf("%q: got %v, want a tools.trivy.version error", version, err)
		}
	}
}

func TestTrivyVersionFromEnvironment(t *testing.T) {
	isolate(t)
	t.Setenv("GITINTEL_TOOLS__TRIVY__VERSION", "v0.76.2")

	cfg, err := Load("", nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Tools.Trivy.Version != "v0.76.2" {
		t.Fatalf("version = %q", cfg.Tools.Trivy.Version)
	}
}

func TestSyftConfig(t *testing.T) {
	if got := Defaults().Tools.Syft; got != (SyftConfig{}) {
		t.Fatalf("defaults = %+v", got)
	}

	for version, valid := range map[string]bool{
		"": true, "v1.57.2": true, "1.57.2": false, "latest": false,
	} {
		cfg := Defaults()
		cfg.Tools.Syft.Version = version

		err := cfg.Validate()
		if valid && err != nil {
			t.Errorf("%q: unexpected error: %v", version, err)
		}
		if !valid && (err == nil || !strings.Contains(err.Error(), "tools.syft.version")) {
			t.Errorf("%q: got %v, want a tools.syft.version error", version, err)
		}
	}
}

func TestSyftVersionFromEnvironment(t *testing.T) {
	isolate(t)
	t.Setenv("GITINTEL_TOOLS__SYFT__VERSION", "v1.57.2")

	cfg, err := Load("", nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Tools.Syft.Version != "v1.57.2" {
		t.Fatalf("version = %q", cfg.Tools.Syft.Version)
	}
}

func TestOpengrepConfig(t *testing.T) {
	t.Run("defaults are empty", func(t *testing.T) {
		if got := Defaults().Tools.Opengrep; got != (OpengrepConfig{}) {
			t.Fatalf("defaults = %+v", got)
		}
	})

	t.Run("version validation", func(t *testing.T) {
		for version, valid := range map[string]bool{
			"": true, "v1.12.0": true, "1.12.0": false, "latest": false, "v1.12": false,
		} {
			cfg := Defaults()
			cfg.Tools.Opengrep.Version = version

			err := cfg.Validate()
			if valid && err != nil {
				t.Errorf("%q: unexpected error: %v", version, err)
			}
			if !valid && (err == nil || !strings.Contains(err.Error(), "tools.opengrep.version")) {
				t.Errorf("%q: got %v, want a tools.opengrep.version error", version, err)
			}
		}
	})

	t.Run("yaml sets rules and ignore file", func(t *testing.T) {
		isolate(t)
		writeFile(t, "gitintel.yml", `
tools:
  opengrep:
    rules: "git+https://example.com/rules.git#v1"
    ignore_file: ".opengrep-ignore"
`)

		got, err := Load("", nil)
		if err != nil {
			t.Fatal(err)
		}

		want := OpengrepConfig{
			Rules:      "git+https://example.com/rules.git#v1",
			IgnoreFile: ".opengrep-ignore",
		}
		if got.Tools.Opengrep != want {
			t.Errorf("opengrep = %+v, want %+v", got.Tools.Opengrep, want)
		}
	})

	t.Run("environment beats yaml", func(t *testing.T) {
		isolate(t)
		writeFile(t, "gitintel.yml", "tools:\n  opengrep:\n    rules: from-yaml\n    ignore_file: ignore-from-yaml\n")
		t.Setenv("GITINTEL_TOOLS__OPENGREP__RULES", "from-env")

		got, err := Load("", nil)
		if err != nil {
			t.Fatal(err)
		}

		if got.Tools.Opengrep.Rules != "from-env" {
			t.Errorf("rules = %q, want the environment value", got.Tools.Opengrep.Rules)
		}
		if got.Tools.Opengrep.IgnoreFile != "ignore-from-yaml" {
			t.Errorf("ignore_file = %q, want the yaml value to survive", got.Tools.Opengrep.IgnoreFile)
		}
	})

	t.Run("invalid pinned version from the environment", func(t *testing.T) {
		isolate(t)
		t.Setenv("GITINTEL_TOOLS__OPENGREP__VERSION", "1.12.0")

		_, err := Load("", nil)
		if err == nil || !strings.Contains(err.Error(), "tools.opengrep.version") {
			t.Fatalf("err = %v", err)
		}
	})
}
