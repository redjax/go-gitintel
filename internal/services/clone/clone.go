package clone

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"ingit.dev/redjax/go-gitintel/internal/services/workspace"
)

type Options struct {
	WorkspaceRoot string
	Repository    string
	Ref           string
}

type Result struct {
	Path   string
	Commit string
}

// Run prepares a cached checkout and releases its lock before returning.
// It is intended for the standalone clone command.
func Run(ctx context.Context, options Options) (result Result, err error) {
	service, err := workspace.New(options.WorkspaceRoot)
	if err != nil {
		return Result{}, err
	}

	checkout, err := service.Prepare(
		ctx,
		options.Repository,
		options.Ref,
	)
	if err != nil {
		return Result{}, err
	}

	defer func() {
		if closeErr := checkout.Close(); closeErr != nil {
			err = errors.Join(
				err,
				fmt.Errorf("release workspace: %w", closeErr),
			)
		}
	}()

	slog.Info(
		"repository ready",
		"path", checkout.Path,
		"commit", checkout.Commit,
	)

	return Result{
		Path:   checkout.Path,
		Commit: checkout.Commit,
	}, nil
}
