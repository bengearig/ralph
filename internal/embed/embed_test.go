package embed_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/embed/fake"
)

var _ embed.Embedder = (*fake.Embedder)(nil)

func TestEmbedderContract(t *testing.T) {
	t.Parallel()
	if !errors.Is(fmt.Errorf("x: %w", embed.ErrUnavailable), embed.ErrUnavailable) {
		t.Error("wrapped ErrUnavailable does not match")
	}
	if got := embed.ErrUnavailable.Error(); got != "embedding provider unavailable" {
		t.Errorf("message = %q", got)
	}
}
