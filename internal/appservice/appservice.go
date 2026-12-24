// Package appservice builds application services from configuration, for local
// commands and the server alike.
package appservice

import (
	"log/slog"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed/ollama"
	"github.com/bengearig/ralph/internal/embed/vertex"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

// Options returns the service options that come from cfg, with a new search
// index. The caller sets the project and whatever depends on a checkout.
// Building them does not contact the embedder or look up its credentials.
// vertexOptions are for tests only.
func Options(cfg *config.Config, log *slog.Logger, vertexOptions ...vertex.Option) service.Options {
	idx := &search.Index{
		Chunker: search.Chunker{MaxChars: cfg.Embeddings.Chunk.MaxChars, OverlapChars: cfg.Embeddings.Chunk.OverlapChars},
		Timeout: cfg.Embeddings.Timeout,
		Log:     log,
	}
	switch cfg.Embeddings.Provider {
	case "ollama":
		idx.Embedder = ollama.FromConfig(cfg.Embeddings)
	case "vertex":
		idx.Embedder = vertex.FromConfig(cfg.Embeddings, log, vertexOptions...)
	}
	var cardProvider string
	if cfg.TaskManager.Provider != config.TaskManagerNone {
		cardProvider = cfg.TaskManager.Provider
	}
	return service.Options{
		Log:                log,
		StallThreshold:     cfg.Loop.StallThreshold,
		Index:              idx,
		SearchLimit:        cfg.Search.Limit,
		CardProvider:       cardProvider,
		CardKinds:          cfg.TaskManager.CardKinds,
		CardCanceledStatus: cfg.TaskManager.Jira.CanceledStatus,
		StoreID:            cfg.TaskManager.StoreID,
	}
}

// Factory builds the Service of any project in one store. The services share
// the store, the search index and the embedder.
type Factory struct {
	store store.Store
	opts  service.Options
}

// NewFactory returns a Factory over st. Its services have no checkout, so
// claims are their loop guard. vertexOptions are for tests only.
func NewFactory(st store.Store, cfg *config.Config, log *slog.Logger, vertexOptions ...vertex.Option) *Factory {
	opts := Options(cfg, log, vertexOptions...)
	opts.LoopGuard = service.ClaimGuard
	opts.Index.ReindexCommand = names.Binary + " server reindex --all"
	return &Factory{store: st, opts: opts}
}

// Index is the search index the factory's services share.
func (f *Factory) Index() *search.Index { return f.opts.Index }

// Service returns a new Service for the project, acting for by. The zero
// Principal records no actor.
func (f *Factory) Service(projectID int64, by domain.Principal) (*service.Service, error) {
	opts := f.opts
	opts.ProjectID = projectID
	opts.Actor = service.Actor{ID: by.ID, Name: by.Name}
	return service.New(f.store, opts)
}
