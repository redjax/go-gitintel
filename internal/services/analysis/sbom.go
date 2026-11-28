package analysis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"ingit.dev/redjax/go-gitintel/internal/services/runs"
	"ingit.dev/redjax/go-gitintel/internal/services/tools"
	"ingit.dev/redjax/go-gitintel/internal/services/workspace"
)

const (
	SBOMFormatCycloneDX = "cyclonedx"
	SBOMFormatSPDX      = "spdx"
	SBOMFormatSyftJSON  = "syft-json"
)

type SBOMOptions struct {
	WorkspaceRoot string
	Repository    string
	Ref           string

	Executable  string // tools.syft.path
	Version     string // tools.syft.version
	ToolsDir    string // tools.dir
	AutoInstall bool   // tools.auto_install

	// Format is cyclonedx, spdx, or syft-json.
	Format string

	// ReportPath writes the SBOM to a file instead of Stdout.
	ReportPath string

	// RunsDir is where run manifests are written. Empty disables recording.
	RunsDir string

	Stdout io.Writer
	Stderr io.Writer
}

type SBOMResult struct {
	WorkspacePath string
	Commit        string
	Duration      time.Duration

	ToolPath    string
	ToolVersion string
}

// RunSBOM generates an SBOM for a repository and records a run manifest.
func RunSBOM(ctx context.Context, options SBOMOptions) (SBOMResult, error) {
	started := time.Now()
	result, err := runSBOM(ctx, options)

	report := ""
	if options.ReportPath != "" {
		if absolute, absErr := filepath.Abs(options.ReportPath); absErr == nil {
			report = absolute
		}
	}

	recordRun(options.RunsDir, started, runs.Manifest{
		Tool:        "syft",
		ToolVersion: result.ToolVersion,
		ToolPath:    result.ToolPath,
		Mode:        "tree",
		Format:      options.Format,
		Repository:  options.Repository,
		Ref:         options.Ref,
		Commit:      result.Commit,
		Workspace:   result.WorkspacePath,
		Report:      report,
	}, false, err)

	return result, err
}

func runSBOM(ctx context.Context, options SBOMOptions) (SBOMResult, error) {
	if err := ctx.Err(); err != nil {
		return SBOMResult{}, err
	}

	if err := options.validate(); err != nil {
		return SBOMResult{}, err
	}

	// Syft runs inside the checkout, so make the report path absolute
	// against the caller's directory.
	reportPath := ""
	if options.ReportPath != "" {
		absolute, err := filepath.Abs(options.ReportPath)
		if err != nil {
			return SBOMResult{}, fmt.Errorf("resolve report path: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(absolute), 0o700); err != nil {
			return SBOMResult{}, fmt.Errorf("create report directory: %w", err)
		}
		reportPath = absolute
	}

	executable, err := tools.Resolve(ctx, tools.Request{
		Spec:        tools.Syft,
		Executable:  options.Executable,
		Version:     options.Version,
		Dir:         options.ToolsDir,
		AutoInstall: options.AutoInstall,
	})
	if err != nil {
		return SBOMResult{}, err
	}

	toolVersion := tools.VersionOf(ctx, "syft", executable)

	var result SBOMResult

	err = withCheckout(ctx, checkoutRequest{
		WorkspaceRoot: options.WorkspaceRoot,
		Repository:    options.Repository,
		Ref:           options.Ref,
	}, func(checkout *workspace.Checkout) error {
		slog.Info(
			"generating sbom",
			"workspace", checkout.Path,
			"commit", checkout.Commit,
			"format", options.Format,
		)

		started := time.Now()
		args := sbomArgs(options, checkout.Commit)

		run := func(output io.Writer) error {
			code, err := runCommand(ctx, executable, checkout.Path, args, output, options.Stderr)
			if err != nil {
				return fmt.Errorf("execute syft: %w", err)
			}
			if code != 0 {
				return fmt.Errorf("syft exited with status %d", code)
			}
			return nil
		}

		var runErr error
		if reportPath == "" {
			runErr = run(options.Stdout)
		} else {
			// Written to a temporary file and renamed, so a failed run
			// leaves no partial SBOM. The helper works for any report.
			runErr = writeTrivyReport(reportPath, run)
		}
		if runErr != nil {
			return runErr
		}

		result = SBOMResult{
			WorkspacePath: checkout.Path,
			Commit:        checkout.Commit,
			Duration:      time.Since(started),
			ToolPath:      executable,
			ToolVersion:   toolVersion,
		}

		slog.Info("sbom generated", "commit", checkout.Commit, "duration", result.Duration)
		return nil
	})

	return result, err
}

func sbomArgs(options SBOMOptions, commit string) []string {
	return []string{
		"scan",
		"--quiet",
		"--output", syftFormat(options.Format),
		"--source-name", sourceName(options.Repository),
		"--source-version", commit,
		"dir:.",
	}
}

func syftFormat(format string) string {
	switch format {
	case SBOMFormatSPDX:
		return "spdx-json"
	case SBOMFormatSyftJSON:
		return "syft-json"
	default:
		return "cyclonedx-json"
	}
}

// sourceName is the repository as recorded in the SBOM. Credentials in the
// URL must not end up in a document that gets shared.
func sourceName(repository string) string {
	parsed, err := url.Parse(repository)
	if err != nil || parsed.User == nil {
		return repository
	}

	parsed.User = nil
	return parsed.String()
}

func (o SBOMOptions) validate() error {
	switch o.Format {
	case SBOMFormatCycloneDX, SBOMFormatSPDX, SBOMFormatSyftJSON:
	default:
		return fmt.Errorf(
			"sbom format must be %q, %q, or %q",
			SBOMFormatCycloneDX, SBOMFormatSPDX, SBOMFormatSyftJSON,
		)
	}

	if o.Stdout == nil || o.Stderr == nil {
		return errors.New("sbom output writers are required")
	}

	return nil
}
