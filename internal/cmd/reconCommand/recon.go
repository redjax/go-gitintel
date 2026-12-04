package reconcmd

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"ingit.dev/redjax/go-gitintel/internal/config"
	"ingit.dev/redjax/go-gitintel/internal/services/analysis"
)

// groups are named sets of tools. --all runs every tool.
var groups = map[string][]string{
	"info":       {"scc", "git-sizer"},
	"security":   {"gitleaks", "osv-scanner", "trivy"},
	"compliance": {"grant"},
}

func NewCommand() *cobra.Command {
	var (
		ref            string
		group          string
		toolNames      []string
		all            bool
		format         string
		outputDir      string
		failFast       bool
		failOnFindings bool
	)

	command := &cobra.Command{
		Use:     "recon <repository>",
		Aliases: []string{"scan"},
		Short:   "Run several tools against a repository in one pass",
		Long: "Clone or refresh a repository once, then run a group of tools against " +
			"that single checkout, so every result describes the same commit.\n" +
			"Choose tools with --group, --tools, or --all. A tool that fails does " +
			"not stop the others unless --fail-fast is set.\n" +
			"With --format json, each tool writes <tool>.json into --output-dir.\n" +
			"Groups: " + groupSummary() + ".\n" +
			"Tools: " + strings.Join(analysis.ReconToolNames, ", ") + ".",
		Example: "  gitintel recon https://github.com/example/project.git --group security\n" +
			"  gitintel recon https://github.com/example/project.git --tools scc,trivy\n" +
			"  gitintel recon https://github.com/example/project.git --all --format json --output-dir reports",
		Args: cobra.ExactArgs(1),

		RunE: func(cmd *cobra.Command, args []string) error {
			selected, err := selectTools(group, toolNames, all)
			if err != nil {
				return err
			}

			toolConfig := config.Current.Tools

			result, err := analysis.RunRecon(cmd.Context(), analysis.ReconOptions{
				WorkspaceRoot: config.Current.Workspace.Root,
				Repository:    args[0],
				Ref:           ref,
				Tools:         selected,
				Format:        format,
				OutputDir:     outputDir,
				FailFast:      failFast,
				Settings: map[string]analysis.ReconToolSettings{
					"scc":       {Path: toolConfig.SCC.Path, Version: toolConfig.SCC.Version},
					"git-sizer": {Path: toolConfig.GitSizer.Path, Version: toolConfig.GitSizer.Version},
					"gitleaks":  {Path: toolConfig.Gitleaks.Path, Version: toolConfig.Gitleaks.Version},
					"grant": {
						Path:    toolConfig.Grant.Path,
						Version: toolConfig.Grant.Version,
						Policy:  toolConfig.Grant.Policy,
					},
					"osv-scanner": {Path: toolConfig.OSVScanner.Path, Version: toolConfig.OSVScanner.Version},
					"trivy":       {Path: toolConfig.Trivy.Path, Version: toolConfig.Trivy.Version},
				},
				ToolsDir:    toolConfig.Dir,
				AutoInstall: toolConfig.AutoInstall,
				RunsDir:     config.RunsDir(),
				Stdout:      cmd.OutOrStdout(),
				Stderr:      cmd.ErrOrStderr(),
			})

			if len(result.Steps) > 0 {
				printSummary(cmd.ErrOrStderr(), result)
			}
			if err != nil {
				return err
			}

			if failed := result.Errors(); failed > 0 {
				return fmt.Errorf("%d of %d tools failed", failed, len(result.Steps))
			}
			if failOnFindings && result.HasFindings() {
				return errors.New("recon reported findings")
			}

			return nil
		},
	}

	command.Flags().StringVar(&ref, "ref", "HEAD",
		"Remote ref: HEAD, refs/heads/<branch>, or refs/tags/<tag>")
	command.Flags().StringVar(&group, "group", "",
		"Run a named group of tools: "+groupSummary())
	command.Flags().StringSliceVar(&toolNames, "tools", nil,
		"Run these tools, comma-separated: "+strings.Join(analysis.ReconToolNames, ", "))
	command.Flags().BoolVar(&all, "all", false, "Run every tool")
	command.Flags().StringVar(&format, "format", analysis.ReconFormatText,
		"Output: text (each tool's normal output) or json (one file per tool in --output-dir)")
	command.Flags().StringVar(&outputDir, "output-dir", "",
		"Directory for the <tool>.json reports (required with --format json)")
	command.Flags().BoolVar(&failFast, "fail-fast", false,
		"Stop after the first tool that fails")
	command.Flags().BoolVar(&failOnFindings, "fail-on-findings", true,
		"Exit with an error when any tool reports findings")

	command.MarkFlagsMutuallyExclusive("group", "tools", "all")
	command.MarkFlagsOneRequired("group", "tools", "all")

	return command
}

func selectTools(group string, names []string, all bool) ([]string, error) {
	switch {
	case all:
		return slices.Clone(analysis.ReconToolNames), nil
	case group != "":
		tools, ok := groups[group]
		if !ok {
			return nil, fmt.Errorf("unknown group %q (available: %s)", group, groupSummary())
		}
		return slices.Clone(tools), nil
	default:
		return names, nil
	}
}

func groupSummary() string {
	var parts []string
	for _, name := range slices.Sorted(maps.Keys(groups)) {
		parts = append(parts, fmt.Sprintf("%s (%s)", name, strings.Join(groups[name], ", ")))
	}
	return strings.Join(parts, "; ")
}

func printSummary(out io.Writer, result analysis.ReconResult) {
	commit := result.Commit
	if len(commit) > 12 {
		commit = commit[:12]
	}

	fmt.Fprintf(out, "\nRecon of commit %s\n", commit)

	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "TOOL\tSTATUS\tTIME\tREPORT")
	for _, step := range result.Steps {
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\n",
			step.Tool, step.Status, step.Duration.Round(10*time.Millisecond), step.Report)
	}
	_ = table.Flush()

	for _, step := range result.Steps {
		if step.Err != nil {
			fmt.Fprintf(out, "%s: %v\n", step.Tool, step.Err)
		}
	}
}
