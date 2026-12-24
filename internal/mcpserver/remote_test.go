package mcpserver

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/remote"
	"github.com/bengearig/ralph/internal/search"
)

func TestRemoteErrorHints(t *testing.T) {
	t.Parallel()
	for sentinel, hint := range map[error]string{
		remote.ErrUnreachable:     "no local copy",
		remote.ErrUnauthenticated: "current key",
		remote.ErrVersionMismatch: "matching version",
	} {
		got := toolError(fmt.Errorf("asking: %w", sentinel))
		if !strings.Contains(got.Error(), hint) || !strings.Contains(got.Error(), "asking: ") {
			t.Errorf("toolError(%v) = %v, want the cause and %q", sentinel, got, hint)
		}
	}
}

func TestSearchHintNamesWhoCanIndex(t *testing.T) {
	t.Parallel()
	for _, sentinel := range []error{embed.ErrUnavailable, search.ErrNotIndexed} {
		if got := (&tools{}).searchError(sentinel).Error(); !strings.Contains(got, "index command") {
			t.Errorf("local: %q", got)
		}
		if got := (&tools{connected: true}).searchError(sentinel).Error(); !strings.Contains(got, "administrator") || strings.Contains(got, "index command") {
			t.Errorf("connected: %q", got)
		}
	}
}
