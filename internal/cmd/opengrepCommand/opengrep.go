package opengrepcmd

import (
	"errors"

	"github.com/spf13/cobra"

	"ingit.dev/redjax/go-gitintel/internal/config"
	"ingit.dev/redjax/go-gitintel/internal/services/analysis"
)

func NewCommand() *cobra.Command {
	var (
		ref            string
		rules          []string
		repoRules      []string
		ignoreFile     string
		useRepoIgnore  bool
		format         string
		output         string
		failOnFindings bool
	)

	command := &cobra.Command{
		Use:   "opengrep <repository>",
		Short: "Scan a repository's source code with opengrep",
		Long: "Clone or refresh a repository, then scan its source code with opengrep.\n" +
			"Rules are required, and gitintel bundles none: pass --rules, or set " +
			"tools.opengrep.rules. A source is a file, a directory, an https URL, " +
			"git+URL#ref, or a registry pack. Check the license of any rules you use. " +
			"`--rules auto` asks the Semgrep registry to choose rules and sends it " +
			"the project URL.\n" +
			"By default nothing in the repository influences the scan: its " +
			".semgrepignore files and nosem comments are ignored, and its own rule " +
			"files are not loaded. Opt in with --use-repo-ignore or --repo-rules.\n" +
			"Opengrep's built-in ignore list (node_modules, vendor, build, test, " +
			"tests) still applies unless the repository has a .semgrepignore and " +
			"--use-repo-ignore is set. --ignore-file adds patterns to it.",
		Example: "  gitintel opengrep https://github.com/example/project.git --rules ./rules\n" +
			"  gitintel opengrep https://github.com/example/project.git --rules ./rules --ignore-file ignore.txt --format sarif -o report.sarif\n" +
			"  gitintel opengrep https://github.com/example/project.git --repo-rules .semgrep --use-repo-ignore",
		Args: cobra.ExactArgs(1),

		RunE: func(cmd *cobra.Command, args []string) error {
			toolConfig := config.Current.Tools
			settings := toolConfig.Opengrep

			if len(rules) == 0 && settings.Rules != "" {
				rules = []string{settings.Rules}
			}
			if ignoreFile == "" {
				ignoreFile = settings.IgnoreFile
			}

			result, err := analysis.RunOpengrep(cmd.Context(), analysis.OpengrepOptions{
				WorkspaceRoot: config.Current.Workspace.Root,
				Repository:    args[0],
				Ref:           ref,
				Executable:    settings.Path,
				Version:       settings.Version,
				ToolsDir:      toolConfig.Dir,
				AutoInstall:   toolConfig.AutoInstall,
				Rules:         rules,
				RepoRules:     repoRules,
				IgnoreFile:    ignoreFile,
				UseRepoIgnore: useRepoIgnore,
				Format:        format,
				ReportPath:    output,
				RunsDir:       config.RunsDir(),
				Stdout:        cmd.OutOrStdout(),
				Stderr:        cmd.ErrOrStderr(),
			})
			if err != nil {
				return err
			}

			if failOnFindings && result.Findings {
				return errors.New("opengrep reported findings")
			}

			return nil
		},
	}

	command.Flags().StringVar(&ref, "ref", "HEAD",
		"Remote ref: HEAD, refs/heads/<branch>, or refs/tags/<tag>")
	command.Flags().StringArrayVar(&rules, "rules", nil,
		"Rule source: file, directory, https URL, git+URL#ref, or registry pack (repeatable; default: tools.opengrep.rules)")
	command.Flags().StringArrayVar(&repoRules, "repo-rules", nil,
		"Rule file or directory inside the repository, relative to its root (repeatable)")
	command.Flags().StringVar(&ignoreFile, "ignore-file", "",
		"File of gitignore-style patterns to skip (default: tools.opengrep.ignore_file)")
	command.Flags().BoolVar(&useRepoIgnore, "use-repo-ignore", false,
		"Honor the repository's .semgrepignore files and nosem comments")
	command.Flags().StringVar(&format, "format", analysis.OpengrepFormatText,
		"Output format: text, json, or sarif")
	command.Flags().StringVarP(&output, "output", "o", "",
		"Write the report to this file instead of stdout")
	command.Flags().BoolVar(&failOnFindings, "fail-on-findings", true,
		"Exit with an error when opengrep reports findings")

	return command
}
