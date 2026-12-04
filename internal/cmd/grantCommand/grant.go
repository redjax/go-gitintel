package grantcmd

import (
	"ingit.dev/redjax/go-gitintel/internal/config"
	"ingit.dev/redjax/go-gitintel/internal/services/analysis"

	"github.com/spf13/cobra"
)

func NewCommand() *cobra.Command {
	var ref string
	var format string
	var output string
	var policy string
	var failOnFindings bool

	command := &cobra.Command{
		Use:   "grant <repository>",
		Short: "List and check the licenses of a repository's dependencies with grant",
		Long: "Clone or refresh a repository in the workspace cache, " +
			"then run grant against it.\n" +
			"Without a policy, the licenses found are listed and nothing is judged.\n" +
			"Use --policy (or tools.grant.policy) to check them against a grant " +
			"policy file; violations make the command fail unless " +
			"--fail-on-findings=false. The report is still written.\n" +
			"A grant config inside the scanned repository is never used.",
		Args: cobra.ExactArgs(1),

		RunE: func(cmd *cobra.Command, args []string) error {
			if policy == "" {
				policy = config.Current.Tools.Grant.Policy
			}

			_, err := analysis.RunGrant(
				cmd.Context(),
				analysis.GrantOptions{
					WorkspaceRoot:  config.Current.Workspace.Root,
					Repository:     args[0],
					Ref:            ref,
					Format:         format,
					Output:         output,
					Policy:         policy,
					FailOnFindings: failOnFindings,
					RunsDir:        config.RunsDir(),
					Stdout:         cmd.OutOrStdout(),
					Stderr:         cmd.ErrOrStderr(),

					Executable:  config.Current.Tools.Grant.Path,
					Version:     config.Current.Tools.Grant.Version,
					ToolsDir:    config.Current.Tools.Dir,
					AutoInstall: config.Current.Tools.AutoInstall,
				},
			)

			return err
		},
	}

	command.Flags().StringVar(&ref, "ref", "HEAD",
		"Remote ref: HEAD, refs/heads/<branch>, or refs/tags/<tag>")
	command.Flags().StringVar(&format, "format", analysis.GrantFormatTable,
		"Output format: table or json")
	command.Flags().StringVar(&output, "output", "",
		"Write the report to this file instead of stdout")
	command.Flags().StringVar(&policy, "policy", "",
		"Grant policy file to check licenses against (default: tools.grant.policy, or list only)")
	command.Flags().BoolVar(&failOnFindings, "fail-on-findings", true,
		"With a policy, exit with an error on violations (the report is still written)")

	return command
}
