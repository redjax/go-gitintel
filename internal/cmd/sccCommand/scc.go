package scccmd

import (
	"ingit.dev/redjax/go-gitintel/internal/config"
	"ingit.dev/redjax/go-gitintel/internal/services/analysis"

	"github.com/spf13/cobra"
)

func NewCommand() *cobra.Command {
	var ref string
	var format string

	command := &cobra.Command{
		Use:     "scc <repository>",
		Aliases: []string{"count-loc", "count"},
		Short:   "Count lines of code in a repository with scc",
		Long: "Clone or refresh a repository in the workspace cache, " +
			"then run scc against it.\n" +
			"Cached local changes, untracked files, and ignored files " +
			"are discarded before analysis.",
		Args: cobra.ExactArgs(1),

		RunE: func(cmd *cobra.Command, args []string) error {
			_, err := analysis.RunSCC(
				cmd.Context(),
				analysis.SCCOptions{
					WorkspaceRoot: config.Current.Workspace.Root,
					Repository:    args[0],
					Ref:           ref,
					Format:        format,
					RunsDir:       config.RunsDir(),
					Stdout:        cmd.OutOrStdout(),
					Stderr:        cmd.ErrOrStderr(),

					Executable:  config.Current.Tools.SCC.Path,
					Version:     config.Current.Tools.SCC.Version,
					ToolsDir:    config.Current.Tools.Dir,
					AutoInstall: config.Current.Tools.AutoInstall,
				},
			)

			return err
		},
	}

	command.Flags().StringVar(
		&ref,
		"ref",
		"HEAD",
		"Remote ref: HEAD, refs/heads/<branch>, or refs/tags/<tag>",
	)

	command.Flags().StringVar(
		&format,
		"format",
		analysis.SCCFormatTabular,
		"Output format: tabular or json",
	)

	return command
}
