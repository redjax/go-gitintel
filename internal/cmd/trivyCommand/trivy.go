package trivycmd

import (
	"time"

	"ingit.dev/redjax/go-gitintel/internal/config"
	"ingit.dev/redjax/go-gitintel/internal/services/analysis"

	"github.com/spf13/cobra"
)

func NewCommand() *cobra.Command {
	var ref string
	var format string
	var output string
	var scanners []string
	var severity []string
	var failOnFindings bool
	var ignoreUnfixed bool
	var includeDevDeps bool
	var ignoreStatus []string
	var skipDirs []string
	var skipFiles []string
	var offline bool
	var timeout time.Duration
	var configFile string
	var ignoreFile string
	var secretConfig string
	var useRepoConfig bool

	command := &cobra.Command{
		Use:   "trivy <repository>",
		Short: "Scan a repository for vulnerabilities, secrets, and misconfigurations with trivy",
		Long: "Clone or refresh a repository in the workspace cache, " +
			"then run trivy against it.\n" +
			"Cached local changes, untracked files, and ignored files " +
			"are discarded before analysis.\n" +
			"Use --output to write the report to a file (for example " +
			"--format sarif --output trivy.sarif).\n" +
			"Use --fail-on-findings to exit with an error when trivy finds " +
			"something; the report is still written.\n" +
			"Configuration files inside the scanned repository (trivy.yaml, " +
			".trivyignore, trivy-secret.yaml) are ignored unless " +
			"--use-repo-config is set.",
		Args: cobra.ExactArgs(1),

		RunE: func(cmd *cobra.Command, args []string) error {
			_, err := analysis.RunTrivy(
				cmd.Context(),
				analysis.TrivyOptions{
					WorkspaceRoot:  config.Current.Workspace.Root,
					Repository:     args[0],
					Ref:            ref,
					Format:         format,
					Output:         output,
					Scanners:       scanners,
					Severity:       severity,
					FailOnFindings: failOnFindings,
					IgnoreUnfixed:  ignoreUnfixed,
					IncludeDevDeps: includeDevDeps,
					IgnoreStatus:   ignoreStatus,
					SkipDirs:       skipDirs,
					SkipFiles:      skipFiles,
					Offline:        offline,
					Timeout:        timeout,
					ConfigFile:     configFile,
					IgnoreFile:     ignoreFile,
					SecretConfig:   secretConfig,
					UseRepoConfig:  useRepoConfig,
					RunsDir:        config.RunsDir(),
					Stdout:         cmd.OutOrStdout(),
					Stderr:         cmd.ErrOrStderr(),

					Executable:  config.Current.Tools.Trivy.Path,
					Version:     config.Current.Tools.Trivy.Version,
					ToolsDir:    config.Current.Tools.Dir,
					AutoInstall: config.Current.Tools.AutoInstall,
				},
			)

			return err
		},
	}

	command.Flags().StringVar(&ref, "ref", "HEAD",
		"Remote ref: HEAD, refs/heads/<branch>, or refs/tags/<tag>")
	command.Flags().StringVar(&format, "format", analysis.TrivyFormatTable,
		"Output format: table, json, sarif, cyclonedx, spdx, spdx-json, or github")
	command.Flags().StringVar(&output, "output", "",
		"Write the report to this file instead of stdout")
	command.Flags().StringSliceVar(&scanners, "scanners", nil,
		"Scanners to run: vuln, secret, misconfig, license (default vuln,secret,misconfig)")
	command.Flags().StringSliceVar(&severity, "severity", nil,
		"Severities to report: UNKNOWN, LOW, MEDIUM, HIGH, CRITICAL (default all)")
	command.Flags().BoolVar(&failOnFindings, "fail-on-findings", true,
		"Exit with an error when trivy reports findings (the report is still written)")
	command.Flags().BoolVar(&ignoreUnfixed, "ignore-unfixed", false,
		"Hide vulnerabilities that have no fix yet")
	command.Flags().BoolVar(&includeDevDeps, "include-dev-deps", false,
		"Include development dependencies in the scan")
	command.Flags().StringSliceVar(&ignoreStatus, "ignore-status", nil,
		"Hide vulnerabilities with these statuses: unknown, not_affected, affected, fixed, "+
			"under_investigation, will_not_fix, fix_deferred, end_of_life")
	command.Flags().StringArrayVar(&skipDirs, "skip-dirs", nil,
		"Directory glob to skip (repeatable)")
	command.Flags().StringArrayVar(&skipFiles, "skip-files", nil,
		"File glob to skip (repeatable)")
	command.Flags().BoolVar(&offline, "offline", false,
		"Do not update trivy's vulnerability database or checks (they must already be cached)")
	command.Flags().DurationVar(&timeout, "timeout", 0,
		"Time limit for the trivy scan, such as 10m (default: trivy's own, 5m)")
	command.Flags().StringVar(&configFile, "trivy-config", "",
		"Trivy config file to use (default: ignore any config in the repository)")
	command.Flags().StringVar(&ignoreFile, "trivy-ignorefile", "",
		"Trivy ignore file to use (default: ignore any .trivyignore in the repository)")
	command.Flags().StringVar(&secretConfig, "trivy-secret-config", "",
		"Trivy secret-scanning config to use (default: ignore any trivy-secret.yaml in the repository)")
	command.Flags().BoolVar(&useRepoConfig, "use-repo-config", false,
		"Let trivy read trivy.yaml, .trivyignore, and trivy-secret.yaml from the scanned repository")

	return command
}
