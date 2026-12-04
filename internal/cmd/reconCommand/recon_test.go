package reconcmd

import (
	"slices"
	"strings"
	"testing"

	"ingit.dev/redjax/go-gitintel/internal/services/analysis"
)

func TestGroupsOnlyNameKnownTools(t *testing.T) {
	for name, tools := range groups {
		for _, tool := range tools {
			if !slices.Contains(analysis.ReconToolNames, tool) {
				t.Errorf("group %q names unknown tool %q", name, tool)
			}
		}
	}
}

func TestSelectTools(t *testing.T) {
	all, err := selectTools("", nil, true)
	if err != nil || !slices.Equal(all, analysis.ReconToolNames) {
		t.Errorf("all = %v, %v", all, err)
	}

	// Changing the result must not change the shared list.
	all[0] = "changed"
	if analysis.ReconToolNames[0] == "changed" {
		t.Error("selectTools returned the shared tool list")
	}

	got, err := selectTools("compliance", nil, false)
	if err != nil || !slices.Equal(got, []string{"grant"}) {
		t.Errorf("compliance = %v, %v", got, err)
	}

	if _, err := selectTools("nope", nil, false); err == nil {
		t.Error("expected an unknown group to be rejected")
	}

	named, err := selectTools("", []string{"scc", "trivy"}, false)
	if err != nil || !slices.Equal(named, []string{"scc", "trivy"}) {
		t.Errorf("names = %v, %v", named, err)
	}
}

func TestHelpTextHasNoMarkdownLinks(t *testing.T) {
	command := NewCommand()

	for _, text := range []string{command.Example, command.Long, command.Short} {
		if strings.Contains(text, "](") {
			t.Errorf("help text contains Markdown link syntax:\n%s", text)
		}
	}
}
