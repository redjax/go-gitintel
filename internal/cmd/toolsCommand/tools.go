package toolscommand

import (
	"encoding/json"
	"fmt"
	"strings"
	"text/tabwriter"

	"ingit.dev/redjax/go-gitintel/internal/config"
	"ingit.dev/redjax/go-gitintel/internal/services/tools"

	"github.com/spf13/cobra"
)

func NewCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "tools",
		Short: "Manage the tools gitintel runs",
	}

	command.AddCommand(
		newListCommand(),
		newInstallCommand(),
		newUpdateCommand(),
		newUninstallCommand(),
	)

	return command
}

func newManager() (*tools.Manager, error) {
	t := config.Current.Tools

	return tools.NewManager(t.Dir, map[string]tools.Settings{
		"scc":         {Executable: t.SCC.Path, Version: t.SCC.Version},
		"gitleaks":    {Executable: t.Gitleaks.Path, Version: t.Gitleaks.Version},
		"git-sizer":   {Executable: t.GitSizer.Path, Version: t.GitSizer.Version},
		"opengrep":    {Executable: t.Opengrep.Path, Version: t.Opengrep.Version},
		"osv-scanner": {Executable: t.OSVScanner.Path, Version: t.OSVScanner.Version},
		"trivy":       {Executable: t.Trivy.Path, Version: t.Trivy.Version},
		"syft":        {Executable: t.Syft.Path, Version: t.Syft.Version},
		"grant":       {Executable: t.Grant.Path, Version: t.Grant.Version},
	})
}

func newListCommand() *cobra.Command {
	var asJSON, latest bool

	command := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "Show which binary each tool resolves to",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			manager, err := newManager()
			if err != nil {
				return err
			}

			statuses := manager.List(cmd.Context(), latest)

			if asJSON {
				encoder := json.NewEncoder(cmd.OutOrStdout())
				encoder.SetIndent("", "  ")
				return encoder.Encode(statuses)
			}

			writer := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)

			header := "TOOL\tACTIVE\tVERSION\tMANAGED VERSIONS\tPATH"
			if latest {
				header += "\tLATEST"
			}
			fmt.Fprintln(writer, header)

			for _, s := range statuses {
				row := fmt.Sprintf(
					"%s\t%s\t%s\t%s\t%s",
					s.Name,
					s.Source,
					dash(s.Version),
					dash(strings.Join(s.Managed, ",")),
					dash(s.Path),
				)
				if latest {
					row += "\t" + dash(s.Latest)
				}
				fmt.Fprintln(writer, row)
			}

			if err := writer.Flush(); err != nil {
				return err
			}

			for _, s := range statuses {
				if s.Note != "" {
					fmt.Fprintf(cmd.ErrOrStderr(), "note: %s: %s\n", s.Name, s.Note)
				}
			}

			return nil
		},
	}

	command.Flags().BoolVar(&asJSON, "json", false, "Output JSON")
	command.Flags().BoolVar(&latest, "latest", false, "Also look up the latest release (uses the network)")

	return command
}

func newInstallCommand() *cobra.Command {
	var version string

	command := &cobra.Command{
		Use:       "install <tool>",
		Short:     "Download a managed copy of a tool",
		Args:      cobra.ExactArgs(1),
		ValidArgs: tools.Names(),
		RunE: func(cmd *cobra.Command, args []string) error {
			manager, err := newManager()
			if err != nil {
				return err
			}

			result, err := manager.Install(cmd.Context(), args[0], version)
			if err != nil {
				return err
			}

			state := "installed"
			if result.AlreadyInstalled {
				state = "already installed"
			}

			_, err = fmt.Fprintf(
				cmd.OutOrStdout(), "%s %s %s: %s\n",
				result.Name, result.Version, state, result.Path,
			)
			return err
		},
	}

	command.Flags().StringVar(&version, "version", "",
		"Version to install, such as v1.2.3 (default: configured version, else latest)")

	return command
}

func newUpdateCommand() *cobra.Command {
	var prune bool

	command := &cobra.Command{
		Use:       "update [tool...]",
		Short:     "Install the latest release of managed tools",
		Long:      "With no arguments, update every tool that already has a managed install.",
		ValidArgs: tools.Names(),
		RunE: func(cmd *cobra.Command, args []string) error {
			manager, err := newManager()
			if err != nil {
				return err
			}

			results, updateErr := manager.Update(cmd.Context(), args, prune)

			out := cmd.OutOrStdout()

			if len(results) == 0 && updateErr == nil {
				fmt.Fprintln(out, "No managed tools are installed.")
			}

			for _, r := range results {
				if r.Updated {
					previous := r.Previous
					if previous == "" {
						previous = "none"
					}
					fmt.Fprintf(out, "%s: installed %s (previous: %s)\n", r.Name, r.Latest, previous)
				} else {
					fmt.Fprintf(out, "%s: %s is already the latest\n", r.Name, r.Latest)
				}

				for _, version := range r.Pruned {
					fmt.Fprintf(out, "%s: removed %s\n", r.Name, version)
				}

				if r.Pinned != "" && r.Pinned != r.Latest {
					fmt.Fprintf(
						cmd.ErrOrStderr(),
						"note: tools.%s.version is pinned to %s, so commands will keep using it\n",
						r.Name, r.Pinned,
					)
				}
			}

			return updateErr
		},
	}

	command.Flags().BoolVar(&prune, "prune", false, "Remove older managed versions after updating")

	return command
}

func newUninstallCommand() *cobra.Command {
	var version string

	command := &cobra.Command{
		Use:       "uninstall <tool>",
		Aliases:   []string{"remove", "rm"},
		Short:     "Remove managed copies of a tool",
		Long:      "Removes managed versions from the tools directory. Tools installed elsewhere are never touched.",
		Args:      cobra.ExactArgs(1),
		ValidArgs: tools.Names(),
		RunE: func(cmd *cobra.Command, args []string) error {
			manager, err := newManager()
			if err != nil {
				return err
			}

			removed, err := manager.Uninstall(cmd.Context(), args[0], version)
			for _, v := range removed {
				fmt.Fprintf(cmd.OutOrStdout(), "%s: removed %s\n", args[0], v)
			}

			return err
		},
	}

	command.Flags().StringVar(&version, "version", "",
		"Remove only this version (default: all managed versions)")

	return command
}

func dash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}
