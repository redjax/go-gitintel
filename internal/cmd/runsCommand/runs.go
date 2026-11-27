package runscmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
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

// newRecorder opens the configured runs directory. The directory may be empty
// when run recording is disabled, in which case there is nothing to inspect.
func newRecorder() (*runs.Recorder, error) {
	dir := config.Current.Runs.Dir
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("no runs directory is configured: set runs.dir to inspect recorded runs")
	}
	return runs.New(dir), nil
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
			recorder, err := newRecorder()
			if err != nil {
				return err
			}

			manifests, err := recorder.List(limit)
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
			recorder, err := newRecorder()
			if err != nil {
				return err
			}

			manifest, err := recorder.Get(args[0])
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
