package cmd

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ingit.dev/redjax/go-gitintel/internal/config"
)

func decodeConfig(t *testing.T, stdout string) config.Config {
	t.Helper()

	var cfg config.Config
	if err := json.Unmarshal([]byte(stdout), &cfg); err != nil {
		t.Fatalf("the config command must print JSON: %v\n%s", err, stdout)
	}
	return cfg
}

func TestRootPrintsHelpWithoutASubcommand(t *testing.T) {
	isolateCLI(t)

	stdout, _, err := runCLI(t)
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		"Run tools against Git repositories",
		"clone", "config", "git-sizer", "gitleaks", "osv-scanner", "runs", "scc", "tools", "trivy", "workspace",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("help is missing %q:\n%s", want, stdout)
		}
	}
}

func TestSubcommandNamesAndAliases(t *testing.T) {
	root, _ := NewRootCommand()

	cases := []struct {
		args []string
		want string
	}{
		{[]string{"clone"}, "clone"},
		{[]string{"config"}, "config"},
		{[]string{"scc"}, "scc"},
		{[]string{"count-loc"}, "scc"},
		{[]string{"count"}, "scc"},
		{[]string{"gitleaks"}, "gitleaks"},
		{[]string{"secrets"}, "gitleaks"},
		{[]string{"git-sizer"}, "git-sizer"},
		{[]string{"gitsizer"}, "git-sizer"},
		{[]string{"sizer"}, "git-sizer"},
		{[]string{"osv-scanner"}, "osv-scanner"},
		{[]string{"osvscanner"}, "osv-scanner"},
		{[]string{"osv"}, "osv-scanner"},
		{[]string{"trivy"}, "trivy"},
		{[]string{"vulns"}, "osv-scanner"},
		{[]string{"workspace"}, "workspace"},
		{[]string{"ws"}, "workspace"},
		{[]string{"ws", "ls"}, "list"},
		{[]string{"ws", "rm"}, "remove"},
		{[]string{"tools", "ls"}, "list"},
		{[]string{"tools", "rm"}, "uninstall"},
		{[]string{"tools", "remove"}, "uninstall"},
		{[]string{"runs", "ls"}, "list"},
	}

	for _, tc := range cases {
		found, _, err := root.Find(tc.args)
		if err != nil || found.Name() != tc.want {
			t.Errorf("Find(%v) = %v err=%v, want %q", tc.args, found.Name(), err, tc.want)
		}
	}
}

func TestConfigCommandPrintsTheEffectiveConfiguration(t *testing.T) {
	t.Run("the defaults", func(t *testing.T) {
		isolateCLI(t)

		stdout, _, err := runCLI(t, "config")
		if err != nil {
			t.Fatal(err)
		}
		if got := decodeConfig(t, stdout); got != config.Defaults() {
			t.Errorf("got %+v, want the defaults", got)
		}
	})

	t.Run("every source is layered in order", func(t *testing.T) {
		isolateCLI(t)

		if err := os.WriteFile("gitintel.yml", []byte(
			"log:\n  level: warn\nworkspace:\n  root: yaml-ws\nruns:\n  dir: yaml-runs\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GITINTEL_LOG__LEVEL", "error")
		t.Setenv("GITINTEL_RUNS__DIR", "env-runs")
		t.Setenv("GITINTEL_TOOLS__AUTO_INSTALL", "true")

		stdout, _, err := runCLI(t, "config", "--log.level", "debug")
		if err != nil {
			t.Fatal(err)
		}

		got := decodeConfig(t, stdout)
		if got.Log.Level != "debug" { // flag beats environment and YAML
			t.Errorf("log.level = %q", got.Log.Level)
		}
		if got.Runs.Dir != "env-runs" { // environment beats YAML
			t.Errorf("runs.dir = %q", got.Runs.Dir)
		}
		if got.Workspace.Root != "yaml-ws" { // YAML beats defaults
			t.Errorf("workspace.root = %q", got.Workspace.Root)
		}
		if !got.Tools.AutoInstall {
			t.Error("tools.auto_install = false")
		}
		if got.Tools.Dir != config.Defaults().Tools.Dir {
			t.Errorf("tools.dir = %q, want the default", got.Tools.Dir)
		}
	})

	t.Run("an explicit --config file replaces discovery", func(t *testing.T) {
		isolateCLI(t)

		if err := os.WriteFile("gitintel.yml", []byte("workspace:\n  root: discovered\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		explicit := filepath.Join(t.TempDir(), "other.yml")
		if err := os.WriteFile(explicit, []byte("workspace:\n  root: explicit\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		stdout, _, err := runCLI(t, "--config", explicit, "config")
		if err != nil {
			t.Fatal(err)
		}
		if got := decodeConfig(t, stdout).Workspace.Root; got != "explicit" {
			t.Errorf("workspace.root = %q", got)
		}
	})

	t.Run("the config command takes no arguments", func(t *testing.T) {
		isolateCLI(t)

		if _, _, err := runCLI(t, "config", "extra"); err == nil {
			t.Fatal("expected an error for a stray argument")
		}
	})
}

func TestLogLevelReachesTheLogger(t *testing.T) {
	const marker = "logging initialized" // a debug-level message

	cases := []struct {
		name      string
		yaml      string
		env       string
		args      []string
		wantDebug bool
	}{
		{"default level", "", "", nil, false},
		{"flag after the subcommand", "", "", []string{"--log.level", "debug"}, true},
		{"flag before the subcommand", "", "", []string{"--log.level=debug"}, true},
		{"environment", "", "debug", nil, true},
		{"yaml", "debug", "", nil, true},
		{"flag beats environment", "", "debug", []string{"--log.level=warn"}, false},
		{"environment beats yaml", "debug", "info", nil, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateCLI(t)

			if tc.yaml != "" {
				if err := os.WriteFile("gitintel.yml", []byte("log:\n  level: "+tc.yaml+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.env != "" {
				t.Setenv("GITINTEL_LOG__LEVEL", tc.env)
			}

			_, stderr, err := runCLI(t, append([]string{"config"}, tc.args...)...)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(stderr, marker); got != tc.wantDebug {
				t.Errorf("debug message present = %v, want %v\n%s", got, tc.wantDebug, stderr)
			}
		})
	}
}

func TestLogFileReceivesLogMessages(t *testing.T) {
	dir := isolateCLI(t)

	file := filepath.Join(dir, "logs", "gitintel.log")
	t.Setenv("GITINTEL_LOG__FILE", file)

	_, stderr, err := runCLI(t, "config", "--log.level", "debug")
	if err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("the log file was not created: %v", err)
	}
	if !strings.Contains(string(data), "logging initialized") {
		t.Errorf("log file = %q", data)
	}
	if !strings.Contains(stderr, "logging initialized") {
		t.Error("the console stopped receiving messages when a log file was configured")
	}
}

func TestInvalidConfigurationStopsTheCommand(t *testing.T) {
	cases := []struct {
		name    string
		setup   func(t *testing.T)
		args    []string
		wantErr string
	}{
		{"an unknown log level flag", func(*testing.T) {}, []string{"config", "--log.level", "loud"}, `invalid log.level "loud"`},
		{"an unknown log level in the environment", func(t *testing.T) { t.Setenv("GITINTEL_LOG__LEVEL", "loud") },
			[]string{"config"}, `invalid log.level "loud"`},
		{"a malformed pinned version", func(t *testing.T) { t.Setenv("GITINTEL_TOOLS__SCC__VERSION", "1.2.3") },
			[]string{"config"}, "tools.scc.version must be empty or look like v1.2.3"},
		{"a malformed boolean", func(t *testing.T) { t.Setenv("GITINTEL_TOOLS__AUTO_INSTALL", "maybe") },
			[]string{"config"}, "decode configuration"},
		{"invalid YAML", func(t *testing.T) {
			if err := os.WriteFile("gitintel.yml", []byte("log: [unclosed\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, []string{"config"}, "load config"},
		{"a missing --config file", func(*testing.T) {}, []string{"--config", "nope.yml", "config"}, "load config"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateCLI(t)
			tc.setup(t)

			stdout, stderr, err := runCLI(t, tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
			}
			if stdout != "" {
				t.Errorf("a failed command printed to stdout: %q", stdout)
			}
			if strings.Contains(stderr, "Usage:") {
				t.Error("a configuration error should not print the usage text")
			}
		})
	}
}

func TestUnknownCommandsAndFlagsFailQuietly(t *testing.T) {
	cases := []struct {
		args    []string
		wantErr string
	}{
		{[]string{"nope"}, "unknown command"},
		{[]string{"config", "--nope"}, "unknown flag: --nope"},
		{[]string{"scc"}, "accepts 1 arg(s), received 0"},
		{[]string{"gitleaks"}, "accepts 1 arg(s), received 0"},
		{[]string{"clone", "a", "b"}, "accepts 1 arg(s), received 2"},
		{[]string{"trivy"}, "accepts 1 arg(s), received 0"},
	}

	for _, tc := range cases {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			isolateCLI(t)

			stdout, stderr, err := runCLI(t, tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
			}
			if stdout != "" || strings.Contains(stderr, "Usage:") {
				t.Errorf("usage text was printed: stdout=%q stderr=%q", stdout, stderr)
			}
		})
	}
}

func TestLoggingIsRestoredAfterEachCommand(t *testing.T) {
	isolateCLI(t)
	previous := slog.Default()

	if _, _, err := runCLI(t, "config", "--log.level", "debug"); err != nil {
		t.Fatal(err)
	}
	if slog.Default() != previous {
		t.Error("the command left its logger installed after cleanup")
	}

	root, cleanup := NewRootCommand()
	_ = root
	if err := cleanup(); err != nil {
		t.Errorf("cleanup before any command ran: %v", err)
	}
	if err := cleanup(); err != nil {
		t.Errorf("calling cleanup twice: %v", err)
	}
}

func TestDefaultDataDirectoryIsPlatformSpecific(t *testing.T) {
	dir := isolateCLI(t)

	// XDG_DATA_HOME covers Linux and macOS, LocalAppData covers Windows.
	data := filepath.Join(dir, "data")
	t.Setenv("XDG_DATA_HOME", data)
	t.Setenv("LocalAppData", data)

	stdout, _, err := runCLI(t, "config")
	if err != nil {
		t.Fatal(err)
	}

	got := decodeConfig(t, stdout)
	want := filepath.Join(data, "gitintel")

	for name, path := range map[string]string{
		"workspace.root": got.Workspace.Root,
		"tools.dir":      got.Tools.Dir,
		"runs.dir":       got.Runs.Dir,
	} {
		if filepath.Dir(path) != want {
			t.Errorf("%s = %q, want a directory directly under %q", name, path, want)
		}
	}
}
