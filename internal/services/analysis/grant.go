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
	GrantFormatTable = "table"
	GrantFormatJSON  = "json"

	// grantViolationsExitCode is what `grant check` exits with for policy
	// violations. It also uses it for errors, so it only counts as findings
	// when a report was written.
	grantViolationsExitCode = 1
)

var errGrantFindings = errors.New("grant reported license policy violations")

// grantFormats are the report formats gitintel accepts. The first is the default.
var grantFormats = []string{GrantFormatTable, GrantFormatJSON}

type GrantOptions struct {
	WorkspaceRoot string
	Repository    string
	Ref           string

	// Executable is tools.grant.path. It overrides everything else.
	Executable string

	// Format is table or json. Empty means table.
	Format string

	// Output is a file the report is written to instead of Stdout. The file
	// is replaced only when grant succeeds or reports violations.
	Output string

	// Policy is a grant config file with the allowed or denied licenses.
	// Empty lists the licenses found without judging them. A relative path is
	// resolved against the caller's working directory.
	Policy string

	// FailOnFindings makes RunGrant return an error when the policy is
	// violated. The report is still written. It has no effect without Policy.
	FailOnFindings bool

	Stdout io.Writer
	Stderr io.Writer

	Version     string // tools.grant.version; empty means the latest release
	ToolsDir    string // tools.dir
	AutoInstall bool   // tools.auto_install

	// RunsDir is where run manifests are written. Empty disables recording.
	RunsDir string
}

type GrantResult struct {
	WorkspacePath string
	Commit        string
	Findings      bool
	Duration      time.Duration

	ToolPath    string
	ToolVersion string
}

// RunGrant scans a repository's licenses and records a run manifest.
func RunGrant(ctx context.Context, options GrantOptions) (GrantResult, error) {
	// Record the effective format. An invalid value is reported by runGrant.
	if normalized, err := normalizeGrantOptions(options); err == nil {
		options = normalized
	}

	started := time.Now()
	result, err := runGrant(ctx, options)

	// Policy violations are an outcome of the run, not a failure.
	runErr := err
	if errors.Is(err, errGrantFindings) {
		runErr = nil
	}

	recordRun(options.RunsDir, started, runs.Manifest{
		Tool:        "grant",
		ToolVersion: result.ToolVersion,
		ToolPath:    result.ToolPath,
		Mode:        "tree",
		Format:      options.Format,
		Repository:  options.Repository,
		Ref:         options.Ref,
		Commit:      result.Commit,
		Workspace:   result.WorkspacePath,
	}, result.Findings, runErr)

	return result, err
}

func runGrant(ctx context.Context, options GrantOptions) (GrantResult, error) {
	if err := ctx.Err(); err != nil {
		return GrantResult{}, err
	}

	options, err := normalizeGrantOptions(options)
	if err != nil {
		return GrantResult{}, err
	}

	if options.Stdout == nil || options.Stderr == nil {
		return GrantResult{}, errors.New("grant output writers are required")
	}

	// Grant runs outside the checkout, so caller-supplied files must be
	// absolute. Check them before any clone or install.
	if options.Policy != "" {
		resolved, err := resolveGrantPolicy(options.Policy)
		if err != nil {
			return GrantResult{}, err
		}
		options.Policy = resolved
	}

	if options.Output != "" {
		resolved, err := resolveGrantOutput(options.Output)
		if err != nil {
			return GrantResult{}, err
		}
		options.Output = resolved
	}

	executable, err := tools.Resolve(ctx, tools.Request{
		Spec:        tools.Grant,
		Executable:  options.Executable,
		Version:     options.Version,
		Dir:         options.ToolsDir,
		AutoInstall: options.AutoInstall,
	})
	if err != nil {
		return GrantResult{}, err
	}

	toolVersion := tools.VersionOf(ctx, "grant", executable)

	// Covers a blocked build found on PATH or set with tools.grant.path.
	if err := tools.CheckAllowed("grant", toolVersion); err != nil {
		return GrantResult{}, err
	}

	var result GrantResult

	err = withCheckout(ctx, checkoutRequest{
		WorkspaceRoot: options.WorkspaceRoot,
		Repository:    options.Repository,
		Ref:           options.Ref,
	}, func(checkout *workspace.Checkout) error {
		slog.Info(
			"running grant",
			"workspace", checkout.Path,
			"commit", checkout.Commit,
			"format", options.Format,
			"policy", options.Policy,
			"output", options.Output,
			"fail_on_findings", options.FailOnFindings,
		)

		if options.Policy == "" {
			slog.Info("no grant policy set; listing licenses without judging them")
		}

		// An empty working directory keeps grant from reading a config file
		// out of the scanned repository.
		scratch, err := os.MkdirTemp("", "gitintel-grant-")
		if err != nil {
			return fmt.Errorf("create grant working directory: %w", err)
		}
		defer func() { _ = os.RemoveAll(scratch) }()

		started := time.Now()
		findings := false

		execute := func(stdout io.Writer) error {
			counter := &grantOutputCounter{w: stdout}

			code, err := runCommand(
				ctx,
				executable,
				scratch,
				grantArgs(options, checkout.Path),
				counter,
				options.Stderr,
			)
			if err != nil {
				return fmt.Errorf("execute grant: %w", err)
			}

			switch {
			case code == 0:
			case options.Policy != "" && code == grantViolationsExitCode && counter.n > 0:
				// A report exists, so this is a violation and not an error.
				findings = true
			default:
				return fmt.Errorf("grant exited with status %d", code)
			}

			return nil
		}

		var runErr error
		if options.Output == "" {
			runErr = execute(options.Stdout)
		} else {
			runErr = writeGrantReport(options.Output, execute)
		}
		if runErr != nil {
			return runErr
		}

		result = GrantResult{
			WorkspacePath: checkout.Path,
			Commit:        checkout.Commit,
			Findings:      findings,
			Duration:      time.Since(started),
			ToolPath:      executable,
			ToolVersion:   toolVersion,
		}

		if options.Output != "" {
			slog.Info("wrote grant report", "path", options.Output, "format", options.Format)
		}
		slog.Info(
			"grant completed",
			"commit", checkout.Commit,
			"duration", result.Duration,
			"findings", findings,
		)

		if findings && options.FailOnFindings {
			return errGrantFindings
		}
		return nil
	})

	return result, err
}

// normalizeGrantOptions applies defaults and validates the format. It is safe
// to call more than once.
func normalizeGrantOptions(opts GrantOptions) (GrantOptions, error) {
	if opts.Format == "" {
		opts.Format = GrantFormatTable
	}
	if !slices.Contains(grantFormats, opts.Format) {
		return opts, fmt.Errorf(
			"grant format must be one of: %s", strings.Join(grantFormats, ", "),
		)
	}

	return opts, nil
}

// grantArgs builds the arguments for a license scan of the directory target.
// Without a policy it lists licenses, because `check` with no policy denies
// every license it finds.
func grantArgs(opts GrantOptions, target string) []string {
	if opts.Policy == "" {
		return []string{"list", "dir:" + target, "-o", opts.Format}
	}

	return []string{"check", "dir:" + target, "-c", opts.Policy, "-o", opts.Format}
}

// grantOutputCounter counts the bytes grant writes to its report.
type grantOutputCounter struct {
	w io.Writer
	n int64
}

func (c *grantOutputCounter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func resolveGrantPolicy(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("grant policy: %w", err)
	}

	info, err := os.Stat(absolute)
	if err != nil {
		return "", fmt.Errorf("grant policy: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("grant policy %q is not a regular file", absolute)
	}

	return absolute, nil
}

func resolveGrantOutput(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("grant output: %w", err)
	}

	info, err := os.Stat(absolute)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return absolute, nil
	case err != nil:
		return "", fmt.Errorf("grant output: %w", err)
	case !info.Mode().IsRegular():
		return "", fmt.Errorf("grant output %q is not a regular file", absolute)
	}

	return absolute, nil
}

// writeGrantReport gives run a temporary file next to the destination and
// moves it into place only if run succeeds.
func writeGrantReport(path string, run func(io.Writer) error) (err error) {
	dir := filepath.Dir(path)
	if err = os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create report directory: %w", err)
	}

	file, err := os.CreateTemp(dir, ".grant-report-*")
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
