// Package service is ralph's application layer. The CLI, and later the MCP
// servers and API, call it, so rules and views are identical for every caller.
package service

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/store"
)

// Service implements ralph's use cases for one project over a store.
type Service struct {
	store          store.Store
	log            *slog.Logger
	projectID      int64
	actor          Actor
	stallThreshold int
	loopGuard      func(ctx context.Context, action, target string, milestoneIDs []int64) error
	index          *search.Index
	searchLimit    int
	now            func() time.Time
	cardProvider   string
	cardKinds      map[domain.Kind]bool
	// cardCanceledStatus is where a reconcile moves orphans.
	cardCanceledStatus string
	storeID            string
	takenStoreIDs      func() (map[string]bool, error)
	newStoreID         func() (string, error)
	loopScope          *LoopScope
	// implicitOK lets the own* checks see implicit initiatives and their
	// milestones; see WithImplicit.
	implicitOK bool
	// inTx is set on a Service bound to a transaction.
	inTx bool
	// shownSlugs maps the placeholder slugs of a plan being applied to the
	// slugs events show in their place.
	shownSlugs map[string]string
}

// Actor is the principal a Service acts for; the zero value is local use.
type Actor struct {
	ID   int64
	Name string
}

// Options configures a Service.
type Options struct {
	// ProjectID is the project every operation is scoped to; it must be non-zero.
	ProjectID int64
	// Actor is recorded on every event the service writes.
	Actor Actor
	// Log receives diagnostics; nil discards them.
	Log *slog.Logger
	// StallThreshold is the number of consecutive failed iterations after which
	// IN_PROGRESS to TODO becomes BLOCKED; zero disables it.
	StallThreshold int
	// LoopGuard is called before archive, unarchive and delete of anything that
	// touches milestones; nil means no guard.
	LoopGuard func(ctx context.Context, action, target string, milestoneIDs []int64) error
	// Index chunks and embeds text on every write; nil turns indexing off.
	Index *search.Index
	// SearchLimit is the number of hits a search returns when it names no
	// limit; zero means 10.
	SearchLimit int
	// Now is the clock for index inbox times; nil means time.Now.
	Now func() time.Time
	// CardProvider names the configured task manager provider; empty means
	// none, and no card is shown.
	CardProvider string
	// CardKinds lists the kinds that get a card.
	CardKinds []string
	// CardCanceledStatus is task_manager.jira.canceled_status, which applying a
	// reconcile needs.
	CardCanceledStatus string
	// StoreID is task_manager.store_id, already normalised; empty falls back
	// to the identifier kept in the store.
	StoreID string
	// TakenStoreIDs returns the identifiers a new store identifier must not
	// take; nil means none.
	TakenStoreIDs func() (map[string]bool, error)
	// GenerateStoreID replaces store.GenerateStoreID when set.
	GenerateStoreID func() (string, error)
	// LoopScope limits what may be created; nil, outside a loop's agent
	// session, limits nothing.
	LoopScope *LoopScope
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
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	cardKinds := make(map[domain.Kind]bool, len(opts.CardKinds))
	for _, k := range opts.CardKinds {
		cardKinds[domain.Kind(k)] = true
	}
	return &Service{
		store:              st,
		log:                log,
		projectID:          opts.ProjectID,
		actor:              opts.Actor,
		stallThreshold:     opts.StallThreshold,
		loopGuard:          opts.LoopGuard,
		index:              opts.Index,
		searchLimit:        opts.SearchLimit,
		now:                now,
		cardProvider:       opts.CardProvider,
		cardKinds:          cardKinds,
		cardCanceledStatus: opts.CardCanceledStatus,
		storeID:            opts.StoreID,
		takenStoreIDs:      opts.TakenStoreIDs,
		newStoreID:         opts.GenerateStoreID,
		loopScope:          opts.LoopScope,
	}, nil
}

// Store returns the store the service is bound to.
func (s *Service) Store() store.Store { return s.store }

// WithImplicit returns a copy that can see implicit initiatives and their
// milestones. Use it only in code that works on a one-off through its task,
// never for an ID a person supplied.
func (s *Service) WithImplicit() *Service {
	c := *s
	c.implicitOK = true
	return &c
}

// InTx runs fn with a Service bound to one store transaction: if fn returns an
// error, none of its writes persist. fn must use only the Service it is given;
// the store may allow a single connection, so calls through s would wait on
// the transaction. Chunks written by fn are queued for the processor to embed.
// It is the transaction of every write, so it returns an error wrapping
// ErrArchived, without running fn, when the project is archived.
func (s *Service) InTx(ctx context.Context, fn func(tx *Service) error) error {
	return s.transaction(ctx, func(tx *Service) error {
		// A nested call joins a transaction that has already decided.
		if !s.inTx {
			if err := tx.CheckProjectWritable(ctx); err != nil {
				return err
			}
		}
		return fn(tx)
	})
}

// transaction is InTx for what an archived project still allows: the
// repository bindings, which are administration rather than plan.
func (s *Service) transaction(ctx context.Context, fn func(tx *Service) error) error {
	return s.store.InTx(ctx, func(st store.Store) error {
		inner := *s
		inner.store = st
		inner.inTx = true
		return fn(&inner)
	})
}
