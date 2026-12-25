package publicerr

import (
	"errors"
	"fmt"
	"testing"

	"github.com/bengearig/ralph/internal/embed"
)

type privateError struct{}

func (privateError) Error() string         { return "secret" }
func (privateError) PublicMessage() string { return "safe" }

// hidingError does not repeat the text of the error it wraps.
type hidingError struct{ error }

func (e hidingError) Error() string { return "other text" }
func (e hidingError) Unwrap() error { return e.error }

func TestMessage(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		err  error
		want string
	}{
		"no private part":   {fmt.Errorf("embedding: %w", embed.ErrUnavailable), "embedding: embedding provider unavailable"},
		"private":           {privateError{}, "safe"},
		"wrapped":           {fmt.Errorf("%w: query: %w (hint)", embed.ErrUnavailable, privateError{}), "embedding provider unavailable: query: safe (hint)"},
		"text not repeated": {fmt.Errorf("query: %w", hidingError{privateError{}}), "safe"},
		"joined first":      {errors.Join(privateError{}, errors.New("more")), "safe\nmore"},
	} {
		if got := Message(tt.err); got != tt.want {
			t.Errorf("%s: Message = %q, want %q", name, got, tt.want)
		}
	}
}
