package osvscannercmd

import (
	"errors"
	"fmt"

	"ingit.dev/redjax/go-gitintel/internal/config"
	"ingit.dev/redjax/go-gitintel/internal/services/analysis"

	"github.com/spf13/cobra"
)

func NewCommand() *cobra.Command {
	var (
		ref            string
		format         string
		output         string
		allPackages    bool
		failOnFindings bool
	)

	command := &cobra.Command{
		Use:     "osv-scanner <repository>",
		Aliases: []string{"osvscanner", "osv", "vulns"},
		Short:   "Find known vulnerabilities in a repository's dependencies",
		Long: "Clone or refresh a repository in the workspace cache, " +
			"then scan its lockfiles and manifests with osv-scanner.\n" +
			"Package names and versions are sent to osv.dev to look up vulnerabilities.",
		Args: cobra.ExactArgs(1),

		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := analysis.RunOSVScanner(
				cmd.Context(),
				analysis.OSVScannerOptions{
					WorkspaceRoot: config.Current.Workspace.Root,
					Repository:    args[0],
					Ref:           ref,
					Format:        format,
					ReportPath:    output,
					AllPackages:   allPackages,
					RunsDir:       config.RunsDir(),
					Stdout:        cmd.OutOrStdout(),
					Stderr:        cmd.ErrOrStderr(),

					Executable:  config.Current.Tools.OSVScanner.Path,
					Version:     config.Current.Tools.OSVScanner.Version,
					ToolsDir:    config.Current.Tools.Dir,
					AutoInstall: config.Current.Tools.AutoInstall,
				},
			)
			if err != nil {
				return err
			}

			if result.NoPackages {
				fmt.Fprintln(
					cmd.ErrOrStderr(),
					"osv-scanner found no supported lockfiles or manifests; this is not a clean result",
				)
				return nil
			}

			if result.Findings && failOnFindings {
				return errors.New("osv-scanner reported vulnerabilities")
			}

			return nil
		},
	}

	command.Flags().StringVar(&ref, "ref", "HEAD",
		"Remote ref: HEAD, refs/heads/<branch>, or refs/tags/<tag>")
	command.Flags().StringVar(&format, "format", analysis.OSVFormatTable,
		"Output format: table, json, markdown, or sarif")
	command.Flags().StringVar(&output, "output", "",
		"Write the output to this file instead of stdout")
	command.Flags().BoolVar(&allPackages, "all-packages", false,
		"With --format json, list every package found, not just vulnerable ones")
	command.Flags().BoolVar(&failOnFindings, "fail-on-findings", true,
		"Exit with an error when vulnerabilities are found")

	return command
}
