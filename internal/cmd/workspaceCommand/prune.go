package workspacecmd

import (
	"errors"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"ingit.dev/redjax/go-gitintel/internal/config"
	"ingit.dev/redjax/go-gitintel/internal/humanduration"
	"ingit.dev/redjax/go-gitintel/internal/humansize"
	"ingit.dev/redjax/go-gitintel/internal/services/workspace"
)

func newPruneCommand() *cobra.Command {
	var (
		maxAge  string
		maxSize string
		keep    int
		all     bool
		dryRun  bool
	)

	command := &cobra.Command{
		Use:   "prune",
		Short: "Remove cached workspaces that are old, or over a size or count limit",
		Long: "Remove cached workspaces to reclaim disk space. A workspace is removed " +
			"if any rule selects it, least recently used first.\n" +
			"Choose at least one of --max-age, --max-size, or --keep, or use --all " +
			"to remove every workspace. --all cannot be combined with the other rules.\n" +
			"Use --dry-run to see what would be removed. A workspace that is in use " +
			"by a running command is skipped.\n\n" +
			"Ages: a number and a unit - s, m (minutes), h, d, w, mo (30 days), y (365 days), " +
			"for example 30m, 12h, 3d, 4w, 6mo, or 1d12h.\n" +
			"Sizes: a number and a unit - B, KB, MB, GB, TB (all binary), for example 500MB or 20GiB.",
		Example: "  gitintel workspace prune --max-age 30d --dry-run\n" +
			"  gitintel workspace prune --max-size 20GiB\n" +
			"  gitintel workspace prune --max-age 4w --keep 20 --max-size 10GiB\n" +
			"  gitintel workspace prune --all",
		Args: cobra.NoArgs,

		RunE: func(cmd *cobra.Command, _ []string) error {
			options := workspace.PruneOptions{DryRun: dryRun, All: all}

			if cmd.Flags().Changed("max-age") {
				age, err := humanduration.Parse(maxAge)
				if err != nil {
					return fmt.Errorf("--max-age: %w", err)
				}
				options.MaxAge = age
			}

			if cmd.Flags().Changed("max-size") {
				size, err := humansize.Parse(maxSize)
				if err != nil {
					return fmt.Errorf("--max-size: %w", err)
				}
				options.MaxSize = size
			}

			if cmd.Flags().Changed("keep") {
				if keep < 0 {
					return errors.New("--keep must not be negative")
				}
				options.Keep = &keep
			}

			service, err := workspace.New(config.Current.Workspace.Root)
			if err != nil {
				return err
			}

			result, err := service.Prune(cmd.Context(), options)
			if len(result.Items) == 0 && err != nil {
				return err
			}

			printPrune(cmd.OutOrStdout(), result, dryRun, time.Now())
			return err
		},
	}

	command.Flags().StringVar(&maxAge, "max-age", "",
		"Remove workspaces not used for this long (for example 30m, 12h, 3d, 4w, 6mo)")
	command.Flags().StringVar(&maxSize, "max-size", "",
		"Remove least recently used workspaces until the total size is at most this (for example 20GiB)")
	command.Flags().IntVar(&keep, "keep", 0,
		"Keep only this many of the most recently used workspaces")
	command.Flags().BoolVar(&dryRun, "dry-run", false,
		"Show what would be removed without removing anything")
	command.Flags().BoolVar(&all, "all", false,
		"Remove every workspace that is not in use")
	command.MarkFlagsMutuallyExclusive("all", "max-age", "max-size", "keep")

	return command
}

func printPrune(out io.Writer, result workspace.PruneResult, dryRun bool, now time.Time) {
	if len(result.Items) == 0 {
		fmt.Fprintf(out, "Nothing to prune: %d workspace(s) kept, %s in total.\n",
			result.Kept, humansize.Format(result.TotalBefore))
		return
	}

	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "STATUS\tID\tREPOSITORY\tREF\tLAST USED\tSIZE\tREASON")

	for _, item := range result.Items {
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			item.Status,
			item.Entry.ID[:12],
			item.Entry.RepositoryLabel,
			item.Entry.Ref,
			ago(now.Sub(item.Entry.RefreshedAt)),
			humansize.Format(item.Size),
			item.Reason,
		)
	}
	_ = table.Flush()

	for _, item := range result.Items {
		if item.Err != nil {
			fmt.Fprintf(out, "failed %s: %v\n", item.Entry.ID[:12], item.Err)
		}
	}

	verb := "Removed"
	if dryRun {
		verb = "Would remove"
	}

	fmt.Fprintf(out, "\n%s %d workspace(s), freeing %s (%s -> %s). %d kept.\n",
		verb,
		result.Pruned(),
		humansize.Format(result.Freed()),
		humansize.Format(result.TotalBefore),
		humansize.Format(result.TotalAfter()),
		result.Kept,
	)
}

func ago(age time.Duration) string {
	switch {
	case age < time.Minute:
		return "just now"
	case age < time.Hour:
		return fmt.Sprintf("%dm ago", int(age.Minutes()))
	case age < humanduration.Day:
		return fmt.Sprintf("%dh ago", int(age.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(age/humanduration.Day))
	}
}
