package tools

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Settings are the per-tool values from configuration.
type Settings struct {
	Executable string // tools.<tool>.path
	Version    string // tools.<tool>.version
}

type Manager struct {
	installer *Installer
	settings  map[string]Settings
}

type Status struct {
	Name    string   `json:"name"`
	Source  string   `json:"source"` // configured, system, managed, or none
	Path    string   `json:"path,omitempty"`
	Version string   `json:"version,omitempty"`
	Pinned  string   `json:"pinned_version,omitempty"`
	Managed []string `json:"managed_versions"`
	Latest  string   `json:"latest_version,omitempty"`
	Note    string   `json:"note,omitempty"`
}

type InstallResult struct {
	Name             string
	Version          string
	Path             string
	AlreadyInstalled bool
}

type UpdateResult struct {
	Name     string
	Previous string
	Latest   string
	Updated  bool
	Pruned   []string
	Pinned   string
}

var dottedVersion = regexp.MustCompile(`\d+\.\d+\.\d+`)

// detectVersion runs a tool's version command. It returns "" if the tool
// has none, fails, or prints something unrecognizable.
func detectVersion(ctx context.Context, path string, args []string) string {
	if len(args) == 0 {
		return ""
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	output, err := exec.CommandContext(ctx, path, args...).CombinedOutput()
	if err != nil {
		return ""
	}

	match := dottedVersion.FindString(string(output))
	if match == "" {
		return ""
	}

	// Match the v-prefixed tags used for managed versions.
	return "v" + match
}

// VersionOf runs a known tool's version command. It returns "" if unknown.
func VersionOf(ctx context.Context, name, path string) string {
	build, ok := Lookup(name)
	if !ok {
		return ""
	}
	return detectVersion(ctx, path, build("").VersionArgs)
}

func NewManager(dir string, settings map[string]Settings) (*Manager, error) {
	installer, err := NewInstaller(dir)
	if err != nil {
		return nil, err
	}
	return &Manager{installer: installer, settings: settings}, nil
}

func (m *Manager) builder(name string) (func(string) Spec, error) {
	build, ok := Lookup(name)
	if !ok {
		return nil, fmt.Errorf(
			"unknown tool %q; known tools: %s", name, strings.Join(Names(), ", "),
		)
	}
	return build, nil
}

// List reports which binary each known tool would use, without installing anything.
func (m *Manager) List(ctx context.Context, checkLatest bool) []Status {
	statuses := make([]Status, 0, len(registry))
	for _, name := range Names() {
		statuses = append(statuses, m.status(ctx, name, checkLatest))
	}
	return statuses
}

func (m *Manager) status(ctx context.Context, name string, checkLatest bool) Status {
	build := registry[name]
	settings := m.settings[name]
	base := build("")

	status := Status{Name: name, Source: "none", Pinned: settings.Version}

	if settings.Version != "" {
		if err := ValidateVersion(settings.Version); err != nil {
			status.Note = "tools." + name + ".version is invalid: " + err.Error()
		}
	}

	versions, err := m.installer.InstalledVersions(base)
	if err != nil {
		status.Note = err.Error()
	}
	status.Managed = versions
	if status.Managed == nil {
		status.Managed = []string{}
	}

	switch {
	case settings.Executable != "":
		status.Source = "configured"

		path, err := exec.LookPath(settings.Executable)
		if err != nil {
			status.Note = "configured path was not found"
		} else if absolute, err := filepath.Abs(path); err == nil {
			status.Path = absolute
			status.Version = detectVersion(ctx, absolute, base.VersionArgs)
		}

	default:
		path, found, err := Detect(name)

		switch {
		case err != nil:
			status.Note = err.Error()

		case found:
			status.Source = "system"
			status.Path = path
			status.Version = detectVersion(ctx, path, base.VersionArgs)

		default:
			version := ""
			if settings.Version != "" {
				if slices.Contains(versions, settings.Version) {
					version = settings.Version
				}
			} else if len(versions) > 0 {
				version = versions[len(versions)-1]
			}

			if version != "" {
				status.Source = "managed"
				status.Version = version
				status.Path = m.installer.binaryPath(build(version))
			}
		}
	}

	if checkLatest {
		latest, err := m.installer.LatestVersion(ctx, base)
		if err != nil {
			status.Note = strings.TrimSpace(
				status.Note + " could not check the latest version: " + err.Error(),
			)
		} else {
			status.Latest = latest
		}
	}

	return status
}

// Install downloads a managed copy. An empty version means the configured
// version, or the latest release if none is configured.
func (m *Manager) Install(ctx context.Context, name, version string) (InstallResult, error) {
	build, err := m.builder(name)
	if err != nil {
		return InstallResult{}, err
	}

	if version == "" {
		version = m.settings[name].Version
	}

	if version != "" {
		if err := ValidateVersion(version); err != nil {
			return InstallResult{}, err
		}
	}

	if version == "" {
		version, err = m.installer.LatestVersion(ctx, build(""))
		if err != nil {
			return InstallResult{}, fmt.Errorf("determine latest %s version: %w", name, err)
		}
	}

	spec := build(version)

	_, existed, err := m.installer.Installed(spec)
	if err != nil {
		return InstallResult{}, err
	}

	path, err := m.installer.Ensure(ctx, spec)
	if err != nil {
		return InstallResult{}, err
	}

	return InstallResult{
		Name:             name,
		Version:          version,
		Path:             path,
		AlreadyInstalled: existed,
	}, nil
}

// Update installs the latest release. With no names, it covers only tools
// that already have a managed install. Failures for one tool do not stop the rest.
func (m *Manager) Update(ctx context.Context, names []string, prune bool) ([]UpdateResult, error) {
	if len(names) == 0 {
		for _, name := range Names() {
			versions, err := m.installer.InstalledVersions(registry[name](""))
			if err == nil && len(versions) > 0 {
				names = append(names, name)
			}
		}
	}

	var results []UpdateResult
	var errs []error

	for _, name := range names {
		result, err := m.updateOne(ctx, name, prune)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			continue
		}
		results = append(results, result)
	}

	return results, errors.Join(errs...)
}

func (m *Manager) updateOne(ctx context.Context, name string, prune bool) (UpdateResult, error) {
	build, err := m.builder(name)
	if err != nil {
		return UpdateResult{}, err
	}

	base := build("")

	versions, err := m.installer.InstalledVersions(base)
	if err != nil {
		return UpdateResult{}, err
	}

	result := UpdateResult{Name: name, Pinned: m.settings[name].Version}
	if len(versions) > 0 {
		result.Previous = versions[len(versions)-1]
	}

	latest, err := m.installer.LatestVersion(ctx, base)
	if err != nil {
		return result, fmt.Errorf("determine latest version: %w", err)
	}
	result.Latest = latest

	if !slices.Contains(versions, latest) {
		if _, err := m.installer.Ensure(ctx, build(latest)); err != nil {
			return result, err
		}
		result.Updated = true
		versions = append(versions, latest)
	}

	if prune {
		pinned := m.settings[name].Version

		for _, version := range versions {
			// Never remove the latest release or anything newer.
			if compareVersions(version, latest) >= 0 {
				continue
			}

			// The configured pin is what actually runs; keep it.
			if version == pinned {
				continue
			}

			if err := m.installer.Uninstall(ctx, build(version)); err != nil {
				return result, fmt.Errorf("prune %s: %w", version, err)
			}
			result.Pruned = append(result.Pruned, version)
		}
	}

	return result, nil
}

// Uninstall removes one managed version, or all of them if version is empty.
func (m *Manager) Uninstall(ctx context.Context, name, version string) ([]string, error) {
	build, err := m.builder(name)
	if err != nil {
		return nil, err
	}

	versions, err := m.installer.InstalledVersions(build(""))
	if err != nil {
		return nil, err
	}

	if version != "" {
		if err := ValidateVersion(version); err != nil {
			return nil, err
		}
		if !slices.Contains(versions, version) {
			return nil, fmt.Errorf(
				"%s %s is not installed in the managed tools directory", name, version,
			)
		}
		versions = []string{version}
	}

	if len(versions) == 0 {
		return nil, fmt.Errorf("no managed versions of %s are installed", name)
	}

	var removed []string
	for _, v := range versions {
		if err := m.installer.Uninstall(ctx, build(v)); err != nil {
			return removed, err
		}
		removed = append(removed, v)
	}

	return removed, nil
}
