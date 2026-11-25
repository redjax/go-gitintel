package analysis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"ingit.dev/redjax/go-gitintel/internal/services/tools"
	"ingit.dev/redjax/go-gitintel/internal/services/workspace"
)

const (
	SCCFormatTabular = "tabular"
	SCCFormatJSON    = "json"
)

var errSCCNotFound = errors.New(
	"scc was not found on this machine; set tools.scc.path or enable tools.auto_install",
)

type SCCOptions struct {
	WorkspaceRoot string
	Repository    string
	Ref           string

	// Executable is tools.scc.path. It overrides everything else.
	Executable string

	// Format is SCCFormatTabular or SCCFormatJSON.
	Format string

	Stdout io.Writer
	Stderr io.Writer

	Version     string // tools.scc.version; empty means the latest release
	ToolsDir    string // tools.dir
	AutoInstall bool   // tools.auto_install
}

type SCCResult struct {
	WorkspacePath string
	Commit        string
	Duration      time.Duration
}

// RunSCC prepares a checkout and keeps its workspace lock held until scc exits.
func RunSCC(ctx context.Context, options SCCOptions) (result SCCResult, err error) {
	if err := ctx.Err(); err != nil {
		return SCCResult{}, err
	}

	if err := options.validate(); err != nil {
		return SCCResult{}, err
	}

	// Resolve the executable before changing the subprocess working
	// directory, so relative paths refer to the caller's directory.
	executable, err := resolveSCC(ctx, options)
	if err != nil {
		return SCCResult{}, err
	}

	workspaces, err := workspace.New(options.WorkspaceRoot)
	if err != nil {
		return SCCResult{}, err
	}

	checkout, err := workspaces.Prepare(ctx, options.Repository, options.Ref)
	if err != nil {
		return SCCResult{}, fmt.Errorf("prepare workspace for scc: %w", err)
	}

	defer func() {
		if closeErr := checkout.Close(); closeErr != nil {
			err = errors.Join(
				err,
				fmt.Errorf("release workspace after scc: %w", closeErr),
			)
		}
	}()

	slog.Info(
		"running scc",
		"workspace", checkout.Path,
		"commit", checkout.Commit,
		"format", options.Format,
	)

	command := exec.CommandContext(
		ctx,
		executable,
		"--format", options.Format,
		".",
	)
	command.Dir = checkout.Path
	command.Stdout = options.Stdout
	command.Stderr = options.Stderr
	command.WaitDelay = 5 * time.Second

	started := time.Now()

	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return SCCResult{}, ctx.Err()
		}

		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return SCCResult{}, fmt.Errorf(
				"scc exited with status %d",
				exitErr.ExitCode(),
			)
		}

		return SCCResult{}, fmt.Errorf("execute scc: %w", err)
	}

	duration := time.Since(started)

	slog.Info(
		"scc completed",
		"commit", checkout.Commit,
		"duration", duration,
	)

	return SCCResult{
		WorkspacePath: checkout.Path,
		Commit:        checkout.Commit,
		Duration:      duration,
	}, nil
}

func (o SCCOptions) validate() error {
	switch o.Format {
	case SCCFormatTabular, SCCFormatJSON:
	default:
		return fmt.Errorf(
			"scc format must be %q or %q",
			SCCFormatTabular,
			SCCFormatJSON,
		)
	}

	if o.Stdout == nil || o.Stderr == nil {
		return errors.New("scc output writers are required")
	}

	return nil
}

// resolveSCC picks an executable in this order:
//  1. tools.scc.path
//  2. an scc already installed on the machine
//  3. the app-managed copy, downloaded if allowed
func resolveSCC(ctx context.Context, options SCCOptions) (string, error) {
	if options.Executable != "" {
		path, err := exec.LookPath(options.Executable)
		if err != nil {
			return "", fmt.Errorf(
				"locate configured scc %q: %w", options.Executable, err,
			)
		}

		path, err = filepath.Abs(path)
		if err == nil {
			slog.Info("using configured scc", "path", path)
		}
		return path, err
	}

	path, found, err := detectSCC()
	if err != nil {
		return "", err
	}
	if found {
		slog.Info("using installed scc", "path", path)
		return path, nil
	}

	return resolveManagedSCC(ctx, options)
}

func resolveManagedSCC(ctx context.Context, options SCCOptions) (string, error) {
	installer, err := tools.NewInstaller(options.ToolsDir)
	if err != nil {
		return "", err
	}

	spec := tools.SCC(options.Version)

	// No pinned version: use the latest release.
	if options.Version == "" {
		if !options.AutoInstall {
			// Without permission to download, use what is already here.
			_, path, ok, err := installer.NewestInstalled(spec)
			if err != nil {
				return "", err
			}
			if ok {
				slog.Info("using managed scc", "path", path)
				return path, nil
			}
			return "", errSCCNotFound
		}

		latest, err := installer.LatestVersion(ctx, spec)
		if err != nil {
			// Offline or rate limited: fall back to the newest local copy.
			version, path, ok, installedErr := installer.NewestInstalled(spec)
			if installedErr == nil && ok {
				slog.Warn(
					"could not check for the latest scc; using newest managed copy",
					"version", version,
					"error", err,
				)
				return path, nil
			}
			return "", fmt.Errorf("determine latest scc version: %w", err)
		}

		spec = tools.SCC(latest)
	}

	if path, ok, err := installer.Installed(spec); err != nil {
		return "", err
	} else if ok {
		slog.Info("using managed scc", "path", path, "version", spec.Version)
		return path, nil
	}

	if !options.AutoInstall {
		return "", errSCCNotFound
	}

	path, err := installer.Ensure(ctx, spec)
	if err != nil {
		return "", fmt.Errorf(
			"install scc %s: %w; set tools.scc.path to use an existing scc",
			spec.Version, err,
		)
	}

	slog.Info("using managed scc", "path", path, "version", spec.Version)
	return path, nil
}

// detectSCC looks for an scc that is already installed on the machine.
func detectSCC() (path string, found bool, err error) {
	path, err = exec.LookPath("scc")
	switch {
	case err == nil:
		path, err = filepath.Abs(path)
		return path, err == nil, err
	case !errors.Is(err, exec.ErrNotFound):
		// Includes exec.ErrDot: refuse relative PATH entries.
		return "", false, fmt.Errorf("search PATH for scc: %w", err)
	}

	for _, dir := range sccCandidateDirs() {
		candidate, err := exec.LookPath(filepath.Join(dir, "scc"))
		if err != nil {
			continue
		}

		candidate, err = filepath.Abs(candidate)
		return candidate, err == nil, err
	}

	return "", false, nil
}

func sccCandidateDirs() []string {
	var dirs []string
	seen := map[string]bool{}

	// Only absolute, unique directories are kept. This drops entries built
	// from an unset HOME or environment variable, such as ".local/bin".
	add := func(dir string) {
		dir = filepath.Clean(dir)
		if !filepath.IsAbs(dir) || seen[dir] {
			return
		}
		seen[dir] = true
		dirs = append(dirs, dir)
	}

	home, _ := os.UserHomeDir()

	// Go installs.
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

		// Nix, on Linux and macOS.
		if home != "" {
			add(filepath.Join(home, ".nix-profile", "bin"))
		}
		add("/nix/var/nix/profiles/default/bin")
		add("/run/current-system/sw/bin")
	}

	return dirs
}
