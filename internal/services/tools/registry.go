package tools

import "sort"

var registry = map[string]func(version string) Spec{
	"scc":         SCC,
	"gitleaks":    Gitleaks,
	"git-sizer":   GitSizer,
	"osv-scanner": OSVScanner,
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
