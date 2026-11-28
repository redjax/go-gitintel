package analysis

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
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
	OpengrepFormatText  = "text"
	OpengrepFormatJSON  = "json"
	OpengrepFormatSARIF = "sarif"

	// With --error, opengrep exits 1 when there are findings.
	opengrepFindingsExitCode = 1
)

// errOpengrepNoRules is shown when no rule source was given. gitintel ships no
// rules and picks none for you, so the message says where to find official ones.
var errOpengrepNoRules = errors.New(
	"opengrep needs rules, and gitintel does not bundle any.\n\n" +
		"Point it at rules you are licensed to use, with --rules <source> or\n" +
		"tools.opengrep.rules in gitintel.yml. A source is a file, a directory,\n" +
		"an https URL to one rules file, git+URL#ref for a repository, or a\n" +
		"registry pack.\n\n" +
		"Semgrep's community rules are in the repository\n" +
		"https://github.com/semgrep/semgrep-rules (use git+https://github.com/semgrep/semgrep-rules,\n" +
		"or clone it and pass a folder) and in the Semgrep registry (for example\n" +
		"--rules p/default). They are under the Semgrep Rules License v1.0, so\n" +
		"read it before use: https://semgrep.dev/legal/rules-license/\n\n" +
		"You can also write your own rules, or use --repo-rules for rule files\n" +
		"inside the repository",
)

type OpengrepOptions struct {
	WorkspaceRoot string
	Repository    string
	Ref           string

	Executable  string // tools.opengrep.path
	Version     string // tools.opengrep.version
	ToolsDir    string // tools.dir
	AutoInstall bool   // tools.auto_install

	// Rules are rule sources: a file, a directory, an https URL, git+URL,
	// or a registry name. Opengrep's own default would download rules from
	// the Semgrep registry, so at least one source is required.
	Rules []string

	// RepoRules are rule files or directories inside the repository, relative
	// to its root. They are opt-in because the repository controls them.
	RepoRules []string

	// IgnoreFile holds gitignore-style patterns, one per line, to skip.
	IgnoreFile string

	// UseRepoIgnore honors the repository's .semgrepignore files and its
	// nosem comments. Off by default, since the repository controls both.
	UseRepoIgnore bool

	// Format is text, json, or sarif. ReportPath writes it to a file.
	Format     string
	ReportPath string

	// RunsDir is where run manifests are written. Empty disables recording.
	RunsDir string

	Stdout io.Writer
	Stderr io.Writer
}

type OpengrepResult struct {
	WorkspacePath string
	Commit        string
	Findings      bool
	Duration      time.Duration

	ToolPath    string
	ToolVersion string
}

// RunOpengrep scans a repository and records a run manifest.
func RunOpengrep(ctx context.Context, options OpengrepOptions) (OpengrepResult, error) {
	started := time.Now()
	result, err := runOpengrep(ctx, options)

	report := ""
	if options.ReportPath != "" {
		if absolute, absErr := filepath.Abs(options.ReportPath); absErr == nil {
			report = absolute
		}
	}

	recordRun(options.RunsDir, started, runs.Manifest{
		Tool:        "opengrep",
		ToolVersion: result.ToolVersion,
		ToolPath:    result.ToolPath,
		Mode:        "tree",
		Format:      options.Format,
		Repository:  options.Repository,
		Ref:         options.Ref,
		Commit:      result.Commit,
		Workspace:   result.WorkspacePath,
		Report:      report,
	}, result.Findings, err)

	return result, err
}

func runOpengrep(ctx context.Context, options OpengrepOptions) (OpengrepResult, error) {
	if err := ctx.Err(); err != nil {
		return OpengrepResult{}, err
	}

	if err := options.validate(); err != nil {
		return OpengrepResult{}, err
	}

	// Opengrep runs inside the checkout, so everything that names the
	// caller's files must be resolved against the caller's directory first.
	rules, err := resolveRuleSources(options.Rules)
	if err != nil {
		return OpengrepResult{}, err
	}

	excludes, err := readIgnoreFile(options.IgnoreFile)
	if err != nil {
		return OpengrepResult{}, err
	}

	reportPath := ""
	if options.ReportPath != "" {
		absolute, err := filepath.Abs(options.ReportPath)
		if err != nil {
			return OpengrepResult{}, fmt.Errorf("resolve report path: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(absolute), 0o700); err != nil {
			return OpengrepResult{}, fmt.Errorf("create report directory: %w", err)
		}
		reportPath = absolute
	}

	ignoreName, err := unusedIgnoreName()
	if err != nil {
		return OpengrepResult{}, err
	}

	executable, err := tools.Resolve(ctx, tools.Request{
		Spec:        tools.Opengrep,
		Executable:  options.Executable,
		Version:     options.Version,
		Dir:         options.ToolsDir,
		AutoInstall: options.AutoInstall,
	})
	if err != nil {
		return OpengrepResult{}, err
	}

	toolVersion := tools.VersionOf(ctx, "opengrep", executable)

	var result OpengrepResult

	err = withCheckout(ctx, checkoutRequest{
		WorkspaceRoot: options.WorkspaceRoot,
		Repository:    options.Repository,
		Ref:           options.Ref,
	}, func(checkout *workspace.Checkout) error {
		repoRules, err := resolveRepoRules(checkout.Path, options.RepoRules)
		if err != nil {
			return err
		}

		slog.Info(
			"running opengrep",
			"workspace", checkout.Path,
			"commit", checkout.Commit,
			"format", options.Format,
			"repo_ignore", options.UseRepoIgnore,
			"repo_rules", len(repoRules),
		)

		started := time.Now()
		args := opengrepArgs(options, slices.Concat(rules, repoRules), excludes, ignoreName)
		findings := false

		run := func(output io.Writer) error {
			code, err := runCommand(ctx, executable, checkout.Path, args, output, options.Stderr)
			if err != nil {
				return fmt.Errorf("execute opengrep: %w", err)
			}

			switch code {
			case 0:
			case opengrepFindingsExitCode:
				findings = true
			default:
				return opengrepExitError(code)
			}

			return nil
		}

		var runErr error
		if reportPath == "" {
			runErr = run(options.Stdout)
		} else {
			// Written to a temporary file and renamed, so a failed run
			// leaves no partial report. The helper works for any report.
			runErr = writeTrivyReport(reportPath, run)
		}
		if runErr != nil {
			return runErr
		}

		result = OpengrepResult{
			WorkspacePath: checkout.Path,
			Commit:        checkout.Commit,
			Findings:      findings,
			Duration:      time.Since(started),
			ToolPath:      executable,
			ToolVersion:   toolVersion,
		}

		if findings {
			slog.Warn("opengrep reported findings", "commit", checkout.Commit)
		}
		slog.Info(
			"opengrep completed",
			"commit", checkout.Commit,
			"findings", findings,
			"duration", result.Duration,
		)
		return nil
	})

	return result, err
}

func opengrepArgs(options OpengrepOptions, sources, excludes []string, ignoreName string) []string {
	args := []string{"scan", "--error"}

	// The = form keeps a value that starts with "-" from being read as a flag.
	for _, source := range sources {
		args = append(args, "--config="+source)
	}
	for _, pattern := range excludes {
		args = append(args, "--exclude="+pattern)
	}

	if !options.UseRepoIgnore {
		// A file name no repository can contain, so the repository's own
		// .semgrepignore files are not read, and nosem comments are ignored.
		args = append(args, "--semgrepignore-filename="+ignoreName, "--disable-nosem")
	}

	switch options.Format {
	case OpengrepFormatJSON:
		args = append(args, "--json")
	case OpengrepFormatSARIF:
		args = append(args, "--sarif")
	}

	return append(args, ".")
}

// unusedIgnoreName returns a random file name for --semgrepignore-filename.
// It is unpredictable so a repository cannot plant a file with that name.
func unusedIgnoreName() (string, error) {
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", fmt.Errorf("generate ignore file name: %w", err)
	}

	return ".gitintel-" + hex.EncodeToString(random[:]) + ".ignore", nil
}

func isRemoteRuleSource(source string) bool {
	if source == "auto" || source == "r2c" ||
		strings.HasPrefix(source, "https://") || strings.HasPrefix(source, "git+") {
		return true
	}

	// Registry packs. A local path that looks like one needs a "./" prefix.
	for _, prefix := range []string{"p/", "r/", "s/"} {
		if strings.HasPrefix(source, prefix) {
			return true
		}
	}

	return false
}

// resolveRuleSources makes local sources absolute, since opengrep runs in the
// checkout, and checks that they exist before any clone happens.
func resolveRuleSources(sources []string) ([]string, error) {
	var resolved []string

	for _, raw := range sources {
		source := strings.TrimSpace(raw)

		switch {
		case source == "":
			continue
		case strings.HasPrefix(source, "http://"):
			return nil, fmt.Errorf("rules %q: use https, not plain http", source)
		case isGitHubWebPage(source):
			return nil, fmt.Errorf(
				"rules %q is a GitHub web page, not a rules file: use git+%s for a repository, "+
					"or a raw.githubusercontent.com URL for one file",
				source, source,
			)
		case isRemoteRuleSource(source):
			resolved = append(resolved, source)
			continue
		}

		absolute, err := filepath.Abs(source)
		if err != nil {
			return nil, fmt.Errorf("resolve rules %q: %w", source, err)
		}
		if _, err := os.Stat(absolute); err != nil {
			return nil, fmt.Errorf("rules %q: %w", source, err)
		}

		resolved = append(resolved, absolute)
	}

	return resolved, nil
}

// isGitHubWebPage reports whether source is a github.com repository, blob, or
// tree page, all of which return HTML.
func isGitHubWebPage(source string) bool {
	parsed, err := url.Parse(source)
	if err != nil || parsed.Scheme != "https" || parsed.Host != "github.com" {
		return false
	}

	segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(segments) == 2 {
		return true
	}

	return len(segments) > 2 && (segments[2] == "blob" || segments[2] == "tree")
}

// resolveRepoRules turns paths relative to the repository root into absolute
// paths, refusing any that resolve outside the checkout, such as through a
// symlink the repository controls.
func resolveRepoRules(root string, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}

	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("resolve checkout: %w", err)
	}

	var resolved []string

	for _, relative := range paths {
		if filepath.IsAbs(relative) {
			return nil, fmt.Errorf("repository rules %q must be relative to the repository root", relative)
		}

		real, err := filepath.EvalSymlinks(filepath.Join(realRoot, relative))
		if err != nil {
			return nil, fmt.Errorf("repository rules %q: %w", relative, err)
		}

		inside, err := filepath.Rel(realRoot, real)
		if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("repository rules %q resolve outside the repository", relative)
		}

		resolved = append(resolved, real)
	}

	return resolved, nil
}

// readIgnoreFile reads gitignore-style patterns. Negation is rejected because
// --exclude cannot bring back a file under an excluded directory.
func readIgnoreFile(path string) ([]string, error) {
	if path == "" {
		return nil, nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read ignore file: %w", err)
	}

	var patterns []string

	for number, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)

		switch {
		case line == "", strings.HasPrefix(line, "#"):
			continue
		case strings.HasPrefix(line, "!"):
			return nil, fmt.Errorf("%s:%d: negated patterns are not supported", path, number+1)
		}

		patterns = append(patterns, line)
	}

	return patterns, nil
}

func opengrepExitError(code int) error {
	reason, known := map[int]string{
		2: "a fatal error, such as an invalid command line or an invalid exclude pattern",
		3: "a target file could not be parsed",
		4: "a rule pattern could not be parsed",
		5: "a rule file is not valid YAML",
		7: "no valid configuration could be loaded, for example because a rule is invalid or a rule source could not be downloaded",
		8: "a rule names an unsupported language",
	}[code]

	if !known {
		return fmt.Errorf("opengrep exited with status %d", code)
	}

	return fmt.Errorf("opengrep exited with status %d: %s", code, reason)
}

func (o OpengrepOptions) validate() error {
	if len(o.Rules) == 0 && len(o.RepoRules) == 0 {
		return errOpengrepNoRules
	}

	switch o.Format {
	case OpengrepFormatText, OpengrepFormatJSON, OpengrepFormatSARIF:
	default:
		return fmt.Errorf(
			"opengrep format must be %q, %q, or %q",
			OpengrepFormatText, OpengrepFormatJSON, OpengrepFormatSARIF,
		)
	}

	if o.Stdout == nil || o.Stderr == nil {
		return errors.New("opengrep output writers are required")
	}

	return nil
}
