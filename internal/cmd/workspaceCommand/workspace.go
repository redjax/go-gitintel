package workspacecmd

import (
	"encoding/json"
	"fmt"
	"text/tabwriter"
	"time"

	"ingit.dev/redjax/go-gitintel/internal/config"
	"ingit.dev/redjax/go-gitintel/internal/services/workspace"

	"github.com/spf13/cobra"
)

func NewCommand() *cobra.Command {
	command := &cobra.Command{
		Use:     "workspace",
		Aliases: []string{"ws"},
		Short:   "Manage cached repository workspaces",
	}

	command.AddCommand(
		newListCommand(),
		newShowCommand(),
		newRefreshCommand(),
		newRemoveCommand(),
		newPruneCommand(),
	)

	return command
}

func newService() (*workspace.Service, error) {
	return workspace.New(config.Current.Workspace.Root)
}

func writeJSON(cmd *cobra.Command, value any) error {
	encoder := json.NewEncoder(cmd.OutOrStdout())
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func newListCommand() *cobra.Command {
	var asJSON bool

	command := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List cached workspaces",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			service, err := newService()
			if err != nil {
				return err
			}

			entries, err := service.List(cmd.Context())
			if err != nil {
				return err
			}

			if asJSON {
				return writeJSON(cmd, entries)
			}

			writer := tabwriter.NewWriter(
				cmd.OutOrStdout(), 0, 4, 2, ' ', 0,
			)

			if _, err := fmt.Fprintln(
				writer, "ID\tREPOSITORY\tREF\tLAST REFRESHED",
			); err != nil {
				return err
			}

			for _, entry := range entries {
				if _, err := fmt.Fprintf(
					writer,
					"%s\t%s\t%s\t%s\n",
					entry.ID[:12],
					entry.RepositoryLabel,
					entry.Ref,
					entry.RefreshedAt.Format(time.RFC3339),
				); err != nil {
					return err
				}
			}

			return writer.Flush()
		},
	}

	command.Flags().BoolVar(
		&asJSON, "json", false, "Output JSON",
	)

	return command
}

func newShowCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "show <id>",
		Short: "Show recorded workspace details as JSON",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			service, err := newService()
			if err != nil {
				return err
			}

			entry, err := service.Get(cmd.Context(), args[0])
			if err != nil {
				return err
			}

			return writeJSON(cmd, entry)
		},
	}
}

func newRefreshCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "refresh <id>",
		Short: "Fetch, reset, and clean a cached workspace",
		Long: "Refresh a cached workspace to its requested remote ref.\n" +
			"Local changes, untracked files, and ignored files are discarded.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			service, err := newService()
			if err != nil {
				return err
			}

			entry, err := service.Refresh(cmd.Context(), args[0])
			if err != nil {
				return err
			}

			_, err = fmt.Fprintln(cmd.OutOrStdout(), entry.Path)
			return err
		},
	}
}

func newRemoveCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "remove <id>",
		Aliases: []string{"rm"},
		Short:   "Permanently remove a cached workspace",
		Long: "Remove the cached checkout and its metadata.\n" +
			"All local changes are deleted. No confirmation is requested.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			service, err := newService()
			if err != nil {
				return err
			}

			return service.Remove(cmd.Context(), args[0])
		},
	}
}
