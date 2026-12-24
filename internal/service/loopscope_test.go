package service

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

type loopWorld struct {
	svc               *Service
	st                store.Store
	projectID         int64
	initiative        int64
	looped, other     int64
	oneOffTask        int64
	oneOffMilestoneID int64
}

func newLoopWorld(t *testing.T) loopWorld {
	t.Helper()
	svc, st, p := taskSvc(t, 0)
	w := loopWorld{svc: svc, st: st, projectID: p.ID, initiative: newInitiative(t, svc, "Init")}
	w.looped = milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: w.initiative, Title: "Looped"}))
	w.other = milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: w.initiative, Title: "Other"}))
	_, w.oneOffTask = newOneOff(t, svc, "Fix typo")
	_, ms := implicitRows(t, st, p.ID)
	w.oneOffMilestoneID = ms[0].ID
	return w
}

func (w loopWorld) restricted(t *testing.T, scope LoopScope) *Service {
	t.Helper()
	svc, err := New(w.st, Options{ProjectID: w.projectID, LoopScope: &scope})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

type storeSnapshot struct {
	Initiatives []domain.Initiative
	Milestones  []domain.Milestone
	Tasks       []domain.Task
	Sources     []domain.InitiativeSource
	Events      []event.Event
}

func (w loopWorld) snapshot(t *testing.T) storeSnapshot {
	t.Helper()
	ctx := t.Context()
	var s storeSnapshot
	var err error
	s.Initiatives, err = w.st.ListInitiatives(ctx, store.InitiativeFilter{ProjectID: w.projectID})
	mustCreate(t, err)
	s.Milestones, err = w.st.ListMilestones(ctx, store.MilestoneFilter{ProjectID: w.projectID})
	mustCreate(t, err)
	s.Tasks, err = w.st.ListTasks(ctx, store.TaskFilter{ProjectID: w.projectID})
	mustCreate(t, err)
	s.Sources, err = w.st.ListInitiativeSources(ctx, w.projectID)
	mustCreate(t, err)
	s.Events = eventsOf(t, w.st, w.projectID)
	return s
}

type createCall struct {
	name string
	call func(*testing.T, loopWorld, *Service) error
}

func createTaskCall(name string, milestone func(loopWorld) int64) createCall {
	return createCall{"CreateTask " + name, func(t *testing.T, w loopWorld, s *Service) error {
		_, err := s.CreateTask(t.Context(), TaskInput{MilestoneID: milestone(w), Title: "New"})
		return err
	}}
}

func importTaskCall(name string, milestone func(loopWorld) int64) createCall {
	return createCall{"ImportTask " + name, func(t *testing.T, w loopWorld, s *Service) error {
		_, err := s.ImportTask(t.Context(), ImportTaskInput{MilestoneID: milestone(w), Title: "New", Status: domain.StatusProposed, Reason: "found"})
		return err
	}}
}

// refusedInAnyLoop lists the calls that no loop session may make.
func refusedInAnyLoop() []createCall {
	return []createCall{
		{"CreateOneOff", func(t *testing.T, _ loopWorld, s *Service) error {
			_, err := s.CreateOneOff(t.Context(), OneOffInput{Title: "New"})
			return err
		}},
		{"CreateOneOffFromIssue", func(t *testing.T, _ loopWorld, s *Service) error {
			_, err := s.CreateOneOffFromIssue(t.Context(), testIssue())
			return err
		}},
		{"CreateMilestone", func(t *testing.T, w loopWorld, s *Service) error {
			_, err := s.CreateMilestone(t.Context(), MilestoneInput{InitiativeID: w.initiative, Title: "New"})
			return err
		}},
		{"CreateInitiative", func(t *testing.T, _ loopWorld, s *Service) error {
			_, err := s.CreateInitiative(t.Context(), InitiativeInput{Title: "New"})
			return err
		}},
		{"CreateInitiativeFromIssue", func(t *testing.T, _ loopWorld, s *Service) error {
			_, err := s.CreateInitiativeFromIssue(t.Context(), testIssue())
			return err
		}},
		{"ConvertOneOff", func(t *testing.T, w loopWorld, s *Service) error {
			_, err := s.ConvertOneOff(t.Context(), w.oneOffTask, ConvertInput{})
			return err
		}},
		{"CheckReceive initiative", func(_ *testing.T, _ loopWorld, s *Service) error { return s.CheckReceive(false) }},
		{"CheckReceive task", func(_ *testing.T, _ loopWorld, s *Service) error { return s.CheckReceive(true) }},
		createTaskCall("in another milestone", func(w loopWorld) int64 { return w.other }),
		importTaskCall("in another milestone", func(w loopWorld) int64 { return w.other }),
	}
}

func checkRefused(t *testing.T, w loopWorld, svc *Service, calls []createCall, want []string, never string) {
	t.Helper()
	before := w.snapshot(t)
	for _, c := range calls {
		err := c.call(t, w, svc)
		if !errors.Is(err, ErrOutsideLoop) {
			t.Errorf("%s error = %v, want ErrOutsideLoop", c.name, err)
			continue
		}
		for _, s := range want {
			if !strings.Contains(err.Error(), s) {
				t.Errorf("%s error %q lacks %q", c.name, err, s)
			}
		}
		if never != "" && strings.Contains(err.Error(), never) {
			t.Errorf("%s error %q mentions %q", c.name, err, never)
		}
	}
	if after := w.snapshot(t); !reflect.DeepEqual(after, before) {
		t.Errorf("a refused call changed the store:\nbefore %+v\nafter  %+v", before, after)
	}
}

func TestLoopScopeMilestone(t *testing.T) {
	t.Parallel()
	w := newLoopWorld(t)
	svc := w.restricted(t, LoopScope{MilestoneID: w.looped})
	looped := domain.FormatID(domain.KindMilestone, w.looped)

	checkRefused(t, w, svc, refusedInAnyLoop(), []string{"task_create", looped, "BLOCKED", "SUGGESTION"}, "")

	_, id := newTask(t, svc, TaskInput{MilestoneID: w.looped, Title: "Found"})
	if _, err := svc.ImportTask(t.Context(), ImportTaskInput{MilestoneID: w.looped, Title: "Imported", Status: domain.StatusProposed, Reason: "found"}); err != nil {
		t.Errorf("ImportTask in the looped milestone: %v", err)
	}
	if _, err := svc.AddTaskNote(t.Context(), id, domain.NoteGeneral, "note"); err != nil {
		t.Errorf("AddTaskNote: %v", err)
	}
	if _, err := svc.UpdateTask(t.Context(), id, TaskPatch{Title: strPtr("Renamed")}); err != nil {
		t.Errorf("UpdateTask: %v", err)
	}
	if _, err := svc.SetTaskStatus(t.Context(), id, domain.StatusCancelled, "not needed"); err != nil {
		t.Errorf("SetTaskStatus: %v", err)
	}
	if _, err := svc.CreateDocument(t.Context(), DocumentInput{InitiativeID: w.initiative, Kind: domain.DocDesign, Title: "Design", Body: "b"}); err != nil {
		t.Errorf("CreateDocument: %v", err)
	}
}

func TestLoopScopeOneOff(t *testing.T) {
	t.Parallel()
	w := newLoopWorld(t)
	svc := w.restricted(t, LoopScope{MilestoneID: w.oneOffMilestoneID, OneOff: true})
	calls := append(refusedInAnyLoop(),
		createTaskCall("in a real milestone", func(w loopWorld) int64 { return w.looped }),
		importTaskCall("in a real milestone", func(w loopWorld) int64 { return w.looped }),
		createTaskCall("in the one-off's milestone", func(w loopWorld) int64 { return w.oneOffMilestoneID }),
		importTaskCall("in the one-off's milestone", func(w loopWorld) int64 { return w.oneOffMilestoneID }),
	)

	hidden := domain.FormatID(domain.KindMilestone, w.oneOffMilestoneID)
	checkRefused(t, w, svc, calls, []string{"task_add_note", "BLOCKED", "SUGGESTION"}, hidden)

	if _, err := svc.AddTaskNote(t.Context(), w.oneOffTask, domain.NoteGeneral, "found more"); err != nil {
		t.Errorf("AddTaskNote: %v", err)
	}
	if _, err := svc.SetTaskStatus(t.Context(), w.oneOffTask, domain.StatusInProgress, ""); err != nil {
		t.Errorf("SetTaskStatus: %v", err)
	}
}

func TestLoopScopeUnset(t *testing.T) {
	t.Parallel()
	calls := append(refusedInAnyLoop(),
		createTaskCall("in a milestone", func(w loopWorld) int64 { return w.looped }),
		importTaskCall("in a milestone", func(w loopWorld) int64 { return w.looped }),
	)
	for _, c := range calls {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newLoopWorld(t)
			if err := c.call(t, w, w.svc); err != nil {
				t.Error(err)
			}
		})
	}
}
