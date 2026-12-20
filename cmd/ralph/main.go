package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/mattn/go-isatty"

	"github.com/bengearig/ralph/internal/cli"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/names"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx)
	stop()
	code, print := exitCode(err)
	if print {
		fmt.Fprintf(os.Stderr, "%s: %v\n", names.Binary, err)
	}
	os.Exit(code)
}

func run(ctx context.Context) error {
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	rt := cli.Runtime{
		In:        os.Stdin,
		Out:       os.Stdout,
		Err:       os.Stderr,
		Environ:   os.Environ(),
		WorkDir:   wd,
		ConfigDir: os.UserConfigDir,

		ErrIsTerminal: isTerminalFile(os.Stderr),
		OutIsTerminal: isTerminalFile(os.Stdout),
		OutSize:       stdoutSize,
	}
	return cli.Execute(ctx, rt, os.Args[1:])
}

// isTerminalFile reports whether f is an interactive terminal, including a Cygwin or MSYS pty.
func isTerminalFile(f *os.File) bool {
	fd := f.Fd()
	return isatty.IsTerminal(fd) || isatty.IsCygwinTerminal(fd)
}

// exitCode maps an error to the process exit code and whether to print it.
func exitCode(err error) (code int, print bool) {
	var exit *errs.ExitError
	switch {
	case err == nil:
		return 0, false
	case errors.As(err, &exit):
		return exit.Code, false
	case errors.Is(err, errs.ErrInterrupted):
		return 130, false
	case errors.Is(err, errs.ErrNotImplemented):
		return 2, true
	case errors.Is(err, errs.ErrNeedsHuman):
		return 3, true
	default:
		return 1, true
	}
}
