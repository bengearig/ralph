package cli

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
)

func TestConfirm(t *testing.T) {
	t.Parallel()
	terminal := func(io.Reader) bool { return true }

	t.Run("yes skips the prompt", func(t *testing.T) {
		t.Parallel()
		rt, _, errOut := testRuntime(t)
		if err := confirm(rt, "delete?", true); err != nil {
			t.Fatal(err)
		}
		if errOut.Len() != 0 {
			t.Errorf("stderr = %q, want empty", errOut.String())
		}
	})
	t.Run("non-terminal input needs --yes", func(t *testing.T) {
		t.Parallel()
		rt, _, _ := testRuntime(t)
		rt.In = strings.NewReader("y\n")
		err := confirm(rt, "delete?", false)
		if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "--yes") {
			t.Errorf("err = %v, want ErrInvalid mentioning --yes", err)
		}
	})
	for _, tc := range []struct {
		name, input string
		ok          bool
	}{
		{"y", "y\n", true},
		{"YES", "YES\n", true},
		{"n", "n\n", false},
		{"empty", "\n", false},
		{"end of input", "", false},
	} {
		t.Run("terminal "+tc.name, func(t *testing.T) {
			t.Parallel()
			rt, out, errOut := testRuntime(t)
			rt.In = strings.NewReader(tc.input)
			rt.IsTerminal = terminal
			err := confirm(rt, "delete?", false)
			if tc.ok && err != nil {
				t.Errorf("err = %v, want nil", err)
			}
			if !tc.ok && !errors.Is(err, errs.ErrCancelled) {
				t.Errorf("err = %v, want ErrCancelled", err)
			}
			if !strings.Contains(errOut.String(), "delete?") || out.Len() != 0 {
				t.Errorf("prompt on stderr = %q, stdout = %q", errOut.String(), out.String())
			}
		})
	}
}
