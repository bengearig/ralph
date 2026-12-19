package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
)

func TestParseID(t *testing.T) {
	t.Parallel()
	for _, arg := range []string{"T-12", "t-12", "12"} {
		got, err := parseID(domain.KindTask, arg)
		if err != nil || got != 12 {
			t.Errorf("parseID(%q) = %d, %v; want 12", arg, got, err)
		}
	}
	_, err := parseID(domain.KindTask, "M-3")
	if err == nil || !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "M-3") || !strings.Contains(err.Error(), "task") {
		t.Errorf("parseID(M-3) error = %v, want one naming M-3 and task", err)
	}
	for _, arg := range []string{"", "T-0", "T-x", "-4"} {
		if _, err := parseID(domain.KindTask, arg); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("parseID(%q) error = %v, want ErrInvalid", arg, err)
		}
	}
}
