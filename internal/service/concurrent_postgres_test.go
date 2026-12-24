package service

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed/fake"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/processor"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/postgres"
	"github.com/bengearig/ralph/internal/store/postgres/postgrestest"
)

const concurrentDeadline = 30 * time.Second

// instances are two independently opened stores on one schema, as two hosted
// instances would hold them.
type instances struct {
	a, b        store.Store
	url, schema string
	// appB is the application name of b's sessions.
	appB string
}

func newInstances(t *testing.T) instances {
	t.Helper()
	dsn, schema := migratedSchema(t)
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme == "" {
		t.Fatalf("%s must be a postgres:// URL", postgrestest.URLVar)
	}
	in := instances{url: dsn, schema: schema, appB: schema + "_b"}
	q := u.Query()
	q.Set("application_name", in.appB)
	u.RawQuery = q.Encode()
	// Writers that queue behind each other must not time out on a slow machine.
	patient := postgres.WithLockTimeout(time.Minute)
	in.a = openSchema(t, dsn, schema, patient)
	in.b = openSchema(t, u.String(), schema, patient)
	return in
}

// behind is called inside a write transaction of a. It starts write, which uses
// b, and returns once write waits for that transaction's lock. The result of
// write arrives on the channel after the transaction ends.
func (in instances) behind(t *testing.T, write func() error) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- write() }()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(concurrentDeadline)
	waiting := `SELECT pid::text FROM pg_stat_activity
		WHERE application_name = '` + in.appB + `' AND wait_event_type = 'Lock' AND wait_event = 'advisory'`
	for len(postgrestest.Strings(t, in.url, waiting)) == 0 {
		select {
		case err := <-done:
			t.Errorf("the second writer did not wait for the first: %v", err)
			done <- err
			return done
		case <-deadline:
			t.Error("the second writer never waited for the first")
			return done
		case <-tick.C:
		}
	}
	return done
}

// rows returns the number of rows of every table of the schema.
func (in instances) rows(t *testing.T) []string {
	t.Helper()
	tables := postgrestest.Strings(t, in.url,
		`SELECT table_name::text FROM information_schema.tables WHERE table_schema = '`+in.schema+`' ORDER BY 1`)
	counts := make([]string, len(tables))
	for i, table := range tables {
		n := postgrestest.Strings(t, in.url, `SELECT COUNT(*)::text FROM `+in.schema+`.`+table)
		counts[i] = fmt.Sprintf("%s=%v", table, n)
	}
	return counts
}

// together runs the functions at the same moment and waits for all of them.
func together(fns ...func()) {
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, fn := range fns {
		wg.Go(func() {
			<-start
			fn()
		})
	}
	close(start)
	wg.Wait()
}

type plan struct {
	a, b      *Service
	project   int64
	milestone int64
}

func seedPlan(t *testing.T, in instances) plan {
	t.Helper()
	p, err := store.EnsureProject(t.Context(), in.a, "shared", "Shared")
	mustCreate(t, err)
	out := plan{a: newService(t, in.a, p.Project.ID), b: newService(t, in.b, p.Project.ID), project: p.Project.ID}
	i, err := out.a.CreateInitiative(t.Context(), InitiativeInput{Title: "Plan"})
	mustCreate(t, err)
	m, err := out.a.CreateMilestone(t.Context(), MilestoneInput{
		InitiativeID: numericID(t, domain.KindInitiative, i.ID), Title: "Work",
	})
	mustCreate(t, err)
	out.milestone = numericID(t, domain.KindMilestone, m.ID)
	return out
}

func (p plan) newTask(ctx context.Context, s *Service) (TaskView, error) {
	return s.CreateTask(ctx, TaskInput{
		MilestoneID: p.milestone, Title: "Task", Description: "d", AcceptanceCriteria: "c",
	})
}

func TestConcurrentTaskCreationGivesDistinctPositionsAndIDs(t *testing.T) {
	t.Parallel()
	const writers, each = 3, 8
	in := newInstances(t)
	p := seedPlan(t, in)
	ctx := t.Context()

	var mu sync.Mutex
	var created []TaskView
	create := func(s *Service) error {
		v, err := p.newTask(ctx, s)
		if err != nil {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		created = append(created, v)
		return nil
	}

	var done <-chan error
	mustCreate(t, p.a.InTx(ctx, func(tx *Service) error {
		err := create(tx)
		done = in.behind(t, func() error { return create(p.b) })
		return err
	}))
	mustCreate(t, <-done)

	var fns []func()
	for _, s := range []*Service{p.a, p.b} {
		for range writers {
			fns = append(fns, func() {
				for range each {
					if err := create(s); err != nil {
						t.Errorf("CreateTask: %v", err)
						return
					}
				}
			})
		}
	}
	together(fns...)

	total := 2 + 2*writers*each
	var positions, want []int
	ids := map[string]bool{}
	for i, v := range created {
		ids[v.ID] = true
		positions = append(positions, v.Position)
		want = append(want, i+1)
	}
	slices.Sort(positions)
	if len(created) != total || len(ids) != total || !slices.Equal(positions, want) {
		t.Errorf("%d tasks with %d IDs at positions %v, want %d of each at 1 to %d",
			len(created), len(ids), positions, total, total)
	}
	stored, err := p.b.ListTasks(ctx, TaskFilter{MilestoneID: p.milestone})
	mustCreate(t, err)
	if len(stored) != total {
		t.Errorf("stored %d tasks, want %d", len(stored), total)
	}
	for _, want := range []struct {
		typ event.Type
		n   int
	}{{event.TaskCreated, total}, {event.MilestoneStatusChanged, 1}} {
		events, err := p.a.ListEvents(ctx, event.Filter{Types: []event.Type{want.typ}})
		mustCreate(t, err)
		if len(events) != want.n {
			t.Errorf("%d %s events, want %d", len(events), want.typ, want.n)
		}
	}
}

func TestConcurrentStatusChangesLetOneWin(t *testing.T) {
	t.Parallel()
	const freeRounds = 8
	cases := []struct {
		name string
		path []domain.Status
		// Neither target can follow the other.
		targets [2]domain.Status
	}{
		{"two starts", []domain.Status{domain.StatusTodo},
			[2]domain.Status{domain.StatusInProgress, domain.StatusInProgress}},
		{"start or cancel", []domain.Status{domain.StatusTodo},
			[2]domain.Status{domain.StatusInProgress, domain.StatusCancelled}},
		{"finish or block", []domain.Status{domain.StatusTodo, domain.StatusInProgress},
			[2]domain.Status{domain.StatusDone, domain.StatusBlocked}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := newInstances(t)
			p := seedPlan(t, in)
			ctx := t.Context()
			set := func(s *Service, id int64, to domain.Status) error {
				_, err := s.SetTaskStatus(ctx, id, to, "why")
				return err
			}
			ready := func() int64 {
				v, err := p.newTask(ctx, p.a)
				mustCreate(t, err)
				id := numericID(t, domain.KindTask, v.ID)
				for _, to := range tc.path {
					mustCreate(t, set(p.a, id, to))
				}
				return id
			}
			oneWon := func(id int64, winner domain.Status, lost error) {
				t.Helper()
				if !errors.Is(lost, domain.ErrInvalidTransition) {
					t.Errorf("the losing change: err = %v, want %v", lost, domain.ErrInvalidTransition)
				}
				v, err := p.b.GetTask(ctx, id)
				mustCreate(t, err)
				changes, err := p.b.ListEvents(ctx, event.Filter{
					Types: []event.Type{event.TaskStatusChanged}, Kind: domain.KindTask, ResourceID: id,
				})
				mustCreate(t, err)
				n := len(tc.path) + 1
				if v.Status != string(winner) || len(changes) != n || len(v.Notes) != n {
					t.Errorf("status %s with %d events and %d notes, want %s with %d of each",
						v.Status, len(changes), len(v.Notes), winner, n)
				}
			}

			for _, order := range [][2]domain.Status{tc.targets, {tc.targets[1], tc.targets[0]}} {
				id := ready()
				var done <-chan error
				mustCreate(t, p.a.InTx(ctx, func(tx *Service) error {
					err := set(tx, id, order[0])
					done = in.behind(t, func() error { return set(p.b, id, order[1]) })
					return err
				}))
				oneWon(id, order[0], <-done)
			}
			for range freeRounds {
				id := ready()
				var errA, errB error
				together(
					func() { errA = set(p.a, id, tc.targets[0]) },
					func() { errB = set(p.b, id, tc.targets[1]) },
				)
				switch {
				case errA == nil:
					oneWon(id, tc.targets[0], errB)
				case errB == nil:
					oneWon(id, tc.targets[1], errA)
				default:
					t.Errorf("neither change won: %v; %v", errA, errB)
				}
			}
		})
	}
}

// delivered records what the processors of the instances handed to the consumer
// they share.
type delivered struct {
	mu     sync.Mutex
	events map[int64]int
	// started closes when the instance handles its first event.
	started [2]chan struct{}
	once    [2]sync.Once
}

type instanceHandler struct {
	seen     *delivered
	instance int
}

func (instanceHandler) Name() string        { return "shared" }
func (instanceHandler) Types() []event.Type { return nil }

// Handle holds the instance's first event until the other instance has one too,
// so that both are delivering at once.
func (h instanceHandler) Handle(_ context.Context, e event.Event) error {
	h.seen.mu.Lock()
	h.seen.events[e.ID]++
	h.seen.mu.Unlock()
	h.seen.once[h.instance].Do(func() { close(h.seen.started[h.instance]) })
	select {
	case <-h.seen.started[1-h.instance]:
		return nil
	case <-time.After(concurrentDeadline):
		return errors.New("the other processor delivered nothing")
	}
}

func TestConcurrentProcessorsDeliverEachEventOnce(t *testing.T) {
	t.Parallel()
	const writers, each, batch = 2, 10, 3
	in := newInstances(t)
	p := seedPlan(t, in)
	ctx := t.Context()
	before, err := in.a.MaxEventID(ctx, p.project)
	mustCreate(t, err)

	seen := &delivered{events: map[int64]int{}, started: [2]chan struct{}{make(chan struct{}), make(chan struct{})}}
	var processors []*processor.Processor
	for i, st := range []store.Store{in.a, in.b} {
		proc, err := processor.New(processor.Options{
			Store: st, ProjectID: p.project, Batch: batch,
			Handlers: []processor.Handler{instanceHandler{seen: seen, instance: i}},
		})
		mustCreate(t, err)
		mustCreate(t, proc.Register(ctx))
		processors = append(processors, proc)
	}

	write := func(s *Service) {
		for range each {
			if _, err := p.newTask(ctx, s); err != nil {
				t.Errorf("CreateTask: %v", err)
				return
			}
		}
	}
	written := make(chan struct{})
	var dispatched [2]int
	drain := func(i int) {
		for {
			last := false
			select {
			case <-written:
				last = true
			default:
			}
			res, err := processors[i].Once(ctx, processor.PassOptions{})
			dispatched[i] += res.Dispatched
			if err != nil || res.Failed > 0 {
				t.Errorf("pass of processor %d: %v, %v", i, res, err)
				return
			}
			if last && res.Dispatched == 0 && res.Delivered == 0 {
				return
			}
		}
	}
	var writing sync.WaitGroup
	for _, s := range []*Service{p.a, p.b} {
		for range writers {
			writing.Go(func() {
				write(s)
				// The second half is written while events are being delivered.
				select {
				case <-seen.started[0]:
				case <-seen.started[1]:
				case <-time.After(concurrentDeadline):
					t.Error("nothing was delivered")
					return
				}
				write(s)
			})
		}
	}
	together(
		func() { writing.Wait(); close(written) },
		func() { drain(0) },
		func() { drain(1) },
	)

	events, err := in.a.ListEvents(ctx, p.project, event.Filter{AfterID: before})
	mustCreate(t, err)
	if want := 2*writers*2*each + 1; len(events) != want {
		t.Fatalf("%d events, want %d", len(events), want)
	}
	for _, e := range events {
		if n := seen.events[e.ID]; n != 1 {
			t.Errorf("event %d was delivered %d times, want once", e.ID, n)
		}
	}
	if len(seen.events) != len(events) || dispatched[0]+dispatched[1] != len(events) {
		t.Errorf("delivered %d events and dispatched %v, want %d", len(seen.events), dispatched, len(events))
	}
	mark, _, err := in.b.ConsumerMark(ctx, p.project, "shared")
	mustCreate(t, err)
	counts, err := in.b.CountDeliveries(ctx, p.project)
	mustCreate(t, err)
	if mark != events[len(events)-1].ID || counts.Queued != 0 {
		t.Errorf("mark %d with %d deliveries queued, want %d with none", mark, counts.Queued, events[len(events)-1].ID)
	}
}

// An event ID is assigned before its transaction commits, so a later writer
// that did not wait could commit first and move a consumer mark past it.
func TestEventsCommitInIDOrder(t *testing.T) {
	t.Parallel()
	in := newInstances(t)
	p := seedPlan(t, in)
	ctx := t.Context()
	var first, second TaskView
	var done <-chan error
	mustCreate(t, p.a.InTx(ctx, func(tx *Service) error {
		var err error
		first, err = p.newTask(ctx, tx)
		done = in.behind(t, func() error {
			var err error
			second, err = p.newTask(ctx, p.b)
			return err
		})
		return err
	}))
	mustCreate(t, <-done)

	events, err := p.a.ListEvents(ctx, event.Filter{Types: []event.Type{event.TaskCreated}})
	mustCreate(t, err)
	var got []string
	for _, e := range events {
		got = append(got, e.ResourceID)
	}
	if want := []string{first.ID, second.ID}; !slices.Equal(got, want) {
		t.Errorf("tasks in event order = %v, want %v", got, want)
	}
}

func TestAFailingTransactionLeavesNothing(t *testing.T) {
	t.Parallel()
	in := newInstances(t)
	p := seedPlan(t, in)
	ctx := t.Context()
	ix := &search.Index{Chunker: search.Chunker{MaxChars: 1000}, Embedder: fake.New()}
	p.a.index, p.b.index = ix, ix
	before := in.rows(t)

	failure := errors.New("failure")
	err := p.a.InTx(ctx, func(tx *Service) error {
		i, err := tx.CreateInitiative(ctx, InitiativeInput{Title: "Dropped", Slug: "contested", Brief: "brief"})
		mustCreate(t, err)
		id := numericID(t, domain.KindInitiative, i.ID)
		m, err := tx.CreateMilestone(ctx, MilestoneInput{InitiativeID: id, Title: "Dropped"})
		mustCreate(t, err)
		task, err := tx.CreateTask(ctx, TaskInput{
			MilestoneID: numericID(t, domain.KindMilestone, m.ID), Title: "Dropped", Description: "d", AcceptanceCriteria: "c",
		})
		mustCreate(t, err)
		_, err = tx.SetTaskStatus(ctx, numericID(t, domain.KindTask, task.ID), domain.StatusTodo, "why")
		mustCreate(t, err)
		_, err = tx.CreateDocument(ctx, DocumentInput{InitiativeID: id, Kind: domain.DocDesign, Title: "Dropped", Body: "body"})
		mustCreate(t, err)
		n, err := tx.store.CountIndexQueue(ctx, p.project)
		mustCreate(t, err)
		if n == 0 {
			t.Error("the transaction queued nothing for indexing")
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatalf("err = %v, want %v", err, failure)
	}
	if after := in.rows(t); !slices.Equal(after, before) {
		t.Errorf("rows = %v, want %v", after, before)
	}

	// The slug is free for a writer that waited only if nothing of the
	// transaction is left.
	var done <-chan error
	err = p.a.InTx(ctx, func(tx *Service) error {
		_, err := tx.CreateInitiative(ctx, InitiativeInput{Title: "Dropped", Slug: "contested"})
		mustCreate(t, err)
		done = in.behind(t, func() error {
			_, err := p.b.CreateInitiative(ctx, InitiativeInput{Title: "Kept", Slug: "contested"})
			return err
		})
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatalf("err = %v, want %v", err, failure)
	}
	mustCreate(t, <-done)
	initiatives, err := p.a.ListInitiatives(ctx, ListOptions{})
	mustCreate(t, err)
	var titles []string
	for _, i := range initiatives {
		titles = append(titles, i.Title)
	}
	if want := []string{"Plan", "Kept"}; !slices.Equal(titles, want) {
		t.Errorf("initiatives = %v, want %v", titles, want)
	}
}

func TestConcurrentInitsGiveOneProject(t *testing.T) {
	t.Parallel()
	const freeRounds = 8
	in := newInstances(t)
	ctx := t.Context()
	var first, second store.ImplicitProject
	ensure := func(st store.Store, slug string, into *store.ImplicitProject) error {
		var err error
		*into, err = store.EnsureProject(ctx, st, slug, "Name")
		return err
	}
	same := func(slug string) {
		t.Helper()
		if first.Project.ID == 0 || first.Project.ID != second.Project.ID || first.Repository.ID != second.Repository.ID {
			t.Errorf("%s: inits got %+v and %+v, want one project and repository", slug, first, second)
		}
	}

	var done <-chan error
	mustCreate(t, in.a.InTx(ctx, func(tx store.Store) error {
		err := ensure(tx, "held", &first)
		done = in.behind(t, func() error { return ensure(in.b, "held", &second) })
		return err
	}))
	mustCreate(t, <-done)
	same("held")

	slugs := []string{"held"}
	for i := range freeRounds {
		slug := fmt.Sprintf("free-%d", i)
		slugs = append(slugs, slug)
		var errA, errB error
		together(
			func() { errA = ensure(in.a, slug, &first) },
			func() { errB = ensure(in.b, slug, &second) },
		)
		mustCreate(t, errors.Join(errA, errB))
		same(slug)
	}

	projects, err := in.a.ListProjects(ctx)
	mustCreate(t, err)
	var got []string
	for _, p := range projects {
		got = append(got, p.Slug)
		repos, err := in.b.ListRepositories(ctx, p.ID)
		mustCreate(t, err)
		if len(repos) != 1 || !repos[0].Primary {
			t.Errorf("repositories of %s = %+v, want one primary", p.Slug, repos)
		}
	}
	if !slices.Equal(got, slugs) {
		t.Errorf("projects = %v, want %v", got, slugs)
	}
}
