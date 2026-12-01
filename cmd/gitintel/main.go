package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"

	"ingit.dev/redjax/go-gitintel/cmd"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func run() (err error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	root, cleanup := cmd.NewRootCommand()
	root.Version = version
	root.SetVersionTemplate(
		fmt.Sprintf("gitintel %s (commit %s, built %s)\n", version, commit, date),
	)

	defer func() {
		if closeErr := cleanup(); closeErr != nil {
			err = errors.Join(
				err,
				fmt.Errorf("close logging: %w", closeErr),
			)
		}
	}()

	return root.ExecuteContext(ctx)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "gitintel:", err)
		os.Exit(1)
	}
}
