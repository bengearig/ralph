package service

import (
	"bytes"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed/fake"
	"github.com/bengearig/ralph/internal/processor"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

// world is one project's rows, one of each kind.
type world struct {
	project    domain.Project
	initiative domain.Initiative
	milestone  domain.Milestone
	task       domain.Task
	note       domain.TaskNote
	initDoc    domain.Document
	projectDoc domain.Document
}

func openTestStore(t *testing.T) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "ralph.db"), sqlite.WithoutSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func newService(t *testing.T, st store.Store, projectID int64) *Service {
	t.Helper()
	svc, err := New(st, Options{ProjectID: projectID})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return svc
}

// indexedEnv is a service over real SQLite with an index built from the fake
// embedder and a small chunker.
type indexedEnv struct {
	svc   *Service
	st    store.Store
	fake  *fake.Embedder
	log   *bytes.Buffer
	index *search.Index
}

// drain runs one processor pass that embeds every queued owner, ignoring waits.
func (e indexedEnv) drain(t *testing.T) {
	t.Helper()
	p, err := processor.New(processor.Options{Store: e.st, ProjectID: e.svc.projectID, Indexer: e.index, Clock: e.svc.now})
	if err != nil {
		t.Fatalf("processor.New: %v", err)
	}
	if _, err := p.Once(t.Context(), processor.PassOptions{RetryNow: true}); err != nil {
		t.Fatalf("processor pass: %v", err)
	}
}

func newIndexedService(t *testing.T) indexedEnv {
	t.Helper()
	return newIndexedServiceOver(t, openTestStore(t))
}

func newIndexedServiceOver(t *testing.T, st store.Store) indexedEnv {
	t.Helper()
	implicit, err := store.EnsureImplicitProject(t.Context(), st, "Project")
	if err != nil {
		t.Fatal(err)
	}
	env := indexedEnv{st: st, fake: fake.New(), log: &bytes.Buffer{}}
	env.index = &search.Index{Embedder: env.fake, Chunker: search.Chunker{MaxChars: 200, OverlapChars: 20}}
	svc, err := New(st, Options{
		ProjectID: implicit.Project.ID,
		Log:       slog.New(slog.NewTextHandler(env.log, nil)),
		Index:     env.index,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	env.svc = svc
	return env
}

func mustCreate(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func seedWorld(t *testing.T, st store.Store, project domain.Project) world {
	t.Helper()
	ctx := t.Context()
	w := world{project: project}
	w.initiative = domain.Initiative{ProjectID: project.ID, Slug: "init", Title: "Initiative"}
	mustCreate(t, st.CreateInitiative(ctx, &w.initiative))
	w.milestone = domain.Milestone{InitiativeID: w.initiative.ID, Slug: "ms", Title: "Milestone", Position: 1}
	mustCreate(t, st.CreateMilestone(ctx, &w.milestone))
	w.task = domain.Task{MilestoneID: w.milestone.ID, Title: "Task", Status: domain.StatusProposed, Position: 1}
	mustCreate(t, st.CreateTask(ctx, &w.task))
	w.note = domain.TaskNote{TaskID: w.task.ID, Kind: domain.NoteGeneral, Body: "note"}
	mustCreate(t, st.AddTaskNote(ctx, &w.note))
	w.initDoc = domain.Document{ProjectID: project.ID, InitiativeID: &w.initiative.ID, Kind: domain.DocDesign, Slug: "design", Title: "Design", Body: "body"}
	mustCreate(t, st.CreateDocument(ctx, &w.initDoc))
	w.projectDoc = domain.Document{ProjectID: project.ID, Kind: domain.DocReference, Slug: "ref", Title: "Reference", Body: "body"}
	mustCreate(t, st.CreateDocument(ctx, &w.projectDoc))
	return w
}

// twoWorlds returns one store holding two projects with a world each.
func twoWorlds(t *testing.T) (store.Store, world, world) {
	t.Helper()
	st := openTestStore(t)
	implicit, err := store.EnsureImplicitProject(t.Context(), st, "Project A")
	if err != nil {
		t.Fatal(err)
	}
	other := domain.Project{Slug: "other", Name: "Project B"}
	mustCreate(t, st.CreateProject(t.Context(), &other))
	return st, seedWorld(t, st, implicit.Project), seedWorld(t, st, other)
}

func TestNewRequiresProject(t *testing.T) {
	t.Parallel()
	st := openTestStore(t)
	if _, err := New(st, Options{}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("New without a project error = %v, want domain.ErrInvalid", err)
	}
	implicit, err := store.EnsureImplicitProject(t.Context(), st, "Project")
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(st, Options{ProjectID: implicit.Project.ID, Log: nil})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	svc.log.Info("discarded")
	if svc.Store() != st {
		t.Error("Store() is not the store given to New")
	}
}

func TestInTx(t *testing.T) {
	t.Parallel()
	st := openTestStore(t)
	implicit, err := store.EnsureImplicitProject(t.Context(), st, "Project")
	if err != nil {
		t.Fatal(err)
	}
	svc := newService(t, st, implicit.Project.ID)
	create := func(tx *Service, slug string) error {
		return tx.store.CreateInitiative(t.Context(), &domain.Initiative{ProjectID: implicit.Project.ID, Slug: slug, Title: slug})
	}

	boom := errors.New("boom")
	err = svc.InTx(t.Context(), func(tx *Service) error {
		if tx.Store() == svc.Store() {
			t.Error("the Service given to the function is not bound to the transaction")
		}
		if err := create(tx, "rolled-back"); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("InTx error = %v, want boom", err)
	}
	if err := svc.InTx(t.Context(), func(tx *Service) error { return create(tx, "kept") }); err != nil {
		t.Fatal(err)
	}

	got, err := st.ListInitiatives(t.Context(), store.InitiativeFilter{ProjectID: implicit.Project.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Slug != "kept" {
		t.Errorf("initiatives = %+v, want only \"kept\"", got)
	}
}
