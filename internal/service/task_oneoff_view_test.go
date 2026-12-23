package service

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
)

func readyOneOff(t *testing.T, w implicitWorld) *Service {
	t.Helper()
	tk := w.implicitT
	tk.Description, tk.AcceptanceCriteria = "d", "c"
	if err := w.env.st.UpdateTask(t.Context(), &tk); err != nil {
		t.Fatal(err)
	}
	return w.env.svc.WithImplicit()
}

func requireOneOff(t *testing.T, name string, v TaskView) {
	t.Helper()
	if !v.OneOff || v.MilestoneID != "" {
		t.Errorf("%s: OneOff = %v, MilestoneID = %q; want true and empty", name, v.OneOff, v.MilestoneID)
	}
}

func TestTaskViewOfOneOff(t *testing.T) {
	t.Parallel()
	w := newImplicitWorld(t)
	ctx := t.Context()
	wide := readyOneOff(t, w)
	id := w.implicitT.ID

	v, err := wide.GetTask(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	requireOneOff(t, "GetTask", v)

	list, err := wide.ListTasks(ctx, TaskFilter{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, lv := range list {
		if lv.ID == domain.FormatID(domain.KindTask, id) {
			found = true
			requireOneOff(t, "ListTasks", lv)
		} else if lv.OneOff || lv.MilestoneID == "" {
			t.Errorf("ListTasks: normal task %s has OneOff %v, MilestoneID %q", lv.ID, lv.OneOff, lv.MilestoneID)
		}
	}
	if !found {
		t.Error("ListTasks did not return the one-off task")
	}

	title := "Retitled"
	if v, err = wide.UpdateTask(ctx, id, TaskPatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	requireOneOff(t, "UpdateTask", v)
	if v, err = wide.SetTaskStatus(ctx, id, domain.StatusTodo, ""); err != nil {
		t.Fatal(err)
	}
	requireOneOff(t, "SetTaskStatus", v)
	if v, err = wide.AddTaskNote(ctx, id, domain.NoteGeneral, "note"); err != nil {
		t.Fatal(err)
	}
	requireOneOff(t, "AddTaskNote", v)
}

func TestTaskViewOfNormalTaskUnchanged(t *testing.T) {
	t.Parallel()
	w := newImplicitWorld(t)
	v, err := w.env.svc.GetTask(t.Context(), w.normalT.ID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatal(err)
	}
	if _, ok := keys["milestone_id"]; !ok {
		t.Error("normal task JSON has no milestone_id")
	}
	if _, ok := keys["one_off"]; ok {
		t.Error("normal task JSON has a one_off key")
	}
}

func TestOneOffTaskEventPayload(t *testing.T) {
	t.Parallel()
	w := newImplicitWorld(t)
	wide := readyOneOff(t, w)
	pid := w.env.svc.projectID
	base := len(eventsOf(t, w.env.st, pid))
	if _, err := wide.SetTaskStatus(t.Context(), w.implicitT.ID, domain.StatusTodo, ""); err != nil {
		t.Fatal(err)
	}
	es := eventsAfter(t, w.env.st, pid, base)
	requireTypes(t, es, event.TaskStatusChanged)
	var payload struct {
		Resource map[string]any `json:"resource"`
	}
	if err := json.Unmarshal(es[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Resource["one_off"] != true {
		t.Errorf("one_off = %v, want true", payload.Resource["one_off"])
	}
	if _, ok := payload.Resource["milestone_id"]; ok {
		t.Error("payload has a milestone_id")
	}
}

func TestStatusListsOneOffTasks(t *testing.T) {
	t.Parallel()
	w := newImplicitWorld(t)
	ctx := t.Context()
	got, err := w.env.svc.Status(ctx, 0, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.OneOffTasks) != 1 || got.OneOffTasks[0].ID != domain.FormatID(domain.KindTask, w.implicitT.ID) {
		t.Fatalf("OneOffTasks = %+v, want the one-off task", got.OneOffTasks)
	}
	requireOneOff(t, "Status", got.OneOffTasks[0])
	if got.OneOffTasks[0].Notes != nil {
		t.Error("one-off task in status has notes")
	}

	m := domain.Milestone{InitiativeID: w.implicitI.ID, Slug: "second", Title: "second", Position: 2}
	mustCreate(t, w.env.st.CreateMilestone(ctx, &m))
	tk := domain.Task{MilestoneID: m.ID, Title: "second", Status: domain.StatusProposed, Position: 1}
	mustCreate(t, w.env.st.CreateTask(ctx, &tk))
	if got, err = w.env.svc.Status(ctx, 0, ListOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(got.OneOffTasks) != 2 || got.OneOffTasks[0].ID != domain.FormatID(domain.KindTask, w.implicitT.ID) ||
		got.OneOffTasks[1].ID != domain.FormatID(domain.KindTask, tk.ID) {
		t.Errorf("OneOffTasks = %+v, want ID order", got.OneOffTasks)
	}

	svc, _, _ := projectService(t)
	empty, err := svc.Status(ctx, 0, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if empty.OneOffTasks == nil || len(empty.OneOffTasks) != 0 {
		t.Errorf("OneOffTasks = %#v, want empty non-nil", empty.OneOffTasks)
	}
}

func TestStatusOfOneInitiativeHasNoOneOffTasks(t *testing.T) {
	t.Parallel()
	w := newImplicitWorld(t)
	got, err := w.env.svc.Status(t.Context(), w.normalI.ID, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.OneOffTasks == nil || len(got.OneOffTasks) != 0 {
		t.Errorf("OneOffTasks = %#v, want empty non-nil", got.OneOffTasks)
	}
}

func TestListOneOffTasks(t *testing.T) {
	t.Parallel()
	svc, st := cardSvc(t, testProvider, "task")
	ctx := t.Context()
	first, err := svc.CreateOneOff(ctx, OneOffInput{Title: "first"})
	mustCreate(t, err)
	second, err := svc.CreateOneOff(ctx, OneOffInput{Title: "second"})
	mustCreate(t, err)
	saveCard(t, st, domain.KindTask, taskIDOf(t, first), "PROJ-1", "")

	ids := func(opts ListOptions) []string {
		t.Helper()
		views, err := svc.ListOneOffTasks(ctx, opts)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, v := range views {
			got, err := svc.GetTask(ctx, taskIDOf(t, v))
			if err != nil {
				t.Fatal(err)
			}
			if !v.OneOff || v.MilestoneID != "" || !reflect.DeepEqual(v.Card, got.Card) {
				t.Errorf("listed %+v with card %+v, a get has %+v", v, v.Card, got.Card)
			}
			out = append(out, v.ID)
		}
		return out
	}
	if got := ids(ListOptions{}); !slices.Equal(got, []string{first.ID, second.ID}) {
		t.Errorf("listed %v", got)
	}

	is, _ := implicitRows(t, st, svc.projectID)
	mustCreate(t, st.SetInitiativeArchived(ctx, is[0].ID, time.Now().UTC()))
	if got := ids(ListOptions{}); !slices.Equal(got, []string{second.ID}) {
		t.Errorf("listed %v, want the unarchived one", got)
	}
	if got := ids(ListOptions{IncludeArchived: true}); !slices.Equal(got, []string{first.ID, second.ID}) {
		t.Errorf("listed %v with archived", got)
	}
}
