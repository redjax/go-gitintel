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
	GitSizerFormatTable = "table"
	GitSizerFormatJSON  = "json"
)

type GitSizerOptions struct {
	WorkspaceRoot string
	Repository    string
	Ref           string

	Executable  string // tools.git_sizer.path
	Version     string // tools.git_sizer.version
	ToolsDir    string // tools.dir
	AutoInstall bool   // tools.auto_install

	// Format is table or json. JSON always includes every statistic.
	Format string

	// ReportPath writes the output to a file instead of Stdout.
	ReportPath string

	// Verbose includes every statistic in table output.
	Verbose bool

	// RunsDir is where run manifests are written. Empty disables recording.
	RunsDir string

	Stdout io.Writer
	Stderr io.Writer
}

type GitSizerResult struct {
	WorkspacePath string
	Commit        string
	Commits       int // Commits reachable from HEAD.
	Duration      time.Duration

	ToolPath    string
	ToolVersion string
}

// RunGitSizer measures a repository and records a run manifest.
func RunGitSizer(ctx context.Context, options GitSizerOptions) (GitSizerResult, error) {
	started := time.Now()
	result, err := runGitSizer(ctx, options)

	report := ""
	if options.ReportPath != "" {
		if absolute, absErr := filepath.Abs(options.ReportPath); absErr == nil {
			report = absolute
		}
	}

	recordRun(options.RunsDir, started, runs.Manifest{
		Tool:         "git-sizer",
		ToolVersion:  result.ToolVersion,
		ToolPath:     result.ToolPath,
		Mode:         "history",
		Format:       options.Format,
		Repository:   options.Repository,
		Ref:          options.Ref,
		Commit:       result.Commit,
		HistoryCount: result.Commits,
		Workspace:    result.WorkspacePath,
		Report:       report,
	}, false, err)

	return result, err
}

func runGitSizer(ctx context.Context, options GitSizerOptions) (GitSizerResult, error) {
	if err := ctx.Err(); err != nil {
		return GitSizerResult{}, err
	}

	if err := options.validate(); err != nil {
		return GitSizerResult{}, err
	}

	// The tool runs inside the checkout, so make the report path absolute
	// against the caller's directory.
	reportPath := ""
	if options.ReportPath != "" {
		absolute, err := filepath.Abs(options.ReportPath)
		if err != nil {
			return GitSizerResult{}, fmt.Errorf("resolve report path: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(absolute), 0o700); err != nil {
			return GitSizerResult{}, fmt.Errorf("create report directory: %w", err)
		}
		reportPath = absolute
	}

	executable, err := tools.Resolve(ctx, tools.Request{
		Spec:        tools.GitSizer,
		Executable:  options.Executable,
		Version:     options.Version,
		Dir:         options.ToolsDir,
		AutoInstall: options.AutoInstall,
	})
	if err != nil {
		return GitSizerResult{}, err
	}

	toolVersion := tools.VersionOf(ctx, "git-sizer", executable)

	output := options.Stdout
	var report *os.File
	if reportPath != "" {
		report, err = os.OpenFile(reportPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		if err != nil {
			return GitSizerResult{}, fmt.Errorf("create report: %w", err)
		}
		output = report
	}

	var result GitSizerResult

	err = withCheckout(ctx, checkoutRequest{
		WorkspaceRoot: options.WorkspaceRoot,
		Repository:    options.Repository,
		Ref:           options.Ref,
	}, func(checkout *workspace.Checkout) error {
		// git-sizer needs a full, non-shallow clone.
		commits, err := ensureFullHistory(ctx, checkout.Path, options.Ref)
		if err != nil {
			return fmt.Errorf("prepare git history: %w", err)
		}

		slog.Info(
			"running git-sizer",
			"workspace", checkout.Path,
			"commit", checkout.Commit,
			"commits", commits,
			"format", options.Format,
		)

		started := time.Now()

		err = withIsolatedRepo(ctx, checkout.Path, checkout.Commit, func(repoDir string) error {
			code, err := runCommand(
				ctx,
				executable,
				repoDir,
				gitSizerArgs(options),
				output,
				options.Stderr,
			)
			if err != nil {
				return fmt.Errorf("execute git-sizer: %w", err)
			}
			if code != 0 {
				return fmt.Errorf("git-sizer exited with status %d", code)
			}
			return nil
		})
		if err != nil {
			return err
		}

		result = GitSizerResult{
			WorkspacePath: checkout.Path,
			Commit:        checkout.Commit,
			Commits:       commits,
			Duration:      time.Since(started),
			ToolPath:      executable,
			ToolVersion:   toolVersion,
		}

		slog.Info("git-sizer completed", "commit", checkout.Commit, "duration", result.Duration)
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

func gitSizerArgs(options GitSizerOptions) []string {
	args := []string{"--no-progress"}

	if options.Format == GitSizerFormatJSON {
		args = append(args, "--json", "--json-version=2", "--verbose")
	} else if options.Verbose {
		args = append(args, "--verbose")
	}

	// No ROOT argument: older releases reject it. The temporary repository
	// has a single reference, so the default scan covers exactly that history.
	return args
}

func (o GitSizerOptions) validate() error {
	switch o.Format {
	case GitSizerFormatTable, GitSizerFormatJSON:
	default:
		return fmt.Errorf(
			"git-sizer format must be %q or %q", GitSizerFormatTable, GitSizerFormatJSON,
		)
	}

	if o.Stdout == nil || o.Stderr == nil {
		return errors.New("git-sizer output writers are required")
	}

	return nil
}
