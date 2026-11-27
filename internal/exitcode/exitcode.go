// Package exitcode defines the process exit codes and maps errors onto them.
package exitcode

import (
	"context"
	"errors"
)

const (
	OK          = 0
	Failure     = 1
	Findings    = 2
	Interrupted = 130
)

// ErrFindings marks a scan that completed and reported findings.
var ErrFindings = errors.New("findings reported")

type findingsError struct{ message string }

func (e *findingsError) Error() string { return e.message }
func (e *findingsError) Unwrap() error { return ErrFindings }

// NewFindings returns an error with the given message that maps to Findings.
func NewFindings(message string) error {
	return &findingsError{message: message}
}

// For maps an error returned by a command onto an exit code.
func For(err error) int {
	switch {
	case err == nil:
		return OK
	case errors.Is(err, ErrFindings):
		return Findings
	case errors.Is(err, context.Canceled):
		return Interrupted
	default:
		return Failure
	}
}
