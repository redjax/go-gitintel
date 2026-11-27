package gitleakscmd

import (
	"errors"

	"ingit.dev/redjax/go-gitintel/internal/config"
	"ingit.dev/redjax/go-gitintel/internal/services/analysis"

	"github.com/spf13/cobra"
)

func NewCommand() *cobra.Command {
	var (
		ref            string
		format         string
		output         string
		redact         bool
		failOnFindings bool
		history        bool
	)

	command := &cobra.Command{
		Use:     "gitleaks <repository>",
		Aliases: []string{"secrets"},
		Short:   "Scan a repository for secrets with gitleaks",
		Long: "Clone or refresh a repository in the workspace cache, " +
			"then scan it for secrets.\n" +
			"By default only the checked-out files are scanned. " +
			"Use --history to scan the full git history.",
		Args: cobra.ExactArgs(1),

		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := analysis.RunGitleaks(
				cmd.Context(),
				analysis.GitleaksOptions{
					WorkspaceRoot: config.Current.Workspace.Root,
					Repository:    args[0],
					Ref:           ref,
					Format:        format,
					ReportPath:    output,
					Redact:        redact,
					History:       history,
					RunsDir:       config.RunsDir(),
					Stdout:        cmd.OutOrStdout(),
					Stderr:        cmd.ErrOrStderr(),

					Executable:  config.Current.Tools.Gitleaks.Path,
					Version:     config.Current.Tools.Gitleaks.Version,
					ToolsDir:    config.Current.Tools.Dir,
					AutoInstall: config.Current.Tools.AutoInstall,
				},
			)
			if err != nil {
				return err
			}

			if result.Findings && failOnFindings {
				return errors.New("gitleaks reported findings")
			}

			return nil
		},
	}

	command.Flags().StringVar(&ref, "ref", "HEAD",
		"Remote ref: HEAD, refs/heads/<branch>, or refs/tags/<tag>")
	command.Flags().StringVar(&format, "format", analysis.GitleaksFormatText,
		"Output format: text, json, sarif, csv, or junit")
	command.Flags().StringVar(&output, "output", "",
		"Report file, required for formats other than text")
	command.Flags().BoolVar(&redact, "redact", true,
		"Redact secret values in output")
	command.Flags().BoolVar(&failOnFindings, "fail-on-findings", true,
		"Exit with an error when secrets are found")
	command.Flags().BoolVar(&history, "history", false,
		"Scan every commit in the ref's history instead of the checked-out files (downloads full history)")

	return command
}
