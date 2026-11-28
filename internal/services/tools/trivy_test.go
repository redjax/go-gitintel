package tools

import (
	"slices"
	"strings"
	"testing"
)

func TestTrivySpecDetails(t *testing.T) {
	spec := Trivy("v0.76.2")

	if !slices.Equal(spec.VersionArgs, []string{"--version"}) {
		t.Errorf("version args = %v", spec.VersionArgs)
	}
	if spec.RawBinary {
		t.Error("trivy is distributed as an archive")
	}
	if reason := spec.BlockedVersions["v0.69.4"]; reason == "" {
		t.Error("v0.69.4 must stay on the blocklist with a reason")
	}
}

func TestTrivyBlockedVersion(t *testing.T) {
	err := validateSpec(Trivy("v0.69.4"))
	if err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("expected a blocked error, got %v", err)
	}

	for _, version := range []string{"v0.69.3", "v0.76.2"} {
		if err := validateSpec(Trivy(version)); err != nil {
			t.Errorf("%s: unexpected error: %v", version, err)
		}
	}
}

func TestOtherToolsHaveNoBlockedVersions(t *testing.T) {
	for _, name := range Names() {
		if name == "trivy" {
			continue
		}

		build, _ := Lookup(name)
		if blocked := build("").BlockedVersions; len(blocked) != 0 {
			t.Errorf("%s unexpectedly blocks %v", name, blocked)
		}
	}
}

func TestCheckAllowed(t *testing.T) {
	if err := CheckAllowed("trivy", "v0.69.4"); err == nil {
		t.Error("v0.69.4 should be blocked")
	}

	for _, test := range []struct{ name, version string }{
		{"trivy", "v0.76.2"},
		{"trivy", ""},
		{"scc", "v0.69.4"},
		{"unknown-tool", "v1.0.0"},
	} {
		if err := CheckAllowed(test.name, test.version); err != nil {
			t.Errorf("%s %s: unexpected error: %v", test.name, test.version, err)
		}
	}
}

func TestBlockedVersionCannotBeInstalledOrListed(t *testing.T) {
	installer, err := NewInstaller(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	if _, ok, err := installer.Installed(Trivy("v0.69.4")); err == nil || ok {
		t.Fatalf("Installed(v0.69.4) = ok=%v err=%v, want a blocked error", ok, err)
	}
}
