package runscmd

import (
	"encoding/json"
	"fmt"
	"text/tabwriter"
	"time"

	"ingit.dev/redjax/go-gitintel/internal/config"
	"ingit.dev/redjax/go-gitintel/internal/services/runs"

	"github.com/spf13/cobra"
)

func NewCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "runs",
		Short: "Inspect recorded scan runs",
	}

	command.AddCommand(newListCommand(), newShowCommand())
	return command
}

func newListCommand() *cobra.Command {
	var limit int
	var asJSON bool

	command := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List recorded runs, newest first",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			manifests, err := runs.New(config.Current.Runs.Dir).List(limit)
			if err != nil {
				return err
			}

			if asJSON {
				encoder := json.NewEncoder(cmd.OutOrStdout())
				encoder.SetIndent("", "  ")
				return encoder.Encode(manifests)
			}

			writer := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(writer, "ID\tTOOL\tMODE\tSTATUS\tREPOSITORY\tCOMMIT\tDURATION")

			for _, m := range manifests {
				fmt.Fprintf(
					writer, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
					m.ID, m.Tool, m.Mode, m.Status, m.Repository,
					shorten(m.Commit, 8),
					(time.Duration(m.DurationMS) * time.Millisecond).String(),
				)
			}

			return writer.Flush()
		},
	}

	command.Flags().IntVar(&limit, "limit", 20, "Maximum runs to show (0 for all)")
	command.Flags().BoolVar(&asJSON, "json", false, "Output JSON")

	return command
}

func newShowCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "show <id>",
		Short: "Print one run manifest as JSON",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			manifest, err := runs.New(config.Current.Runs.Dir).Get(args[0])
			if err != nil {
				return err
			}

			encoder := json.NewEncoder(cmd.OutOrStdout())
			encoder.SetIndent("", "  ")
			return encoder.Encode(manifest)
		},
	}
}

func shorten(value string, length int) string {
	if len(value) <= length {
		return value
	}
	return value[:length]
}
