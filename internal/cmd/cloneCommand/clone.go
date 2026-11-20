package clonecmd

import (
	"fmt"

	"ingit.dev/redjax/go-gitintel/internal/config"
	cloneservice "ingit.dev/redjax/go-gitintel/internal/services/clone"

	"github.com/spf13/cobra"
)

func NewCommand() *cobra.Command {
	var ref string

	command := &cobra.Command{
		Use:   "clone <repository>",
		Short: "Clone or refresh a cached repository",
		Args:  cobra.ExactArgs(1),

		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := cloneservice.Run(
				cmd.Context(),
				cloneservice.Options{
					WorkspaceRoot: config.Current.Workspace.Root,
					Repository:    args[0],
					Ref:           ref,
				},
			)
			if err != nil {
				return err
			}

			_, err = fmt.Fprintln(cmd.OutOrStdout(), result.Path)
			return err
		},
	}

	command.Flags().StringVar(
		&ref,
		"ref",
		"HEAD",
		"Remote ref: HEAD, refs/heads/<branch>, or refs/tags/<tag>",
	)

	return command
}
