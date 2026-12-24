package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/cards"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/plansync"
	"github.com/bengearig/ralph/internal/processor"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

// backend is what an app's commands work against.
type backend struct {
	application application.Application
	// implicit is application including the hidden rows of one-offs.
	implicit application.Application
	cards    application.CardOperations
	// cardQueue is nil where card work runs in the command itself.
	cardQueue cardQueue
	planFiles application.PlanExport
	// planBase is nil in a connected clone, which does not import plan files.
	planBase plansync.SyncBase
	claims   application.Claims
	// local is nil without a database here; read it through localOnly.
	local *localBackend
}

// cardQueue queues card work that a server runs.
type cardQueue interface {
	QueueCardSync(ctx context.Context, o cards.SyncOptions) (int64, error)
	QueueCardReconcile(ctx context.Context, o cards.ReconcileOptions) (int64, error)
}

// localBackend is the project in this clone's database, for what only works there.
type localBackend struct {
	svc     *service.Service
	st      store.Store
	project store.ImplicitProject
	// proc is nil on the server, which runs its own.
	proc *processor.Processor
}

// localOnly returns the local backend, refusing when there is none.
func (b backend) localOnly() (*localBackend, error) {
	if b.local == nil {
		return nil, fmt.Errorf("%w: this needs a local database", domain.ErrInvalid)
	}
	return b.local, nil
}

// useLocal makes the database behind svc and st the app's backend.
func (a *app) useLocal(svc *service.Service, st store.Store, project store.ImplicitProject) {
	local := &localBackend{svc: svc, st: st, project: project}
	plan := localPlan{local}
	a.backend = backend{
		application: svc, implicit: svc.WithImplicit(), cards: localCards{a: a, local: local},
		planFiles: plan, planBase: plan, claims: application.NewLockFile(a.projectDir, a.cfg), local: local,
	}
}

// localCards runs card work here, over the database and the task manager.
type localCards struct {
	a     *app
	local *localBackend
}

func (c localCards) engine() (*cards.Engine, error) {
	return cards.NewEngine(cards.Engine{
		Store:        c.local.st,
		Source:       c.local.svc,
		ProviderName: c.a.cfg.TaskManager.Provider,
		Provider:     c.a.cardProviderFunc(),
		Config:       c.a.cfg.TaskManager,
		Now:          func() time.Time { return time.Now().UTC() },
		Log:          c.a.log,
	})
}

func (c localCards) SyncCards(ctx context.Context, o cards.SyncOptions) (cards.SyncReport, error) {
	engine, err := c.engine()
	if err != nil {
		return cards.SyncReport{}, err
	}
	return (&cards.Syncer{Engine: engine, Lister: c.local.svc}).Sync(ctx, o)
}

func (c localCards) ReconcileCards(ctx context.Context, o cards.ReconcileOptions) (cards.ReconcileReport, error) {
	engine, err := c.engine()
	if err != nil {
		return cards.ReconcileReport{}, err
	}
	return (&cards.Reconciler{Engine: engine, Finder: c.local.svc, Elsewhere: c.local.svc.InAnotherProject}).Reconcile(ctx, o)
}

func (c localCards) ListCardRecords(ctx context.Context, kind domain.Kind) ([]service.CardRecordView, error) {
	return c.local.svc.ListCardRecords(ctx, kind)
}

// localPlan is the plan export's side of the local database.
type localPlan struct{ local *localBackend }

func (p localPlan) PlanFiles(ctx context.Context, taken map[string]bool) (planfile.Plan, error) {
	return plansync.Files(ctx, p.local.st, p.local.project.Project.ID, nil, taken)
}

func (p localPlan) Rows(ctx context.Context) ([]store.SyncBaseRow, error) {
	return p.base().Rows(ctx)
}

func (p localPlan) Update(ctx context.Context, rows []store.SyncBaseRow, gone []store.SyncBaseKey) error {
	return p.base().Update(ctx, rows, gone)
}

func (p localPlan) base() plansync.SyncBase {
	return plansync.StoreSyncBase(p.local.st, p.local.project.Project.ID)
}
