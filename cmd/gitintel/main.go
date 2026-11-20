package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"

	"ingit.dev/redjax/go-gitintel/cmd"
)

func run() (err error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	root, cleanup := cmd.NewRootCommand()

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
