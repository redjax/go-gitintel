package analysis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"ingit.dev/redjax/go-gitintel/internal/services/runs"
	"ingit.dev/redjax/go-gitintel/internal/services/tools"
	"ingit.dev/redjax/go-gitintel/internal/services/workspace"
)

const (
	OSVFormatTable    = "table"
	OSVFormatJSON     = "json"
	OSVFormatMarkdown = "markdown"
	OSVFormatSARIF    = "sarif"

	osvFindingsExitCode   = 1
	osvNoPackagesExitCode = 128
)

type OSVScannerOptions struct {
	WorkspaceRoot string
	Repository    string
	Ref           string

	Executable  string // tools.osv_scanner.path
	Version     string // tools.osv_scanner.version
	ToolsDir    string // tools.dir
	AutoInstall bool   // tools.auto_install

	// Format is table, json, markdown, or sarif.
	Format string

	// ReportPath writes the output to a file instead of Stdout.
	ReportPath string

	// AllPackages adds every package found to JSON output, not just
	// vulnerable ones.
	AllPackages bool

	// RunsDir is where run manifests are written. Empty disables recording.
	RunsDir string

	Stdout io.Writer
	Stderr io.Writer
}

type OSVScannerResult struct {
	WorkspacePath string
	Commit        string
	Findings      bool
	NoPackages    bool // Exit code 128: nothing it understands was found.
	Duration      time.Duration

	ToolPath    string
	ToolVersion string
}

// RunOSVScanner scans a repository's dependencies and records a run manifest.
func RunOSVScanner(ctx context.Context, options OSVScannerOptions) (OSVScannerResult, error) {
	started := time.Now()
	result, err := runOSVScanner(ctx, options)

	report := ""
	if options.ReportPath != "" {
		if absolute, absErr := filepath.Abs(options.ReportPath); absErr == nil {
			report = absolute
		}
	}

	manifest := runs.Manifest{
		Tool:        "osv-scanner",
		ToolVersion: result.ToolVersion,
		ToolPath:    result.ToolPath,
		Mode:        "tree",
		Format:      options.Format,
		Repository:  options.Repository,
		Ref:         options.Ref,
		Commit:      result.Commit,
		Workspace:   result.WorkspacePath,
		Report:      report,
	}
	if result.NoPackages {
		manifest.Status = runs.StatusNoPackages
	}

	recordRun(options.RunsDir, started, manifest, result.Findings, err)

	return result, err
}

func runOSVScanner(ctx context.Context, options OSVScannerOptions) (OSVScannerResult, error) {
	if err := ctx.Err(); err != nil {
		return OSVScannerResult{}, err
	}

	if err := options.validate(); err != nil {
		return OSVScannerResult{}, err
	}

	// The tool runs inside the checkout, so make the report path absolute
	// against the caller's directory.
	reportPath := ""
	if options.ReportPath != "" {
		absolute, err := filepath.Abs(options.ReportPath)
		if err != nil {
			return OSVScannerResult{}, fmt.Errorf("resolve report path: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(absolute), 0o700); err != nil {
			return OSVScannerResult{}, fmt.Errorf("create report directory: %w", err)
		}
		reportPath = absolute
	}

	executable, err := tools.Resolve(ctx, tools.Request{
		Spec:        tools.OSVScanner,
		Executable:  options.Executable,
		Version:     options.Version,
		Dir:         options.ToolsDir,
		AutoInstall: options.AutoInstall,
	})
	if err != nil {
		return OSVScannerResult{}, err
	}

	toolVersion := tools.VersionOf(ctx, "osv-scanner", executable)

	output := options.Stdout
	var report *os.File
	if reportPath != "" {
		report, err = os.OpenFile(reportPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		if err != nil {
			return OSVScannerResult{}, fmt.Errorf("create report: %w", err)
		}
		output = report
	}

	var result OSVScannerResult

	err = withCheckout(ctx, checkoutRequest{
		WorkspaceRoot: options.WorkspaceRoot,
		Repository:    options.Repository,
		Ref:           options.Ref,
	}, func(checkout *workspace.Checkout) error {
		slog.Info(
			"running osv-scanner",
			"workspace", checkout.Path,
			"commit", checkout.Commit,
			"format", options.Format,
		)

		started := time.Now()

		code, err := runCommand(
			ctx,
			executable,
			checkout.Path,
			osvScannerArgs(options),
			output,
			options.Stderr,
		)
		if err != nil {
			return fmt.Errorf("execute osv-scanner: %w", err)
		}

		result = OSVScannerResult{
			WorkspacePath: checkout.Path,
			Commit:        checkout.Commit,
			Duration:      time.Since(started),
			ToolPath:      executable,
			ToolVersion:   toolVersion,
		}

		switch code {
		case 0:
		case osvFindingsExitCode:
			result.Findings = true
			slog.Warn("osv-scanner reported vulnerabilities", "commit", checkout.Commit)
		case osvNoPackagesExitCode:
			result.NoPackages = true
			slog.Warn("osv-scanner found no supported packages", "commit", checkout.Commit)
		default:
			return fmt.Errorf("osv-scanner exited with status %d", code)
		}

		slog.Info(
			"osv-scanner completed",
			"commit", checkout.Commit,
			"findings", result.Findings,
			"no_packages", result.NoPackages,
			"duration", result.Duration,
		)
		return nil
	})

	if report != nil {
		err = errors.Join(err, report.Close())
		if err != nil {
			// Do not leave a partial report behind.
			_ = os.Remove(reportPath)
		}
	}

	return result, err
}

func osvScannerArgs(options OSVScannerOptions) []string {
	// --no-ignore: the workspace cache lives inside another project, and
	// osv-scanner can apply that project's .gitignore to the checkout.
	args := []string{
		"scan", "source", "--recursive", "--no-ignore",
		"--format", options.Format,
	}

	if options.AllPackages {
		args = append(args, "--all-packages")
	}

	return append(args, ".")
}

func (o OSVScannerOptions) validate() error {
	switch o.Format {
	case OSVFormatTable, OSVFormatJSON, OSVFormatMarkdown, OSVFormatSARIF:
	default:
		return errors.New("osv-scanner format must be table, json, markdown, or sarif")
	}

	if o.AllPackages && o.Format != OSVFormatJSON {
		return errors.New("--all-packages requires --format json")
	}

	if o.Stdout == nil || o.Stderr == nil {
		return errors.New("osv-scanner output writers are required")
	}

	return nil
}
