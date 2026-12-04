package cmd

import (
	"encoding/json"
	"log/slog"
	"strings"

	clonecmd "ingit.dev/redjax/go-gitintel/internal/cmd/cloneCommand"
	gitleakscmd "ingit.dev/redjax/go-gitintel/internal/cmd/gitleaksCommand"
	gitsizer "ingit.dev/redjax/go-gitintel/internal/cmd/gitsizerCommand"
	grantcmd "ingit.dev/redjax/go-gitintel/internal/cmd/grantCommand"
	opengrepcmd "ingit.dev/redjax/go-gitintel/internal/cmd/opengrepCommand"
	osvscannercmd "ingit.dev/redjax/go-gitintel/internal/cmd/osvScannerCommand"
	reconcmd "ingit.dev/redjax/go-gitintel/internal/cmd/reconCommand"
	runscmd "ingit.dev/redjax/go-gitintel/internal/cmd/runsCommand"
	sbomcmd "ingit.dev/redjax/go-gitintel/internal/cmd/sbomCommand"
	scccmd "ingit.dev/redjax/go-gitintel/internal/cmd/sccCommand"
	selfcmd "ingit.dev/redjax/go-gitintel/internal/cmd/selfCommand"
	toolscmd "ingit.dev/redjax/go-gitintel/internal/cmd/toolsCommand"
	trivycmd "ingit.dev/redjax/go-gitintel/internal/cmd/trivyCommand"
	workspacecmd "ingit.dev/redjax/go-gitintel/internal/cmd/workspaceCommand"
	"ingit.dev/redjax/go-gitintel/internal/config"
	"ingit.dev/redjax/go-gitintel/internal/services/logging"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// configFlags separates config arguments from subcommand options.
//
// For example, the `gitintel tools` command conflicts with the `tools`
// config option. This command differentiates dotted config options like
// `--tools.scc.version“ from subcommand options like `gitintel recon <repo> --tools`.
func configFlags(cmd *cobra.Command) *pflag.FlagSet {
	flags := pflag.NewFlagSet("config", pflag.ContinueOnError)

	add := func(f *pflag.Flag) {
		if strings.Contains(f.Name, ".") && flags.Lookup(f.Name) == nil {
			flags.AddFlag(f)
		}
	}
	cmd.InheritedFlags().VisitAll(add)
	cmd.Flags().VisitAll(add)

	return flags
}

// Initialize Cobra root command
func NewRootCommand() (*cobra.Command, func() error) {
	defaults := config.Defaults()
	var configPath string

	cleanupLogging := func() error { return nil }

	root := &cobra.Command{
		Use:           "gitintel",
		Short:         "Run tools against Git repositories",
		SilenceErrors: true,
		SilenceUsage:  true,

		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			// Load the configuration
			cfg, err := config.Load(configPath, configFlags(cmd))
			if err != nil {
				return err
			}

			// Set the global config
			config.Current = cfg

			// Setup logging
			cleanup, err := logging.Setup(cfg.Log, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			cleanupLogging = cleanup

			slog.Debug("logging initialized", "file", cfg.Log.File)

			return nil
		},

		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}

	root.PersistentFlags().StringVar(
		&configPath,
		"config",
		"",
		"Configuration file (otherwise search the current directory)",
	)

	// Flags that override configuration are named after their key, with dots.
	root.PersistentFlags().String(
		"log.level",
		defaults.Log.Level,
		"Log level: debug, info, warn, or error",
	)

	root.AddCommand(&cobra.Command{
		Use:   "config",
		Short: "Print the effective configuration as JSON",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			encoder := json.NewEncoder(cmd.OutOrStdout())
			encoder.SetIndent("", "  ")
			return encoder.Encode(config.Current)
		},
	})

	root.AddCommand(clonecmd.NewCommand())
	root.AddCommand(workspacecmd.NewCommand())
	root.AddCommand(scccmd.NewCommand())
	root.AddCommand(gitleakscmd.NewCommand())
	root.AddCommand(toolscmd.NewCommand())
	root.AddCommand(runscmd.NewCommand())
	root.AddCommand(gitsizer.NewCommand())
	root.AddCommand(opengrepcmd.NewCommand())
	root.AddCommand(osvscannercmd.NewCommand())
	root.AddCommand(trivycmd.NewCommand())
	root.AddCommand(reconcmd.NewCommand())
	root.AddCommand(sbomcmd.NewCommand())
	root.AddCommand(selfcmd.NewCommand())
	root.AddCommand(grantcmd.NewCommand())

	return root, func() error {
		return cleanupLogging()
	}
}
