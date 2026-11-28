package analysis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"ingit.dev/redjax/go-gitintel/internal/services/runs"
	"ingit.dev/redjax/go-gitintel/internal/services/tools"
	"ingit.dev/redjax/go-gitintel/internal/services/workspace"
)

const (
	TrivyFormatTable = "table"
	TrivyFormatJSON  = "json"
	TrivyFormatSARIF = "sarif"

	// trivyFindingsExitCode is the exit code trivy is asked to use when it
	// finds something. Trivy exits 1 for real errors, so findings need a
	// different code to be told apart.
	trivyFindingsExitCode = 10
)

var errTrivyFindings = errors.New("trivy reported findings")

var (
	// trivyFormats are the report formats gitintel accepts. The first is the default.
	trivyFormats = []string{
		TrivyFormatTable,
		TrivyFormatJSON,
		TrivyFormatSARIF,
		"cyclonedx",
		"spdx",
		"spdx-json",
		"github",
	}

	defaultTrivyScanners = []string{"vuln", "secret", "misconfig"}

	validTrivyScanners = map[string]bool{
		"vuln": true, "secret": true, "misconfig": true, "license": true,
	}

	validTrivySeverities = map[string]bool{
		"UNKNOWN": true, "LOW": true, "MEDIUM": true, "HIGH": true, "CRITICAL": true,
	}

	validTrivyIgnoreStatuses = map[string]bool{
		"unknown": true, "not_affected": true, "affected": true, "fixed": true,
		"under_investigation": true, "will_not_fix": true, "fix_deferred": true,
		"end_of_life": true,
	}
)

type TrivyOptions struct {
	WorkspaceRoot string
	Repository    string
	Ref           string

	// Executable is tools.trivy.path. It overrides everything else.
	Executable string

	// Format is one of trivyFormats: table, json, sarif, cyclonedx, spdx,
	// spdx-json, or github. Empty means table.
	Format string

	// Output is a file the report is written to instead of Stdout. A relative
	// path is resolved against the caller's working directory. The file is
	// replaced only when trivy succeeds or reports findings.
	Output string

	// Scanners are trivy scanners to run. Empty means vuln, secret, misconfig.
	Scanners []string

	// Severity limits what is reported. Empty means every severity.
	Severity []string

	// FailOnFindings makes RunTrivy return an error when trivy reports
	// findings. The report is still written.
	FailOnFindings bool

	// IgnoreUnfixed hides vulnerabilities that have no fix yet.
	IgnoreUnfixed bool

	// IncludeDevDeps reports development dependencies where trivy supports it.
	IncludeDevDeps bool

	// IgnoreStatus hides vulnerabilities with these statuses, for example
	// will_not_fix or end_of_life.
	IgnoreStatus []string

	// SkipDirs and SkipFiles are glob patterns trivy should not scan.
	SkipDirs  []string
	SkipFiles []string

	// Offline stops trivy from updating its vulnerability database and checks.
	// It fails if they are not already cached.
	Offline bool

	// Timeout is passed to trivy. Zero keeps trivy's own default.
	Timeout time.Duration

	// ConfigFile is a trivy config file chosen by the caller. A relative path
	// is resolved against the caller's working directory.
	ConfigFile string

	// IgnoreFile is a trivy ignore file (.trivyignore or .trivyignore.yaml)
	// chosen by the caller. It overrides the repository's own.
	IgnoreFile string

	// SecretConfig is a trivy secret-scanning config chosen by the caller.
	// It overrides the repository's own trivy-secret.yaml.
	SecretConfig string

	// UseRepoConfig lets trivy load trivy.yaml, .trivyignore, and
	// trivy-secret.yaml from the scanned repository. Off by default, because
	// a scanned repository could use them to hide its own findings.
	UseRepoConfig bool

	Stdout io.Writer
	Stderr io.Writer

	Version     string // tools.trivy.version; empty means the latest release
	ToolsDir    string // tools.dir
	AutoInstall bool   // tools.auto_install

	// RunsDir is where run manifests are written. Empty disables recording.
	RunsDir string
}

type TrivyResult struct {
	WorkspacePath string
	Commit        string
	Findings      bool
	Duration      time.Duration

	ToolPath    string
	ToolVersion string
}

// RunTrivy scans a repository and records a run manifest.
func RunTrivy(ctx context.Context, options TrivyOptions) (TrivyResult, error) {
	// Record the effective format. An invalid value is reported by runTrivy.
	if normalized, err := normalizeTrivyOptions(options); err == nil {
		options = normalized
	}

	started := time.Now()
	result, err := runTrivy(ctx, options)

	// Findings are an outcome of the run, not a failure.
	findings := errors.Is(err, errTrivyFindings)
	runErr := err
	if findings {
		runErr = nil
	}

	recordRun(options.RunsDir, started, runs.Manifest{
		Tool:        "trivy",
		ToolVersion: result.ToolVersion,
		ToolPath:    result.ToolPath,
		Mode:        "tree",
		Format:      options.Format,
		Repository:  options.Repository,
		Ref:         options.Ref,
		Commit:      result.Commit,
		Workspace:   result.WorkspacePath,
	}, findings, runErr)

	return result, err
}

// runTrivy prepares a checkout and keeps its workspace lock held until trivy exits.
func runTrivy(ctx context.Context, options TrivyOptions) (TrivyResult, error) {
	if err := ctx.Err(); err != nil {
		return TrivyResult{}, err
	}

	options, err := normalizeTrivyOptions(options)
	if err != nil {
		return TrivyResult{}, err
	}

	if err := options.validate(); err != nil {
		return TrivyResult{}, err
	}

	// Trivy runs with the checkout as its working directory, so caller-supplied
	// files must be absolute. Check them before any clone or install.
	for _, file := range []struct {
		kind string
		path *string
	}{
		{"config file", &options.ConfigFile},
		{"ignore file", &options.IgnoreFile},
		{"secret config", &options.SecretConfig},
	} {
		if *file.path == "" {
			continue
		}

		resolved, err := resolveTrivyFile(file.kind, *file.path)
		if err != nil {
			return TrivyResult{}, err
		}
		*file.path = resolved
	}

	if options.Output != "" {
		resolved, err := resolveTrivyOutput(options.Output)
		if err != nil {
			return TrivyResult{}, err
		}
		options.Output = resolved
	}

	// Resolve before changing the subprocess working directory, so relative
	// paths refer to the caller's directory.
	executable, err := tools.Resolve(ctx, tools.Request{
		Spec:        tools.Trivy,
		Executable:  options.Executable,
		Version:     options.Version,
		Dir:         options.ToolsDir,
		AutoInstall: options.AutoInstall,
	})
	if err != nil {
		return TrivyResult{}, err
	}

	toolVersion := tools.VersionOf(ctx, "trivy", executable)

	// Covers a blocked build found on PATH or set with tools.trivy.path.
	if err := tools.CheckAllowed("trivy", toolVersion); err != nil {
		return TrivyResult{}, err
	}

	var result TrivyResult

	err = withCheckout(ctx, checkoutRequest{
		WorkspaceRoot: options.WorkspaceRoot,
		Repository:    options.Repository,
		Ref:           options.Ref,
	}, func(checkout *workspace.Checkout) error {
		slog.Info(
			"running trivy",
			"workspace", checkout.Path,
			"commit", checkout.Commit,
			"format", options.Format,
			"scanners", strings.Join(options.Scanners, ","),
			"severity", strings.Join(options.Severity, ","),
			"repo_config", options.UseRepoConfig,
			"output", options.Output,
			"fail_on_findings", options.FailOnFindings,
			"offline", options.Offline,
		)

		started := time.Now()
		findings := false

		execute := func(stdout io.Writer) error {
			code, err := runCommand(
				ctx,
				executable,
				checkout.Path,
				trivyArgs(options, "."),
				stdout,
				options.Stderr,
			)
			if err != nil {
				return fmt.Errorf("execute trivy: %w", err)
			}

			switch {
			case code == 0:
			case options.FailOnFindings && code == trivyFindingsExitCode:
				// The report is complete. Publish it, then report the findings.
				findings = true
			default:
				return fmt.Errorf("trivy exited with status %d", code)
			}

			return nil
		}

		var runErr error
		if options.Output == "" {
			runErr = execute(options.Stdout)
		} else {
			runErr = writeTrivyReport(options.Output, execute)
		}
		if runErr != nil {
			return runErr
		}

		result = TrivyResult{
			WorkspacePath: checkout.Path,
			Commit:        checkout.Commit,
			Findings:      findings,
			Duration:      time.Since(started),
			ToolPath:      executable,
			ToolVersion:   toolVersion,
		}

		if options.Output != "" {
			slog.Info("wrote trivy report", "path", options.Output, "format", options.Format)
		}
		slog.Info(
			"trivy completed",
			"commit", checkout.Commit,
			"duration", result.Duration,
			"findings", findings,
		)

		if findings {
			return errTrivyFindings
		}
		return nil
	})

	return result, err
}

func (o TrivyOptions) validate() error {
	if o.Stdout == nil || o.Stderr == nil {
		return errors.New("trivy output writers are required")
	}

	return nil
}

// normalizeTrivyOptions applies defaults and validates the format, scanners,
// severities, ignore statuses, timeout, and config options. It is safe to
// call more than once.
func normalizeTrivyOptions(opts TrivyOptions) (TrivyOptions, error) {
	if opts.ConfigFile != "" && opts.UseRepoConfig {
		return opts, errors.New("trivy config file and repository config cannot be used together")
	}

	if opts.Timeout < 0 {
		return opts, errors.New("trivy timeout must not be negative")
	}

	if opts.Format == "" {
		opts.Format = TrivyFormatTable
	}
	if !slices.Contains(trivyFormats, opts.Format) {
		return opts, fmt.Errorf(
			"trivy format must be one of: %s", strings.Join(trivyFormats, ", "),
		)
	}

	scanners, err := cleanTrivyList(opts.Scanners, strings.ToLower, validTrivyScanners, "scanner")
	if err != nil {
		return opts, err
	}
	if len(scanners) == 0 {
		scanners = slices.Clone(defaultTrivyScanners)
	}
	opts.Scanners = scanners

	severity, err := cleanTrivyList(opts.Severity, strings.ToUpper, validTrivySeverities, "severity")
	if err != nil {
		return opts, err
	}
	opts.Severity = severity

	statuses, err := cleanTrivyList(
		opts.IgnoreStatus, strings.ToLower, validTrivyIgnoreStatuses, "ignore status",
	)
	if err != nil {
		return opts, err
	}
	opts.IgnoreStatus = statuses

	opts.SkipDirs = cleanTrivyPatterns(opts.SkipDirs)
	opts.SkipFiles = cleanTrivyPatterns(opts.SkipFiles)

	return opts, nil
}

func cleanTrivyList(
	values []string,
	fold func(string) string,
	valid map[string]bool,
	kind string,
) ([]string, error) {
	var out []string
	seen := map[string]bool{}

	for _, raw := range values {
		value := fold(strings.TrimSpace(raw))
		if value == "" {
			continue
		}
		if !valid[value] {
			return nil, fmt.Errorf("unknown trivy %s %q", kind, raw)
		}
		if seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}

	return out, nil
}

// cleanTrivyPatterns trims and de-duplicates glob patterns, keeping their order.
func cleanTrivyPatterns(values []string) []string {
	var out []string
	seen := map[string]bool{}

	for _, raw := range values {
		value := strings.TrimSpace(raw)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}

	return out
}

// resolveTrivyFile makes the path absolute, because trivy runs with the
// checkout as its working directory, and checks that it is a regular file.
func resolveTrivyFile(kind, path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("trivy %s: %w", kind, err)
	}

	info, err := os.Stat(absolute)
	if err != nil {
		return "", fmt.Errorf("trivy %s: %w", kind, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("trivy %s %q is not a regular file", kind, absolute)
	}

	return absolute, nil
}

// resolveTrivyOutput makes the report path absolute. The file may not exist
// yet, but if something is already there it must be a regular file.
func resolveTrivyOutput(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("trivy output: %w", err)
	}

	info, err := os.Stat(absolute)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return absolute, nil
	case err != nil:
		return "", fmt.Errorf("trivy output: %w", err)
	case !info.Mode().IsRegular():
		return "", fmt.Errorf("trivy output %q is not a regular file", absolute)
	}

	return absolute, nil
}

// writeTrivyReport gives run a temporary file in the destination directory and
// moves it into place only if run succeeds. A failed run leaves any existing
// report untouched and no partial file behind.
func writeTrivyReport(path string, run func(io.Writer) error) (err error) {
	dir := filepath.Dir(path)
	if err = os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create report directory: %w", err)
	}

	file, err := os.CreateTemp(dir, ".trivy-report-*")
	if err != nil {
		return fmt.Errorf("create report file: %w", err)
	}

	temp := file.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(temp)
		}
	}()

	if err = run(file); err != nil {
		_ = file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	if err = os.Chmod(temp, 0o644); err != nil {
		return fmt.Errorf("set report permissions: %w", err)
	}
	if err = os.Rename(temp, path); err != nil {
		return fmt.Errorf("publish report: %w", err)
	}

	return nil
}

// trivyArgs builds the arguments for a filesystem scan of target.
//
// Trivy reads trivy.yaml, .trivyignore, and trivy-secret.yaml from its working
// directory, which is the scanned repository. Unless the caller opts in with
// UseRepoConfig, each one is switched off by passing an empty value, so a
// scanned repository cannot hide its own findings. A file chosen by the
// caller always replaces the repository's.
//
// The report is read from trivy's stdout, so --output is never passed.
func trivyArgs(opts TrivyOptions, target string) []string {
	args := []string{"fs", "--no-progress"}

	for _, setting := range []struct {
		flag, value string
	}{
		{"--config", opts.ConfigFile},
		{"--ignorefile", opts.IgnoreFile},
		{"--secret-config", opts.SecretConfig},
	} {
		switch {
		case setting.value != "":
			args = append(args, setting.flag, setting.value)
		case !opts.UseRepoConfig:
			args = append(args, setting.flag+"=")
		}
	}

	args = append(args,
		"--format", opts.Format,
		"--scanners", strings.Join(opts.Scanners, ","),
	)

	if len(opts.Severity) > 0 {
		args = append(args, "--severity", strings.Join(opts.Severity, ","))
	}
	if opts.IgnoreUnfixed {
		args = append(args, "--ignore-unfixed")
	}
	if opts.IncludeDevDeps {
		args = append(args, "--include-dev-deps")
	}
	if len(opts.IgnoreStatus) > 0 {
		args = append(args, "--ignore-status", strings.Join(opts.IgnoreStatus, ","))
	}
	for _, dir := range opts.SkipDirs {
		args = append(args, "--skip-dirs", dir)
	}
	for _, file := range opts.SkipFiles {
		args = append(args, "--skip-files", file)
	}
	if opts.Offline {
		args = append(args, "--skip-db-update", "--skip-check-update")
	}
	if opts.Timeout > 0 {
		args = append(args, "--timeout", opts.Timeout.String())
	}
	if opts.FailOnFindings {
		args = append(args, "--exit-code", fmt.Sprint(trivyFindingsExitCode))
	}

	return append(args, target)
}
