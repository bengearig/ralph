package cli

import (
	"context"
	"errors"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"

	"github.com/bengearig/ralph/internal/api"
	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/processor"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/webhook"
)

// serverPassLimit is how many projects are processed at once.
const serverPassLimit = 8

// serverProcessor runs the processor of every project of a server's database.
type serverProcessor struct {
	st       store.Store
	log      *slog.Logger
	interval time.Duration
	// build makes the processor of one project.
	build func(p domain.Project) (*processor.Processor, error)
	// slots bounds the passes running at once. Waiting senders are served in
	// order, so projects take turns.
	slots  chan struct{}
	passes sync.WaitGroup

	mu         sync.Mutex
	processors map[int64]*projectProcessor
	// registered holds the IDs of the projects whose consumers are marked; an
	// ID is never used twice.
	registered sync.Map
}

type projectProcessor struct {
	proc *processor.Processor
	// busy is guarded by serverProcessor.mu; a project has one pass at a time.
	busy bool
}

func (b *builder) newServerProcessor(st store.Store, cfg *config.Config, log *slog.Logger, services *appservice.Factory) *serverProcessor {
	sender := webhook.NewSender()
	return &serverProcessor{
		st:       st,
		log:      log,
		interval: cfg.Processor.Interval,
		build: func(p domain.Project) (*processor.Processor, error) {
			svc, err := services.Service(p.ID, domain.Principal{})
			if err != nil {
				return nil, err
			}
			a := &app{
				svc: svc, st: st, project: store.ImplicitProject{Project: p}, cfg: cfg, rt: b.rt,
				log: log.With("project", p.Slug), sender: sender,
			}
			for _, o := range b.appOptions() {
				o(a)
			}
			return a.newProcessor(services.Index())
		},
		slots:      make(chan struct{}, serverPassLimit),
		processors: map[int64]*projectProcessor{},
	}
}

// run processes every project each interval until ctx is done, then returns
// once the passes in hand have.
func (s *serverProcessor) run(ctx context.Context) {
	defer s.passes.Wait()
	tick := time.NewTicker(s.interval)
	defer tick.Stop()
	for ctx.Err() == nil {
		s.startPasses(ctx)
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

// startPasses starts a pass for each project that has none running.
func (s *serverProcessor) startPasses(ctx context.Context) {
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
		idle := !entry.busy
		entry.busy = true
		s.mu.Unlock()
		if idle {
			s.passes.Go(func() { s.process(ctx, p, entry) })
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id := range s.processors {
		// register may add one the list predates, which is then built again.
		if !listed[id] && !s.processors[id].busy {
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
	proc, err := s.build(p)
	if err != nil {
		return nil, err
	}
	entry := &projectProcessor{proc: proc}
	s.processors[p.ID] = entry
	return entry, nil
}

// process makes passes for the project until none of its work is left over,
// giving up its slot between them.
func (s *serverProcessor) process(ctx context.Context, p domain.Project, entry *projectProcessor) {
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
		if !s.pass(ctx, p, entry.proc) {
			return
		}
	}
}

// pass makes one bounded pass in the slot the caller took, frees the slot and
// reports whether work is left over. A failure is logged, never returned.
func (s *serverProcessor) pass(ctx context.Context, p domain.Project, proc *processor.Processor) (more bool) {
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
	res, err := proc.Once(ctx, processor.PassOptions{OneBatch: true})
	if err != nil {
		if ctx.Err() != nil {
			return false
		}
		if _, perr := s.st.GetProject(ctx, p.ID); errors.Is(perr, store.ErrNotFound) {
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
