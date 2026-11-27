package analysis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"ingit.dev/redjax/go-gitintel/internal/services/runs"
	"ingit.dev/redjax/go-gitintel/internal/services/tools"
	"ingit.dev/redjax/go-gitintel/internal/services/workspace"
)

const (
	GitleaksFormatText  = "text"
	GitleaksFormatJSON  = "json"
	GitleaksFormatSARIF = "sarif"
	GitleaksFormatCSV   = "csv"
	GitleaksFormatJUnit = "junit"

	// A distinct exit code separates "found secrets" from "the scan failed",
	// since gitleaks uses 1 for both by default.
	gitleaksFindingsExitCode = 2
)

type GitleaksOptions struct {
	WorkspaceRoot string
	Repository    string
	Ref           string

	Executable  string // tools.gitleaks.path
	Version     string // tools.gitleaks.version
	ToolsDir    string // tools.dir
	AutoInstall bool   // tools.auto_install

	// Format is text, or a report format written to ReportPath.
	Format     string
	ReportPath string
	Redact     bool

	// History scans every reachable commit with `gitleaks git` instead of
	// the checked-out files with `gitleaks dir`. It downloads full history.
	History bool

	// RunsDir is where run manifests are written. Empty disables recording.
	RunsDir string

	Stdout io.Writer
	Stderr io.Writer
}

type GitleaksResult struct {
	WorkspacePath string
	Commit        string
	Findings      bool
	Duration      time.Duration

	History bool
	Commits int // Commits reachable from HEAD; zero unless History is set.

	ToolPath    string
	ToolVersion string
}

// RunGitleaks scans a repository and records a run manifest.
func RunGitleaks(ctx context.Context, options GitleaksOptions) (GitleaksResult, error) {
	started := time.Now()
	result, err := runGitleaks(ctx, options)

	mode := "tree"
	if options.History {
		mode = "history"
	}

	report := ""
	if options.ReportPath != "" {
		if absolute, absErr := filepath.Abs(options.ReportPath); absErr == nil {
			report = absolute
		}
	}

	recordRun(options.RunsDir, started, runs.Manifest{
		Tool:         "gitleaks",
		ToolVersion:  result.ToolVersion,
		ToolPath:     result.ToolPath,
		Mode:         mode,
		Format:       options.Format,
		Repository:   options.Repository,
		Ref:          options.Ref,
		Commit:       result.Commit,
		HistoryCount: result.Commits,
		Workspace:    result.WorkspacePath,
		Report:       report,
	}, result.Findings, err)

	return result, err
}

func runGitleaks(ctx context.Context, options GitleaksOptions) (GitleaksResult, error) {
	if err := ctx.Err(); err != nil {
		return GitleaksResult{}, err
	}

	if err := options.validate(); err != nil {
		return GitleaksResult{}, err
	}

	// Gitleaks runs inside the checkout, so a relative report path would
	// land inside it. Make the path absolute against the caller's directory.
	reportPath := ""
	if options.Format != GitleaksFormatText {
		absolute, err := filepath.Abs(options.ReportPath)
		if err != nil {
			return GitleaksResult{}, fmt.Errorf("resolve report path: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(absolute), 0o700); err != nil {
			return GitleaksResult{}, fmt.Errorf("create report directory: %w", err)
		}
		reportPath = absolute
	}

	executable, err := tools.Resolve(ctx, tools.Request{
		Spec:        tools.Gitleaks,
		Executable:  options.Executable,
		Version:     options.Version,
		Dir:         options.ToolsDir,
		AutoInstall: options.AutoInstall,
	})
	if err != nil {
		return GitleaksResult{}, err
	}

	toolVersion := tools.VersionOf(ctx, "gitleaks", executable)

	var result GitleaksResult

	err = withCheckout(ctx, checkoutRequest{
		WorkspaceRoot: options.WorkspaceRoot,
		Repository:    options.Repository,
		Ref:           options.Ref,
	}, func(checkout *workspace.Checkout) error {
		slog.Info(
			"running gitleaks",
			"workspace", checkout.Path,
			"commit", checkout.Commit,
			"format", options.Format,
		)

		commits := 0
		if options.History {
			var historyErr error
			commits, historyErr = ensureFullHistory(ctx, checkout.Path, options.Ref)
			if historyErr != nil {
				return fmt.Errorf("prepare git history: %w", historyErr)
			}

			slog.Info("scanning git history", "commits", commits)
		}

		started := time.Now()

		code, err := runCommand(
			ctx,
			executable,
			checkout.Path,
			gitleaksArgs(options, reportPath),
			options.Stdout,
			options.Stderr,
		)
		if err != nil {
			return fmt.Errorf("execute gitleaks: %w", err)
		}

		result = GitleaksResult{
			WorkspacePath: checkout.Path,
			Commit:        checkout.Commit,
			Duration:      time.Since(started),
			History:       options.History,
			Commits:       commits,
			ToolPath:      executable,
			ToolVersion:   toolVersion,
		}

		switch code {
		case 0:
		case gitleaksFindingsExitCode:
			result.Findings = true
			slog.Warn("gitleaks reported findings", "commit", checkout.Commit)
		default:
			return fmt.Errorf("gitleaks exited with status %d", code)
		}

		slog.Info(
			"gitleaks completed",
			"commit", checkout.Commit,
			"findings", result.Findings,
			"duration", result.Duration,
		)
		return nil
	})

	return result, err
}

func gitleaksArgs(options GitleaksOptions, reportPath string) []string {
	subcommand := "dir"
	if options.History {
		subcommand = "git"
	}

	args := []string{
		subcommand,
		"--no-banner",
		"--no-color",
		"--exit-code", strconv.Itoa(gitleaksFindingsExitCode),
	}

	if options.Redact {
		args = append(args, "--redact")
	}

	if options.Format == GitleaksFormatText {
		// Without --verbose, findings are not printed to stdout.
		args = append(args, "--verbose")
	} else {
		args = append(args, "--report-format", options.Format, "--report-path", reportPath)
	}

	return append(args, ".")
}

func (o GitleaksOptions) validate() error {
	switch o.Format {
	case GitleaksFormatText:
		if o.ReportPath != "" {
			return errors.New("an output path requires a report format such as json or sarif")
		}
	case GitleaksFormatJSON, GitleaksFormatSARIF, GitleaksFormatCSV, GitleaksFormatJUnit:
		if o.ReportPath == "" {
			return fmt.Errorf("format %q requires an output path", o.Format)
		}
	default:
		return errors.New("gitleaks format must be text, json, sarif, csv, or junit")
	}

	if o.Stdout == nil || o.Stderr == nil {
		return errors.New("gitleaks output writers are required")
	}

	return nil
}
