package analysis

import (
	"bytes"
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func (e *env) sbomOptions(exe string, stdout, stderr *bytes.Buffer) SBOMOptions {
	return SBOMOptions{
		WorkspaceRoot: e.root,
		Repository:    e.repo.URL(),
		Ref:           "HEAD",
		Executable:    exe,
		Format:        SBOMFormatCycloneDX,
		Stdout:        stdout,
		Stderr:        stderr,
	}
}

func argAfter(args []string, flag string) string {
	if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

func TestRunSBOMPrintsToStdoutByDefault(t *testing.T) {
	e := newEnv(t)
	exe, log := fakeTool{Name: "syft", Stdout: `{"bomFormat":"CycloneDX"}`}.install(t)

	var stdout, stderr bytes.Buffer
	result, err := RunSBOM(context.Background(), e.sbomOptions(exe, &stdout, &stderr))
	if err != nil {
		t.Fatal(err)
	}

	if stdout.String() != `{"bomFormat":"CycloneDX"}` {
		t.Errorf("stdout = %q", stdout.String())
	}

	inv := readInvocation(t, log)
	if !samePath(t, inv.PWD, result.WorkspacePath) {
		t.Errorf("syft ran in %s, want the checkout %s", inv.PWD, result.WorkspacePath)
	}
	if inv.Args[len(inv.Args)-1] != "dir:." {
		t.Errorf("args = %v, want the checkout directory as the source", inv.Args)
	}
	if got := argAfter(inv.Args, "--source-version"); got != e.head() {
		t.Errorf("source version = %q, want %q", got, e.head())
	}
}

func TestRunSBOMMapsFormats(t *testing.T) {
	for format, want := range map[string]string{
		SBOMFormatCycloneDX: "cyclonedx-json",
		SBOMFormatSPDX:      "spdx-json",
		SBOMFormatSyftJSON:  "syft-json",
	} {
		t.Run(format, func(t *testing.T) {
			e := newEnv(t)
			exe, log := fakeTool{Name: "syft"}.install(t)

			var stdout, stderr bytes.Buffer
			options := e.sbomOptions(exe, &stdout, &stderr)
			options.Format = format

			if _, err := RunSBOM(context.Background(), options); err != nil {
				t.Fatal(err)
			}

			if got := argAfter(readInvocation(t, log).Args, "--output"); got != want {
				t.Errorf("--output = %q, want %q", got, want)
			}
		})
	}
}

func TestRunSBOMWritesAReportFile(t *testing.T) {
	e := newEnv(t)
	exe, _ := fakeTool{Name: "syft", Stdout: `{"spdxVersion":"SPDX-2.3"}`}.install(t)

	var stdout, stderr bytes.Buffer
	options := e.sbomOptions(exe, &stdout, &stderr)
	options.ReportPath = filepath.Join(t.TempDir(), "nested", "sbom.json")

	if _, err := RunSBOM(context.Background(), options); err != nil {
		t.Fatal(err)
	}

	if got := readFile(t, options.ReportPath); got != `{"spdxVersion":"SPDX-2.3"}` {
		t.Errorf("report = %q", got)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout should be empty when exporting, got %q", stdout.String())
	}
}

func TestRunSBOMLeavesNoReportWhenSyftFails(t *testing.T) {
	e := newEnv(t)
	exe, _ := fakeTool{Name: "syft", ExitCode: 3, Stdout: "partial"}.install(t)

	var stdout, stderr bytes.Buffer
	options := e.sbomOptions(exe, &stdout, &stderr)
	options.ReportPath = filepath.Join(t.TempDir(), "sbom.json")

	_, err := RunSBOM(context.Background(), options)
	if err == nil || !strings.Contains(err.Error(), "syft exited with status 3") {
		t.Fatalf("err = %v", err)
	}
	if exists(options.ReportPath) {
		t.Error("a failed run must not leave a report behind")
	}
}

func TestRunSBOMRejectsInvalidOptions(t *testing.T) {
	e := newEnv(t)

	var stdout, stderr bytes.Buffer
	options := e.sbomOptions("syft", &stdout, &stderr)
	options.Format = "xml"

	if _, err := RunSBOM(context.Background(), options); err == nil {
		t.Fatal("expected an error for an unknown format")
	}

	options = e.sbomOptions("syft", nil, nil)
	if _, err := RunSBOM(context.Background(), options); err == nil {
		t.Fatal("expected an error for missing writers")
	}

	if exists(e.root) {
		t.Error("invalid options must not create a workspace")
	}
}

func TestSourceNameDropsCredentials(t *testing.T) {
	cases := map[string]string{
		"https://user:secret@example.com/a/b.git": "https://example.com/a/b.git",
		"https://token@example.com/a/b.git":       "https://example.com/a/b.git",
		"https://example.com/a/b.git":             "https://example.com/a/b.git",
		"git@example.com:a/b.git":                 "git@example.com:a/b.git",
	}

	for input, want := range cases {
		if got := sourceName(input); got != want {
			t.Errorf("sourceName(%q) = %q, want %q", input, got, want)
		}
	}
}
