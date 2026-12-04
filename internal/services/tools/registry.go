package tools

import (
	"fmt"
	"sort"
)

var registry = map[string]func(version string) Spec{
	"scc":         SCC,
	"gitleaks":    Gitleaks,
	"git-sizer":   GitSizer,
	"grant":       Grant,
	"opengrep":    Opengrep,
	"osv-scanner": OSVScanner,
	"trivy":       Trivy,
	"syft":        Syft,
}

// Names returns the known tool names in alphabetical order.
func Names() []string {
	names := make([]string, 0, len(registry))
	for name := range registry {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func Lookup(name string) (func(version string) Spec, bool) {
	build, ok := registry[name]
	return build, ok
}

// CheckAllowed returns an error when version of the named tool is blocked.
// An unknown tool or an empty version is allowed.
func CheckAllowed(name, version string) error {
	build, ok := registry[name]
	if !ok || version == "" {
		return nil
	}

	if reason, blocked := build("").BlockedVersions[version]; blocked {
		return fmt.Errorf("%s %s is blocked: %s", name, version, reason)
	}

	return nil
}
