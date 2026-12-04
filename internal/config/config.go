package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/knadh/koanf/parsers/yaml"
	"github.com/knadh/koanf/providers/env/v2"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/providers/posflag"
	"github.com/knadh/koanf/providers/structs"
	"github.com/knadh/koanf/v2"
	"github.com/spf13/pflag"
)

// Global config object
type Config struct {
	Log       LogConfig       `koanf:"log" json:"log"`
	Workspace WorkspaceConfig `koanf:"workspace" json:"workspace"`
	Tools     ToolsConfig     `koanf:"tools" json:"tools"`
	Runs      RunsConfig      `koanf:"runs" json:"runs"`
}

// Managed app workspace config
type WorkspaceConfig struct {
	Root string `koanf:"root" json:"root"`
}

// Logger config
type LogConfig struct {
	Level    string         `koanf:"level" json:"level"`
	File     string         `koanf:"file" json:"file"`
	Rotation RotationConfig `koanf:"rotation" json:"rotation"`
}

// Log file rotation config
type RotationConfig struct {
	MaxSizeMB  int  `koanf:"max_size_mb" json:"max_size_mb"`
	MaxBackups int  `koanf:"max_backups" json:"max_backups"`
	MaxAgeDays int  `koanf:"max_age_days" json:"max_age_days"`
	Compress   bool `koanf:"compress" json:"compress"`
}

// Tool config container
type ToolsConfig struct {
	Dir         string           `koanf:"dir" json:"dir"`
	AutoInstall bool             `koanf:"auto_install" json:"auto_install"`
	SCC         SCCConfig        `koanf:"scc" json:"scc"`
	Gitleaks    GitleaksConfig   `koanf:"gitleaks" json:"gitleaks"`
	GitSizer    GitSizerConfig   `koanf:"git_sizer" json:"git_sizer"`
	Opengrep    OpengrepConfig   `koanf:"opengrep" json:"opengrep"`
	OSVScanner  OSVScannerConfig `koanf:"osv_scanner" json:"osv_scanner"`
	Trivy       TrivyConfig      `koanf:"trivy" json:"trivy"`
	Syft        SyftConfig       `koanf:"syft" json:"syft"`
	Grant       GrantConfig      `koanf:"grant" json:"grant"`
}

// SCC config
type SCCConfig struct {
	Path    string `koanf:"path" json:"path"`
	Version string `koanf:"version" json:"version"`
}

// Gitleaks config
type GitleaksConfig struct {
	Path    string `koanf:"path" json:"path"`
	Version string `koanf:"version" json:"version"`
}

// git-sizer config
type GitSizerConfig struct {
	Path    string `koanf:"path" json:"path"`
	Version string `koanf:"version" json:"version"`
}

// Grant config
type GrantConfig struct {
	Path    string `koanf:"path" json:"path"`
	Version string `koanf:"version" json:"version"`

	// Policy is the default grant policy file. Empty means list licenses only.
	Policy string `koanf:"policy" json:"policy"`
}

// Opengrep config
type OpengrepConfig struct {
	Path    string `koanf:"path" json:"path"`
	Version string `koanf:"version" json:"version"`

	// Rules is the default rule source: a file, directory, https URL, git+URL,
	// or registry pack. gitintel bundles no rules and has no default.
	Rules string `koanf:"rules" json:"rules"`

	// IgnoreFile is the default file of gitignore-style patterns to skip.
	IgnoreFile string `koanf:"ignore_file" json:"ignore_file"`
}

// osv-scanner config
type OSVScannerConfig struct {
	Path    string `koanf:"path" json:"path"`
	Version string `koanf:"version" json:"version"`
}

// Trivy config
type TrivyConfig struct {
	Path    string `koanf:"path" json:"path"`
	Version string `koanf:"version" json:"version"`
}

// Syft config
type SyftConfig struct {
	Path    string `koanf:"path" json:"path"`
	Version string `koanf:"version" json:"version"`
}

// Run manifest config
type RunsConfig struct {
	Enabled bool   `koanf:"enabled" json:"enabled"`
	Dir     string `koanf:"dir" json:"dir"`
}

// Current is populated once at startup.
var Current Config

// RunsDir returns the run manifest directory, or "" when recording is disabled.
func RunsDir() string {
	if !Current.Runs.Enabled {
		return ""
	}
	return Current.Runs.Dir
}

// Set config defaults for when no option is provided.
// This is used by the `Load` function to populate the global config.
func Defaults() Config {
	base := DataDir()

	return Config{
		Log: LogConfig{
			Level: "info",
			File:  "", // default to stdout
			Rotation: RotationConfig{
				MaxSizeMB:  10,
				MaxBackups: 5,
				MaxAgeDays: 30,
				Compress:   true,
			},
		},
		Workspace: WorkspaceConfig{
			Root: filepath.Join(base, "workspaces"),
		},
		Tools: ToolsConfig{
			Dir:         filepath.Join(base, "tools"),
			AutoInstall: false,
			SCC: SCCConfig{
				Path:    "", // Set to empty for auto-detect
				Version: "", // Set to empty to automatically use latest version
			},
			Gitleaks: GitleaksConfig{
				Path:    "",
				Version: "",
			},
			GitSizer: GitSizerConfig{
				Path:    "",
				Version: "",
			},
			Grant: GrantConfig{
				Path:    "",
				Version: "",
				Policy:  "",
			},
			Opengrep: OpengrepConfig{
				Path:    "",
				Version: "",
				// No rules are bundled or assumed. Set a source here, or pass
				// --rules, after checking the license of the rules you choose.
				Rules:      "",
				IgnoreFile: "",
			},
			OSVScanner: OSVScannerConfig{
				Path:    "",
				Version: "",
			},
			Trivy: TrivyConfig{
				Path:    "",
				Version: "",
			},
			Syft: SyftConfig{
				Path:    "",
				Version: "",
			},
		},
		Runs: RunsConfig{
			Enabled: true,
			Dir:     filepath.Join(base, "runs"),
		},
	}
}

// Load returns configuration without modifying global state.
func Load(configPath string, flags *pflag.FlagSet) (Config, error) {
	k := koanf.New(".")

	// Defaults, defined by the same struct used by the application.
	if err := k.Load(structs.Provider(Defaults(), "koanf"), nil); err != nil {
		return Config{}, fmt.Errorf("load defaults: %w", err)
	}

	// Load from gitintel.yml config file if it exists.
	path, err := findConfig(configPath)
	if err != nil {
		return Config{}, err
	}

	// Load yaml config if it exists.
	if path != "" {
		if err := k.Load(file.Provider(path), yaml.Parser()); err != nil {
			return Config{}, fmt.Errorf("load config %q: %w", path, err)
		}
	}

	// Load from environment variables.
	// Example:
	//   GITINTEL_LOG__LEVEL -> log.level
	if err := k.Load(env.Provider(".", env.Opt{
		Prefix: "GITINTEL_",
		TransformFunc: func(key, value string) (string, any) {
			key = strings.TrimPrefix(key, "GITINTEL_")
			key = strings.ToLower(key)
			key = strings.ReplaceAll(key, "__", ".")

			return key, value
		},
	}), nil); err != nil {
		return Config{}, fmt.Errorf("load environment: %w", err)
	}

	// Explicit CLI flags override previous sources.
	// Passing k prevents unchanged flag defaults from overriding
	// values that already came from defaults, YAML, or the environment.
	if flags != nil {
		if err := k.Load(posflag.Provider(flags, ".", k), nil); err != nil {
			return Config{}, fmt.Errorf("load flags: %w", err)
		}
	}

	var cfg Config

	// Decode configuration to Config struct.
	if err := k.Unmarshal("", &cfg); err != nil {
		return Config{}, fmt.Errorf("decode configuration: %w", err)
	}

	// Validate configuration
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

// Validate config
func (c Config) Validate() error {
	var level slog.Level
	if err := level.UnmarshalText([]byte(c.Log.Level)); err != nil {
		return fmt.Errorf(
			"invalid log.level %q: %w",
			c.Log.Level,
			err,
		)
	}

	if c.Log.File != "" {
		if c.Log.Rotation.MaxSizeMB <= 0 {
			return fmt.Errorf("log.rotation.max_size_mb must be greater than zero")
		}
		if c.Log.Rotation.MaxBackups < 0 {
			return fmt.Errorf("log.rotation.max_backups must not be negative")
		}
		if c.Log.Rotation.MaxAgeDays < 0 {
			return fmt.Errorf("log.rotation.max_age_days must not be negative")
		}
	}

	if strings.TrimSpace(c.Workspace.Root) == "" {
		return fmt.Errorf("workspace.root must not be empty")
	}

	var versionPattern = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

	for name, version := range map[string]string{
		"scc":         c.Tools.SCC.Version,
		"gitleaks":    c.Tools.Gitleaks.Version,
		"git_sizer":   c.Tools.GitSizer.Version,
		"grant":       c.Tools.Grant.Version,
		"opengrep":    c.Tools.Opengrep.Version,
		"osv_scanner": c.Tools.OSVScanner.Version,
		"trivy":       c.Tools.Trivy.Version,
		"syft":        c.Tools.Syft.Version,
	} {
		if version != "" && !versionPattern.MatchString(version) {
			return fmt.Errorf("tools.%s.version must be empty or look like v1.2.3", name)
		}
	}

	if c.Runs.Enabled && strings.TrimSpace(c.Runs.Dir) == "" {
		return fmt.Errorf("runs.dir must not be empty when runs.enabled is true")
	}

	return nil
}

// Search for config file if explicitly passed, or by filename in the current path.
func findConfig(explicit string) (string, error) {
	if explicit != "" {
		// The file provider will report missing/unreadable explicit files.
		return explicit, nil
	}

	for _, path := range []string{
		"gitintel.yml",
		"gitintel.yaml",
		".gitintel.yml",
		".gitintel.yaml",
	} {
		info, err := os.Stat(path)

		if errors.Is(err, os.ErrNotExist) {
			continue
		}

		if err != nil {
			return "", fmt.Errorf("inspect config %q: %w", path, err)
		}

		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("config %q is not a regular file", path)
		}

		return path, nil
	}

	return "", nil
}
