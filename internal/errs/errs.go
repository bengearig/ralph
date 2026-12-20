// Package errs holds the sentinel errors that decide the process exit code.
package errs

import (
	"errors"
	"fmt"
)

var (
	// ErrNotImplemented marks a capability that exists only as a stub. It exits with code 2.
	ErrNotImplemented = errors.New("not implemented")
	// ErrNeedsHuman marks work that needs a person. It exits with code 3.
	ErrNeedsHuman = errors.New("needs a human")
	// ErrInterrupted marks a run stopped by Ctrl-C or SIGTERM. It exits with code 130 and prints nothing.
	ErrInterrupted = errors.New("interrupted")
	// ErrCancelled marks an action the user declined at a prompt. It exits with code 1.
	ErrCancelled = errors.New("cancelled")
)

// ExitError ends the process with Code and prints nothing; the command has already reported what it needs to.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("exit status %d", e.Code) }
