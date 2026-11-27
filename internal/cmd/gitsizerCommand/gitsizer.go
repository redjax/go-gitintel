package gitsizercmd

import (
	"ingit.dev/redjax/go-gitintel/internal/config"
	"ingit.dev/redjax/go-gitintel/internal/services/analysis"

	"github.com/spf13/cobra"
)

func NewCommand() *cobra.Command {
	var (
		ref     string
		format  string
		output  string
		verbose bool
	)

	command := &cobra.Command{
		Use:     "git-sizer <repository>",
		Aliases: []string{"gitsizer", "sizer"},
		Short:   "Measure a repository's size and structure with git-sizer",
		Long: "Clone or refresh a repository in the workspace cache, " +
			"then measure the history reachable from the selected ref.\n" +
			"git-sizer needs full history, so the cached clone is deepened automatically.",
		Args: cobra.ExactArgs(1),

		RunE: func(cmd *cobra.Command, args []string) error {
			_, err := analysis.RunGitSizer(
				cmd.Context(),
				analysis.GitSizerOptions{
					WorkspaceRoot: config.Current.Workspace.Root,
					Repository:    args[0],
					Ref:           ref,
					Format:        format,
					ReportPath:    output,
					Verbose:       verbose,
					RunsDir:       config.RunsDir(),
					Stdout:        cmd.OutOrStdout(),
					Stderr:        cmd.ErrOrStderr(),

					Executable:  config.Current.Tools.GitSizer.Path,
					Version:     config.Current.Tools.GitSizer.Version,
					ToolsDir:    config.Current.Tools.Dir,
					AutoInstall: config.Current.Tools.AutoInstall,
				},
			)

			return err
		},
	}

	command.Flags().StringVar(&ref, "ref", "HEAD",
		"Remote ref: HEAD, refs/heads/<branch>, or refs/tags/<tag>")
	command.Flags().StringVar(&format, "format", analysis.GitSizerFormatTable,
		"Output format: table or json (json includes every statistic)")
	command.Flags().StringVar(&output, "output", "",
		"Write the output to this file instead of stdout")
	command.Flags().BoolVar(&verbose, "verbose", false,
		"Include every statistic in table output")

	return command
}
