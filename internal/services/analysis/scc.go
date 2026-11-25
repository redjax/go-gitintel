package analysis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"ingit.dev/redjax/go-gitintel/internal/services/tools"
	"ingit.dev/redjax/go-gitintel/internal/services/workspace"
)

const (
	SCCFormatTabular = "tabular"
	SCCFormatJSON    = "json"
)

type SCCOptions struct {
	WorkspaceRoot string
	Repository    string
	Ref           string

	// Executable is tools.scc.path. It overrides everything else.
	Executable string

	// Format is SCCFormatTabular or SCCFormatJSON.
	Format string

	Stdout io.Writer
	Stderr io.Writer

	Version     string // tools.scc.version; empty means the latest release
	ToolsDir    string // tools.dir
	AutoInstall bool   // tools.auto_install
}

type SCCResult struct {
	WorkspacePath string
	Commit        string
	Duration      time.Duration
}

// RunSCC prepares a checkout and keeps its workspace lock held until scc exits.
func RunSCC(ctx context.Context, options SCCOptions) (SCCResult, error) {
	if err := ctx.Err(); err != nil {
		return SCCResult{}, err
	}

	if err := options.validate(); err != nil {
		return SCCResult{}, err
	}

	// Resolve before changing the subprocess working directory, so relative
	// paths refer to the caller's directory.
	executable, err := tools.Resolve(ctx, tools.Request{
		Spec:        tools.SCC,
		Executable:  options.Executable,
		Version:     options.Version,
		Dir:         options.ToolsDir,
		AutoInstall: options.AutoInstall,
	})
	if err != nil {
		return SCCResult{}, err
	}

	var result SCCResult

	err = withCheckout(ctx, checkoutRequest{
		WorkspaceRoot: options.WorkspaceRoot,
		Repository:    options.Repository,
		Ref:           options.Ref,
	}, func(checkout *workspace.Checkout) error {
		slog.Info(
			"running scc",
			"workspace", checkout.Path,
			"commit", checkout.Commit,
			"format", options.Format,
		)

		started := time.Now()

		code, err := runCommand(
			ctx,
			executable,
			checkout.Path,
			[]string{"--format", options.Format, "."},
			options.Stdout,
			options.Stderr,
		)
		if err != nil {
			return fmt.Errorf("execute scc: %w", err)
		}
		if code != 0 {
			return fmt.Errorf("scc exited with status %d", code)
		}

		result = SCCResult{
			WorkspacePath: checkout.Path,
			Commit:        checkout.Commit,
			Duration:      time.Since(started),
		}

		slog.Info("scc completed", "commit", checkout.Commit, "duration", result.Duration)
		return nil
	})

	return result, err
}

func (o SCCOptions) validate() error {
	switch o.Format {
	case SCCFormatTabular, SCCFormatJSON:
	default:
		return fmt.Errorf(
			"scc format must be %q or %q", SCCFormatTabular, SCCFormatJSON,
		)
	}

	if o.Stdout == nil || o.Stderr == nil {
		return errors.New("scc output writers are required")
	}

	return nil
}
