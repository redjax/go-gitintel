package tools

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// commonBinDirs is a variable so tests can keep the host's tools out of Detect.
var commonBinDirs = CommonBinDirs

// Request describes how to find or install one tool.
type Request struct {
	Spec        func(version string) Spec
	Executable  string // Configured path; overrides everything else.
	Version     string // Empty means the latest release.
	Dir         string // Managed tools directory.
	AutoInstall bool

	installer *Installer // Tests only; nil in production.
}

// Resolve picks an executable in this order:
//  1. the configured path
//  2. a copy already installed on the machine
//  3. the app-managed copy, downloaded if allowed
func Resolve(ctx context.Context, req Request) (string, error) {
	name := req.Spec("").Name

	if req.Version != "" {
		if err := ValidateVersion(req.Version); err != nil {
			return "", fmt.Errorf("invalid tools.%s.version: %w", name, err)
		}
	}

	if req.Executable != "" {
		path, err := exec.LookPath(req.Executable)
		if err != nil {
			return "", fmt.Errorf(
				"locate configured %s %q: %w", name, req.Executable, err,
			)
		}

		path, err = filepath.Abs(path)
		if err == nil {
			slog.Info("using configured tool", "tool", name, "path", path)
		}
		return path, err
	}

	path, found, err := Detect(name)
	if err != nil {
		return "", err
	}
	if found {
		slog.Info("using installed tool", "tool", name, "path", path)
		return path, nil
	}

	return resolveManaged(ctx, name, req)
}

func errNotFound(name string) error {
	return fmt.Errorf(
		"%s was not found on this machine; set tools.%s.path or enable tools.auto_install",
		name, name,
	)
}

func resolveManaged(ctx context.Context, name string, req Request) (string, error) {
	installer := req.installer
	if installer == nil {
		var err error
		installer, err = NewInstaller(req.Dir)
		if err != nil {
			return "", err
		}
	}

	spec := req.Spec(req.Version)

	if req.Version == "" {
		if !req.AutoInstall {
			_, path, ok, err := installer.NewestInstalled(spec)
			if err != nil {
				return "", err
			}
			if ok {
				slog.Info("using managed tool", "tool", name, "path", path)
				return path, nil
			}
			return "", errNotFound(name)
		}

		latest, err := installer.LatestVersion(ctx, spec)
		if err != nil {
			version, path, ok, installedErr := installer.NewestInstalled(spec)
			if installedErr == nil && ok {
				slog.Warn(
					"could not check for the latest version; using newest managed copy",
					"tool", name, "version", version, "error", err,
				)
				return path, nil
			}
			return "", fmt.Errorf("determine latest %s version: %w", name, err)
		}

		spec = req.Spec(latest)
	}

	if path, ok, err := installer.Installed(spec); err != nil {
		return "", err
	} else if ok {
		slog.Info("using managed tool", "tool", name, "path", path, "version", spec.Version)
		return path, nil
	}

	if !req.AutoInstall {
		return "", errNotFound(name)
	}

	path, err := installer.Ensure(ctx, spec)
	if err != nil {
		return "", fmt.Errorf(
			"install %s %s: %w; set tools.%s.path to use an existing copy",
			name, spec.Version, err, name,
		)
	}

	slog.Info("using managed tool", "tool", name, "path", path, "version", spec.Version)
	return path, nil
}

// Detect looks for an executable already installed on the machine.
func Detect(name string) (path string, found bool, err error) {
	path, err = exec.LookPath(name)
	switch {
	case err == nil:
		path, err = filepath.Abs(path)
		return path, err == nil, err
	case !errors.Is(err, exec.ErrNotFound):
		// Includes exec.ErrDot: refuse relative PATH entries.
		return "", false, fmt.Errorf("search PATH for %s: %w", name, err)
	}

	for _, dir := range commonBinDirs() {
		candidate, err := exec.LookPath(filepath.Join(dir, name))
		if err != nil {
			continue
		}

		candidate, err = filepath.Abs(candidate)
		return candidate, err == nil, err
	}

	return "", false, nil
}

// CommonBinDirs lists absolute install locations that are often missing from PATH.
func CommonBinDirs() []string {
	var dirs []string
	seen := map[string]bool{}

	add := func(dir string) {
		dir = filepath.Clean(dir)
		if !filepath.IsAbs(dir) || seen[dir] {
			return
		}
		seen[dir] = true
		dirs = append(dirs, dir)
	}

	home, _ := os.UserHomeDir()

	if gobin := os.Getenv("GOBIN"); gobin != "" {
		add(gobin)
	}
	gopath := os.Getenv("GOPATH")
	if gopath == "" && home != "" {
		gopath = filepath.Join(home, "go")
	}
	for _, p := range filepath.SplitList(gopath) {
		add(filepath.Join(p, "bin"))
	}

	if home != "" {
		add(filepath.Join(home, ".local", "bin"))
		add(filepath.Join(home, "bin"))
	}

	switch runtime.GOOS {
	case "windows":
		if dir := os.Getenv("LOCALAPPDATA"); dir != "" {
			add(filepath.Join(dir, "Microsoft", "WinGet", "Links"))
		}
		if dir := os.Getenv("SCOOP"); dir != "" {
			add(filepath.Join(dir, "shims"))
		} else if home != "" {
			add(filepath.Join(home, "scoop", "shims"))
		}
		if dir := os.Getenv("ChocolateyInstall"); dir != "" {
			add(filepath.Join(dir, "bin"))
		} else if dir := os.Getenv("ProgramData"); dir != "" {
			add(filepath.Join(dir, "chocolatey", "bin"))
		}

	default:
		add("/usr/local/bin")

		if runtime.GOOS == "darwin" {
			add("/opt/homebrew/bin")
			add("/opt/local/bin")
		} else {
			add("/home/linuxbrew/.linuxbrew/bin")
			add("/snap/bin")
			add("/var/lib/snapd/snap/bin")
			if home != "" {
				add(filepath.Join(home, ".linuxbrew", "bin"))
			}
		}

		if home != "" {
			add(filepath.Join(home, ".nix-profile", "bin"))
		}
		add("/nix/var/nix/profiles/default/bin")
		add("/run/current-system/sw/bin")
	}

	return dirs
}
