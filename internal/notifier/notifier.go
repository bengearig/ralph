// Package notifier is the port that outward-delivery adapters implement, and
// the adapter that lets the processor drive one.
package notifier

import (
	"context"
	"fmt"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/processor"
)

// Notifier delivers events outside ralph.
type Notifier interface {
	// Name is the consumer name kept on delivery rows; it must not be empty.
	Name() string
	// Types lists the event types the notifier receives; empty means every type.
	Types() []event.Type
	// Notify delivers one event. An error is recorded and retried with backoff.
	Notify(ctx context.Context, e event.Event) error
}

type handler struct{ n Notifier }

func (h handler) Name() string        { return h.n.Name() }
func (h handler) Types() []event.Type { return h.n.Types() }

func (h handler) Handle(ctx context.Context, e event.Event) error { return h.n.Notify(ctx, e) }

// Handler adapts n to a processor handler that forwards to it unchanged.
func Handler(n Notifier) processor.Handler { return handler{n} }

// Handlers adapts each notifier in order. It refuses a nil notifier, an empty
// name and a duplicate name.
func Handlers(ns []Notifier) ([]processor.Handler, error) {
	hs := make([]processor.Handler, 0, len(ns))
	seen := make(map[string]bool, len(ns))
	for i, n := range ns {
		if n == nil {
			return nil, fmt.Errorf("%w: notifier %d is nil", domain.ErrInvalid, i)
		}
		name := n.Name()
		if name == "" {
			return nil, fmt.Errorf("%w: notifier %d has an empty name", domain.ErrInvalid, i)
		}
		if seen[name] {
			return nil, fmt.Errorf("%w: duplicate notifier name %q", domain.ErrInvalid, name)
		}
		seen[name] = true
		hs = append(hs, Handler(n))
	}
	return hs, nil
}
