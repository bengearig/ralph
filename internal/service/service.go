// Package service is ralph's application layer. The CLI, and later the MCP
// servers and API, call it, so rules and views are identical for every caller.
package service

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

// Service implements ralph's use cases for one project over a store.
type Service struct {
	store          store.Store
	log            *slog.Logger
	projectID      int64
	stallThreshold int
	loopGuard      func(ctx context.Context, action, target string, milestoneIDs []int64) error
}

// Options configures a Service.
type Options struct {
	// ProjectID is the project every operation is scoped to; it must be non-zero.
	ProjectID int64
	// Log receives diagnostics; nil discards them.
	Log *slog.Logger
	// StallThreshold is the number of consecutive failed iterations after which
	// IN_PROGRESS to TODO becomes BLOCKED; zero disables it.
	StallThreshold int
	// LoopGuard is called before archive, unarchive and delete of anything that
	// touches milestones; nil means no guard.
	LoopGuard func(ctx context.Context, action, target string, milestoneIDs []int64) error
}

// New returns a Service for opts.ProjectID. It returns an error wrapping
// domain.ErrInvalid when the project is not set.
func New(st store.Store, opts Options) (*Service, error) {
	if opts.ProjectID == 0 {
		return nil, fmt.Errorf("%w: a service needs a project", domain.ErrInvalid)
	}
	log := opts.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{
		store:          st,
		log:            log,
		projectID:      opts.ProjectID,
		stallThreshold: opts.StallThreshold,
		loopGuard:      opts.LoopGuard,
	}, nil
}

// Store returns the store the service is bound to.
func (s *Service) Store() store.Store { return s.store }

// InTx runs fn with a Service bound to one store transaction: if fn returns an
// error, none of its writes persist. fn must use only the Service it is given;
// the store may allow a single connection, so calls through s would wait on
// the transaction.
func (s *Service) InTx(ctx context.Context, fn func(tx *Service) error) error {
	return s.store.InTx(ctx, func(st store.Store) error {
		inner := *s
		inner.store = st
		return fn(&inner)
	})
}
