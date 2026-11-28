package sbomcmd

import (
	"github.com/spf13/cobra"

	"ingit.dev/redjax/go-gitintel/internal/config"
	"ingit.dev/redjax/go-gitintel/internal/services/analysis"
)

func NewCommand() *cobra.Command {
	var (
		ref    string
		format string
		output string
	)

	command := &cobra.Command{
		Use:   "sbom <repository>",
		Short: "Generate a software bill of materials for a repository",
		Long: "Clone or refresh a repository, then generate an SBOM from its files " +
			"with Syft. The SBOM is printed to stdout unless --output is set.\n" +
			"The scan reads lockfiles and manifests in the checkout, so it works " +
			"for any language Syft supports without knowing the repository in advance.\n" +
			"Formats: cyclonedx (default), spdx, or syft-json.",
		Example: "  gitintel sbom https://github.com/example/project.git\n" +
			"  gitintel sbom https://github.com/example/project.git --format spdx --output sbom.spdx.json",
		Args: cobra.ExactArgs(1),

		RunE: func(cmd *cobra.Command, args []string) error {
			toolConfig := config.Current.Tools

			_, err := analysis.RunSBOM(cmd.Context(), analysis.SBOMOptions{
				WorkspaceRoot: config.Current.Workspace.Root,
				Repository:    args[0],
				Ref:           ref,
				Executable:    toolConfig.Syft.Path,
				Version:       toolConfig.Syft.Version,
				ToolsDir:      toolConfig.Dir,
				AutoInstall:   toolConfig.AutoInstall,
				Format:        format,
				ReportPath:    output,
				RunsDir:       config.RunsDir(),
				Stdout:        cmd.OutOrStdout(),
				Stderr:        cmd.ErrOrStderr(),
			})

			return err
		},
	}

	command.Flags().StringVar(&ref, "ref", "HEAD",
		"Remote ref: HEAD, refs/heads/<branch>, or refs/tags/<tag>")
	command.Flags().StringVar(&format, "format", analysis.SBOMFormatCycloneDX,
		"SBOM format: cyclonedx, spdx, or syft-json")
	command.Flags().StringVarP(&output, "output", "o", "",
		"Write the SBOM to this file instead of stdout")

	return command
}
