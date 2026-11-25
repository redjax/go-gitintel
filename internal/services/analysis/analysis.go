package analysis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"time"

	"ingit.dev/redjax/go-gitintel/internal/services/workspace"
)

type checkoutRequest struct {
	WorkspaceRoot string
	Repository    string
	Ref           string
}

// withCheckout prepares a workspace and holds its lock until fn returns.
func withCheckout(
	ctx context.Context,
	req checkoutRequest,
	fn func(*workspace.Checkout) error,
) (err error) {
	workspaces, err := workspace.New(req.WorkspaceRoot)
	if err != nil {
		return err
	}

	checkout, err := workspaces.Prepare(ctx, req.Repository, req.Ref)
	if err != nil {
		return fmt.Errorf("prepare workspace: %w", err)
	}

	defer func() {
		if closeErr := checkout.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("release workspace: %w", closeErr))
		}
	}()

	return fn(checkout)
}

// runCommand runs an executable and returns its exit code. A nonzero exit
// is not an error here; each tool decides what its exit codes mean.
// Failing to start, or cancellation, is an error.
func runCommand(
	ctx context.Context,
	executable string,
	dir string,
	args []string,
	stdout io.Writer,
	stderr io.Writer,
) (int, error) {
	command := exec.CommandContext(ctx, executable, args...)
	command.Dir = dir
	command.Stdout = stdout
	command.Stderr = stderr
	command.WaitDelay = 5 * time.Second

	err := command.Run()
	if err == nil {
		return 0, nil
	}

	if ctx.Err() != nil {
		return -1, ctx.Err()
	}

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), nil
	}

	return -1, err
}
