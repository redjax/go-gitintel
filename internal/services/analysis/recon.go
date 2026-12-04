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

	"ingit.dev/redjax/go-gitintel/internal/services/workspace"
)

const (
	// ReconFormatText prints each tool's normal output, one after another.
	ReconFormatText = "text"

	// ReconFormatJSON writes <tool>.json for every tool into OutputDir.
	ReconFormatJSON = "json"
)

// ReconToolNames lists the tools recon can run, in their default order.
var ReconToolNames = []string{"scc", "git-sizer", "gitleaks", "osv-scanner", "trivy", "grant"}

type ReconStatus string

const (
	ReconOK         ReconStatus = "ok"
	ReconFindings   ReconStatus = "findings"
	ReconNoPackages ReconStatus = "no-packages"
	ReconError      ReconStatus = "error"
	ReconSkipped    ReconStatus = "skipped"
)

// ReconToolSettings are the per-tool values from the configuration.
type ReconToolSettings struct {
	Path    string // tools.<name>.path
	Version string // tools.<name>.version
	Policy  string // tools.grant.policy; only 'grant' uses it
}

type ReconOptions struct {
	WorkspaceRoot string
	Repository    string
	Ref           string

	// Tools to run, in order. Each must be in ReconToolNames.
	Tools []string

	// Format is ReconFormatText or ReconFormatJSON.
	Format string

	// OutputDir receives <tool>.json files. Required for ReconFormatJSON and
	// not allowed for ReconFormatText.
	OutputDir string

	// FailFast stops after the first tool that fails. Findings are not failures.
	FailFast bool

	Settings    map[string]ReconToolSettings
	ToolsDir    string // tools.dir
	AutoInstall bool   // tools.auto_install

	// RunsDir is where run manifests are written. Empty disables recording.
	RunsDir string

	Stdout io.Writer
	Stderr io.Writer
}

type ReconStep struct {
	Tool     string
	Status   ReconStatus
	Report   string // Report file, empty for text output or a failed tool.
	Duration time.Duration
	Err      error
}

type ReconResult struct {
	Commit    string
	Workspace string
	Steps     []ReconStep
}

// Errors counts the tools that failed.
func (r ReconResult) Errors() int {
	count := 0
	for _, step := range r.Steps {
		if step.Status == ReconError {
			count++
		}
	}
	return count
}

// HasFindings reports whether any tool found something.
func (r ReconResult) HasFindings() bool {
	for _, step := range r.Steps {
		if step.Status == ReconFindings {
			return true
		}
	}
	return false
}

// RunRecon prepares one checkout and runs every tool in options.Tools against
// it, so all results describe the same commit. A tool that fails does not stop
// the others unless FailFast is set. The returned error covers only setup
// problems; per-tool failures are in the result.
func RunRecon(ctx context.Context, options ReconOptions) (ReconResult, error) {
	if err := ctx.Err(); err != nil {
		return ReconResult{}, err
	}

	options.Tools = uniqueTools(options.Tools)

	if err := options.validate(); err != nil {
		return ReconResult{}, err
	}

	outputDir := ""
	if options.OutputDir != "" {
		absolute, err := filepath.Abs(options.OutputDir)
		if err != nil {
			return ReconResult{}, fmt.Errorf("resolve output directory: %w", err)
		}
		if err := os.MkdirAll(absolute, 0o755); err != nil {
			return ReconResult{}, fmt.Errorf("create output directory: %w", err)
		}
		outputDir = absolute
	}

	request := checkoutRequest{
		WorkspaceRoot: options.WorkspaceRoot,
		Repository:    options.Repository,
		Ref:           options.Ref,
	}

	var result ReconResult

	err := withCheckout(ctx, request, func(checkout *workspace.Checkout) error {
		result.Commit = checkout.Commit
		result.Workspace = checkout.Path

		shared := withSharedCheckout(ctx, request, checkout)
		stop := false

		for _, name := range options.Tools {
			step := ReconStep{Tool: name}

			if stop || ctx.Err() != nil {
				step.Status = ReconSkipped
			} else {
				runReconStep(shared, options, outputDir, &step)
				if step.Status == ReconError && options.FailFast {
					stop = true
				}
			}

			result.Steps = append(result.Steps, step)
		}

		return ctx.Err()
	})

	return result, err
}

func runReconStep(ctx context.Context, options ReconOptions, outputDir string, step *ReconStep) {
	report := ""
	if options.Format == ReconFormatJSON {
		report = filepath.Join(outputDir, step.Tool+".json")
	} else {
		fmt.Fprintf(options.Stdout, "\n=== %s ===\n", step.Tool)
	}

	started := time.Now()
	outcome, err := reconRunners[step.Tool](ctx, options, report)
	step.Duration = time.Since(started)

	switch {
	case err != nil:
		step.Status = ReconError
		step.Err = err
		slog.Warn("recon tool failed", "tool", step.Tool, "error", err)
	case outcome.NoPackages:
		step.Status = ReconNoPackages
		step.Report = report
	case outcome.Findings:
		step.Status = ReconFindings
		step.Report = report
	default:
		step.Status = ReconOK
		step.Report = report
	}
}

func (o ReconOptions) validate() error {
	if len(o.Tools) == 0 {
		return errors.New("recon needs at least one tool")
	}

	for _, name := range o.Tools {
		if !slices.Contains(ReconToolNames, name) {
			return fmt.Errorf(
				"unknown recon tool %q (available: %s)",
				name, strings.Join(ReconToolNames, ", "),
			)
		}
	}

	switch o.Format {
	case ReconFormatText:
		if o.OutputDir != "" {
			return errors.New("an output directory requires a report format such as json")
		}
	case ReconFormatJSON:
		if o.OutputDir == "" {
			return fmt.Errorf("format %q requires an output directory", o.Format)
		}
	default:
		return errors.New("recon format must be text or json")
	}

	if o.Stdout == nil || o.Stderr == nil {
		return errors.New("recon output writers are required")
	}

	return nil
}

func uniqueTools(names []string) []string {
	var out []string

	for _, raw := range names {
		name := strings.ToLower(strings.TrimSpace(raw))
		if name == "" || slices.Contains(out, name) {
			continue
		}
		out = append(out, name)
	}

	return out
}

type reconOutcome struct {
	Findings   bool
	NoPackages bool
}

// A runner executes one tool with recon's defaults. report is empty for text
// output, otherwise the JSON file to write.
type reconRunner func(ctx context.Context, options ReconOptions, report string) (reconOutcome, error)

var reconRunners = map[string]reconRunner{
	"scc":         reconSCC,
	"git-sizer":   reconGitSizer,
	"gitleaks":    reconGitleaks,
	"grant":       reconGrant,
	"osv-scanner": reconOSVScanner,
	"trivy":       reconTrivy,
}

func reconSCC(ctx context.Context, o ReconOptions, report string) (reconOutcome, error) {
	settings := o.Settings["scc"]

	options := SCCOptions{
		WorkspaceRoot: o.WorkspaceRoot,
		Repository:    o.Repository,
		Ref:           o.Ref,
		Executable:    settings.Path,
		Version:       settings.Version,
		ToolsDir:      o.ToolsDir,
		AutoInstall:   o.AutoInstall,
		Format:        SCCFormatTabular,
		Stdout:        o.Stdout,
		Stderr:        o.Stderr,
		RunsDir:       o.RunsDir,
	}

	if report == "" {
		_, err := RunSCC(ctx, options)
		return reconOutcome{}, err
	}

	// scc writes to stdout, so capture it in the report file. The helper is
	// named for trivy but works for any report.
	options.Format = SCCFormatJSON
	err := writeTrivyReport(report, func(w io.Writer) error {
		options.Stdout = w
		_, err := RunSCC(ctx, options)
		return err
	})

	return reconOutcome{}, err
}

func reconGitSizer(ctx context.Context, o ReconOptions, report string) (reconOutcome, error) {
	settings := o.Settings["git-sizer"]

	options := GitSizerOptions{
		WorkspaceRoot: o.WorkspaceRoot,
		Repository:    o.Repository,
		Ref:           o.Ref,
		Executable:    settings.Path,
		Version:       settings.Version,
		ToolsDir:      o.ToolsDir,
		AutoInstall:   o.AutoInstall,
		Format:        GitSizerFormatTable,
		RunsDir:       o.RunsDir,
		Stdout:        o.Stdout,
		Stderr:        o.Stderr,
	}

	if report != "" {
		options.Format = GitSizerFormatJSON
		options.ReportPath = report
	}

	_, err := RunGitSizer(ctx, options)
	return reconOutcome{}, err
}

func reconGitleaks(ctx context.Context, o ReconOptions, report string) (reconOutcome, error) {
	settings := o.Settings["gitleaks"]

	options := GitleaksOptions{
		WorkspaceRoot: o.WorkspaceRoot,
		Repository:    o.Repository,
		Ref:           o.Ref,
		Executable:    settings.Path,
		Version:       settings.Version,
		ToolsDir:      o.ToolsDir,
		AutoInstall:   o.AutoInstall,
		Format:        GitleaksFormatText,
		Redact:        true,
		RunsDir:       o.RunsDir,
		Stdout:        o.Stdout,
		Stderr:        o.Stderr,
	}

	if report != "" {
		options.Format = GitleaksFormatJSON
		options.ReportPath = report
	}

	result, err := RunGitleaks(ctx, options)
	return reconOutcome{Findings: result.Findings}, err
}

func reconOSVScanner(ctx context.Context, o ReconOptions, report string) (reconOutcome, error) {
	settings := o.Settings["osv-scanner"]

	options := OSVScannerOptions{
		WorkspaceRoot: o.WorkspaceRoot,
		Repository:    o.Repository,
		Ref:           o.Ref,
		Executable:    settings.Path,
		Version:       settings.Version,
		ToolsDir:      o.ToolsDir,
		AutoInstall:   o.AutoInstall,
		Format:        OSVFormatTable,
		RunsDir:       o.RunsDir,
		Stdout:        o.Stdout,
		Stderr:        o.Stderr,
	}

	if report != "" {
		options.Format = OSVFormatJSON
		options.ReportPath = report
	}

	result, err := RunOSVScanner(ctx, options)
	return reconOutcome{Findings: result.Findings, NoPackages: result.NoPackages}, err
}

func reconTrivy(ctx context.Context, o ReconOptions, report string) (reconOutcome, error) {
	settings := o.Settings["trivy"]

	options := TrivyOptions{
		WorkspaceRoot: o.WorkspaceRoot,
		Repository:    o.Repository,
		Ref:           o.Ref,
		Executable:    settings.Path,
		Version:       settings.Version,
		ToolsDir:      o.ToolsDir,
		AutoInstall:   o.AutoInstall,
		Format:        TrivyFormatTable,
		Output:        report,
		// Ask trivy to exit with its findings code so findings can be told
		// apart from failures. They become a status, not an error.
		FailOnFindings: true,
		RunsDir:        o.RunsDir,
		Stdout:         o.Stdout,
		Stderr:         o.Stderr,
	}

	if report != "" {
		options.Format = TrivyFormatJSON
	}

	result, err := RunTrivy(ctx, options)
	if errors.Is(err, errTrivyFindings) {
		err = nil
	}

	return reconOutcome{Findings: result.Findings}, err
}

func reconGrant(ctx context.Context, o ReconOptions, report string) (reconOutcome, error) {
	settings := o.Settings["grant"]

	options := GrantOptions{
		WorkspaceRoot: o.WorkspaceRoot,
		Repository:    o.Repository,
		Ref:           o.Ref,
		Executable:    settings.Path,
		Version:       settings.Version,
		Policy:        settings.Policy,
		ToolsDir:      o.ToolsDir,
		AutoInstall:   o.AutoInstall,
		Format:        GrantFormatTable,
		Output:        report,
		// With a policy, violations become a "findings" status, not an
		// error. Without one, grant only lists licenses and never reports
		// findings.
		FailOnFindings: true,
		RunsDir:        o.RunsDir,
		Stdout:         o.Stdout,
		Stderr:         o.Stderr,
	}

	if report != "" {
		options.Format = GrantFormatJSON
	}

	result, err := RunGrant(ctx, options)
	if errors.Is(err, errGrantFindings) {
		err = nil
	}

	return reconOutcome{Findings: result.Findings}, err
}
