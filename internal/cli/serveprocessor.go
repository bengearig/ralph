package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"

	"github.com/bengearig/ralph/internal/api"
	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/processor"
	"github.com/bengearig/ralph/internal/publicerr"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/webhook"
)

// serverPassLimit is how many projects are processed at once.
const serverPassLimit = 8

// serverProcessor runs the processor and the card jobs of every project of a
// server's database.
type serverProcessor struct {
	st       store.Store
	log      *slog.Logger
	interval time.Duration
	// build makes the processor of one project.
	build func(p domain.Project) (*projectProcessor, error)
	// slots bounds the passes running at once. Waiting senders are served in
	// order, so projects take turns.
	slots  chan struct{}
	passes sync.WaitGroup
	// jobSlots bounds the card jobs running at once, apart from the passes so
	// that a long job delays no delivery.
	jobSlots chan struct{}
	jobLease time.Duration

	mu         sync.Mutex
	processors map[int64]*projectProcessor
	// registered holds the IDs of the projects whose consumers are marked; an
	// ID is never used twice.
	registered sync.Map
}

type projectProcessor struct {
	proc *processor.Processor
	app  *app
	// busy and jobBusy are guarded by serverProcessor.mu; a project has one
	// pass and one card job at a time.
	busy, jobBusy bool
}

func (b *builder) newServerProcessor(st store.Store, cfg *config.Config, log *slog.Logger, services *appservice.Factory) *serverProcessor {
	sender := webhook.NewSender()
	return &serverProcessor{
		st:       st,
		log:      log,
		interval: cfg.Processor.Interval,
		build: func(p domain.Project) (*projectProcessor, error) {
			svc, err := services.Service(p.ID, domain.Principal{})
			if err != nil {
				return nil, err
			}
			a := &app{cfg: cfg, rt: b.rt, log: log.With("project", p.Slug), sender: sender}
			a.useLocal(svc, st, store.ImplicitProject{Project: p})
			for _, o := range b.appOptions() {
				o(a)
			}
			// The API's index status sends recorded errors to clients.
			proc, err := a.newProcessor(services.Index(), clientIndexError)
			if err != nil {
				return nil, err
			}
			return &projectProcessor{proc: proc, app: a}, nil
		},
		slots:      make(chan struct{}, serverPassLimit),
		jobSlots:   make(chan struct{}, serverPassLimit),
		jobLease:   cmp.Or(b.cardJobLease, defaultCardJobLease),
		processors: map[int64]*projectProcessor{},
	}
}

func clientIndexError(err error) string {
	if !publicerr.Is(err) {
		return publicerr.MessageInternal
	}
	return publicerr.Message(err)
}

// run processes every project and its card jobs each interval until ctx is
// done. No item is started after that; those in hand have grace to finish
// before they are cut off, which is an error. It returns only once every pass
// and job has.
func (s *serverProcessor) run(ctx context.Context, grace time.Duration) error {
	work, cut := context.WithCancel(context.WithoutCancel(ctx))
	defer cut()
	tick := time.NewTicker(s.interval)
	defer tick.Stop()
	for ctx.Err() == nil {
		s.startPasses(ctx, work)
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		s.passes.Wait()
	}()
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
		select {
		case <-done:
			return nil
		default:
		}
	}
	cut()
	<-done
	return fmt.Errorf("processing still running after server.shutdown_timeout (%s) was cut off: %w", grace, context.DeadlineExceeded)
}

// startPasses starts a pass for each project that has none running. Passes start
// until ctx is done and work under work.
func (s *serverProcessor) startPasses(ctx, work context.Context) {
	projects, err := s.st.ListProjects(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Error("listing the projects to process failed", "error", err)
		}
		return
	}
	listed := make(map[int64]bool, len(projects))
	for _, p := range projects {
		listed[p.ID] = true
		entry, err := s.processor(p)
		if err != nil {
			s.log.Error("building the processor failed", "project", p.Slug, "error", err)
			continue
		}
		s.mu.Lock()
		idle, noJob := !entry.busy, !entry.jobBusy
		entry.busy, entry.jobBusy = true, true
		s.mu.Unlock()
		if idle {
			s.passes.Go(func() { s.process(ctx, work, p, entry) })
		}
		if noJob {
			s.passes.Go(func() { s.runCardJobs(ctx, work, p, entry) })
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id := range s.processors {
		// register may add one the list predates, which is then built again.
		if !listed[id] && !s.processors[id].busy && !s.processors[id].jobBusy {
			delete(s.processors, id)
		}
	}
}

// processor returns the project's processor, building it on first use.
func (s *serverProcessor) processor(p domain.Project) (*projectProcessor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry, ok := s.processors[p.ID]; ok {
		return entry, nil
	}
	entry, err := s.build(p)
	if err != nil {
		return nil, err
	}
	s.processors[p.ID] = entry
	return entry, nil
}

// process makes passes for the project until none of its work is left over,
// giving up its slot between them.
func (s *serverProcessor) process(ctx, work context.Context, p domain.Project, entry *projectProcessor) {
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		entry.busy = false
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case s.slots <- struct{}{}:
		}
		if !s.pass(ctx, work, p, entry.proc) {
			return
		}
	}
}

// pass makes one bounded pass in the slot the caller took, frees the slot and
// reports whether work is left over. A failure is logged, never returned.
func (s *serverProcessor) pass(ctx, work context.Context, p domain.Project, proc *processor.Processor) (more bool) {
	defer func() {
		<-s.slots
		if r := recover(); r != nil {
			more = false
			s.log.Error("processing pass panicked", "project", p.Slug, "panic", r, "stack", string(debug.Stack()))
		}
	}()
	if ctx.Err() != nil {
		return false
	}
	res, err := proc.Once(work, processor.PassOptions{OneBatch: true, Stop: ctx.Done()})
	if err != nil {
		// run reports a pass it cut off.
		if work.Err() != nil {
			return false
		}
		if _, perr := s.st.GetProject(work, p.ID); errors.Is(perr, store.ErrNotFound) {
			s.log.Debug("project deleted during its processing pass", "project", p.Slug)
			return false
		}
		s.log.Error("processing pass failed", "project", p.Slug, "error", err)
		return false
	}
	return res.More
}

// register marks the consumers of the project, once, so that no event recorded
// for a new project is taken for history.
func (s *serverProcessor) register(ctx context.Context, projectID int64) error {
	if _, ok := s.registered.Load(projectID); ok {
		return nil
	}
	p, err := s.st.GetProject(ctx, projectID)
	if err != nil {
		return err
	}
	entry, err := s.processor(p)
	if err != nil {
		return err
	}
	if err := entry.proc.Register(ctx); err != nil {
		return err
	}
	s.registered.Store(projectID, true)
	return nil
}

// registering returns a factory whose services are built after their project's
// consumers are registered, and so before anything they write.
func (s *serverProcessor) registering(ctx context.Context, services api.ServiceFactory) api.ServiceFactory {
	// Requests in flight outlive a cancelled ctx.
	return registeringFactory{ctx: context.WithoutCancel(ctx), proc: s, services: services}
}

type registeringFactory struct {
	ctx      context.Context
	proc     *serverProcessor
	services api.ServiceFactory
}

func (f registeringFactory) Service(projectID int64, by domain.Principal) (*service.Service, error) {
	if err := f.proc.register(f.ctx, projectID); err != nil {
		return nil, err
	}
	return f.services.Service(projectID, by)
}
