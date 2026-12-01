package selfcmd

import (
	"fmt"

	"github.com/spf13/cobra"

	selfupdate "ingit.dev/redjax/go-gitintel/internal/services/selfUpdate"
)

func newUpdateCommand() *cobra.Command {
	var (
		to    string
		check bool
		force bool
	)

	command := &cobra.Command{
		Use:   "update",
		Short: "Update gitintel to the latest release",
		Long: `Download the latest gitintel release, verify its SHA-256 checksum against the
release's checksums.txt, and replace the running executable.

Use --check to see whether an update exists without installing it, and
--to v1.2.3 to install a specific version, including an older one.`,
		Example: `  gitintel self update --check
  gitintel self update
  gitintel self update --to v0.1.2`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			updater := selfupdate.New(selfupdate.DefaultConfig())

			result, err := updater.Run(cmd.Context(), selfupdate.Request{
				Current:   cmd.Root().Version,
				Target:    to,
				CheckOnly: check,
				Force:     force,
			})
			if err != nil {
				return err
			}

			out := cmd.OutOrStdout()

			switch result.Status {
			case selfupdate.StatusUpToDate:
				_, err = fmt.Fprintf(out, "gitintel %s is up to date\n", result.Current)
			case selfupdate.StatusAvailable:
				_, err = fmt.Fprintf(
					out, "gitintel %s is available (you have %s); run \"gitintel self update\" to install it\n",
					result.Target, orUnknown(result.Current),
				)
			case selfupdate.StatusUpdated:
				_, err = fmt.Fprintf(
					out, "updated gitintel %s -> %s (%s)\n",
					orUnknown(result.Current), result.Target, result.Path,
				)
			}

			return err
		},
	}

	flags := command.Flags()
	flags.StringVar(&to, "to", "", "install this version (such as v1.2.3) instead of the latest")
	flags.BoolVar(&check, "check", false, "report whether an update is available without installing it")
	flags.BoolVar(&force, "force", false, "update even if the running version is unknown or already current")

	return command
}

func orUnknown(version string) string {
	if version == "" {
		return "an unknown version"
	}
	return version
}
