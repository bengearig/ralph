package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
)

// confirm asks prompt on standard error and proceeds only on "y" or "yes".
func confirm(rt Runtime, prompt string, yes bool) error {
	if yes {
		return nil
	}
	isTerm := rt.IsTerminal
	if isTerm == nil {
		isTerm = isCharDevice
	}
	if !isTerm(rt.In) {
		return fmt.Errorf("%w: standard input is not a terminal; pass --yes to confirm", domain.ErrInvalid)
	}
	if _, err := fmt.Fprintf(rt.Err, "%s [y/N] ", prompt); err != nil {
		return err
	}
	line, err := bufio.NewReader(rt.In).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return nil
	}
	return fmt.Errorf("%w", errs.ErrCancelled)
}

func isCharDevice(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
