package main

import (
	"errors"
	"fmt"
	"os"

	"ingit.dev/redjax/go-gitintel/cmd"
)

func run() (err error) {
	root, cleanup := cmd.NewRootCommand()

	defer func() {
		if closeErr := cleanup(); closeErr != nil {
			err = errors.Join(
				err,
				fmt.Errorf("close logging: %w", closeErr),
			)
		}
	}()

	return root.Execute()
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "gitintel:", err)
		os.Exit(1)
	}
}
