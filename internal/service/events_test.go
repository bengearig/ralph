package service

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

func eventsOf(t *testing.T, st store.Store, projectID int64) []event.Event {
	t.Helper()
	es, err := st.ListEvents(t.Context(), projectID, 0, 0)
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	return es
}

// eventsAfter returns the events recorded after the first n.
func eventsAfter(t *testing.T, st store.Store, projectID int64, n int) []event.Event {
	t.Helper()
	es := eventsOf(t, st, projectID)
	if len(es) < n {
		t.Fatalf("%d events, want at least %d", len(es), n)
	}
	return es[n:]
}

func typesOf(es []event.Event) []event.Type {
	out := make([]event.Type, len(es))
	for i, e := range es {
		out[i] = e.Type
	}
	return out
}

func decodeEvent(t *testing.T, e event.Event) event.Payload {
	t.Helper()
	p, err := event.DecodePayload(e.Version, e.Payload)
	if err != nil {
		t.Fatalf("DecodePayload(%s): %v", e.Type, err)
	}
	return p
}

func resourceField(t *testing.T, p event.Payload, field string) any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(p.Resource, &m); err != nil {
		t.Fatalf("decode resource: %v", err)
	}
	return m[field]
}

func requireTypes(t *testing.T, es []event.Event, want ...event.Type) {
	t.Helper()
	got := typesOf(es)
	if len(got) != len(want) {
		t.Fatalf("event types = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("event types = %v, want %v", got, want)
		}
	}
}

func TestInitiativeEvents(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	ctx := t.Context()

	v, err := svc.CreateInitiative(ctx, InitiativeInput{Title: "Alpha"})
	if err != nil {
		t.Fatal(err)
	}
	id := parseID(t, v.ID)
	es := eventsOf(t, st, p.ID)
	requireTypes(t, es, event.InitiativeCreated)
	e := es[0]
	if e.Kind != domain.KindInitiative || e.ResourceID != id || e.Version != 1 || e.ProjectID != p.ID {
		t.Errorf("event = %+v, want initiative %d version 1 in project %d", e, id, p.ID)
	}
	pl := decodeEvent(t, e)
	if resourceField(t, pl, "id") != v.ID || resourceField(t, pl, "title") != "Alpha" {
		t.Errorf("payload resource = %s, want id %s and title Alpha", pl.Resource, v.ID)
	}
	if pl.PreviousTitle != "" {
		t.Errorf("created previous_title = %q, want none", pl.PreviousTitle)
	}

	if _, err := svc.UpdateInitiative(ctx, id, InitiativePatch{Brief: strPtr("brief")}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateInitiative(ctx, id, InitiativePatch{Title: strPtr("Alpha")}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateInitiative(ctx, id, InitiativePatch{Title: strPtr("Beta")}); err != nil {
		t.Fatal(err)
	}
	up := eventsAfter(t, st, p.ID, 1)
	requireTypes(t, up, event.InitiativeUpdated, event.InitiativeUpdated, event.InitiativeUpdated)
	for i, want := range []string{"", "", "Alpha"} {
		if got := decodeEvent(t, up[i]).PreviousTitle; got != want {
			t.Errorf("update %d previous_title = %q, want %q", i, got, want)
		}
	}
	if got := resourceField(t, decodeEvent(t, up[2]), "title"); got != "Beta" {
		t.Errorf("last update resource title = %v, want Beta", got)
	}
}

func TestMilestoneEvents(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	ctx := t.Context()
	init := newInitiative(t, svc, "Init")
	base := len(eventsOf(t, st, p.ID))

	dep := newMilestone(t, svc, MilestoneInput{InitiativeID: init, Title: "Dep"})
	depID := milestoneID(t, dep)
	m := newMilestone(t, svc, MilestoneInput{InitiativeID: init, Title: "Main", DependsOn: []int64{depID}})
	id := milestoneID(t, m)

	es := eventsAfter(t, st, p.ID, base)
	requireTypes(t, es, event.MilestoneCreated, event.MilestoneCreated)
	if es[1].Kind != domain.KindMilestone || es[1].ResourceID != id || es[1].Version != 1 {
		t.Errorf("event = %+v, want milestone %d version 1", es[1], id)
	}
	deps, _ := resourceField(t, decodeEvent(t, es[1]), "depends_on").([]any)
	if len(deps) != 1 || deps[0] != dep.ID {
		t.Errorf("created depends_on = %v, want [%s]", deps, dep.ID)
	}

	base = len(eventsOf(t, st, p.ID))
	if _, err := svc.UpdateMilestone(ctx, id, MilestonePatch{Title: strPtr("Renamed")}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateMilestone(ctx, id, MilestonePatch{DependsOn: &[]int64{}}); err != nil {
		t.Fatal(err)
	}
	up := eventsAfter(t, st, p.ID, base)
	requireTypes(t, up, event.MilestoneUpdated, event.MilestoneUpdated)
	if got := decodeEvent(t, up[0]).PreviousTitle; got != "Main" {
		t.Errorf("rename previous_title = %q, want Main", got)
	}
	pl := decodeEvent(t, up[1])
	if pl.PreviousTitle != "" {
		t.Errorf("dependency change previous_title = %q, want none", pl.PreviousTitle)
	}
	if _, ok := resourceField(t, pl, "depends_on").([]any); ok {
		t.Errorf("cleared depends_on still in resource: %s", pl.Resource)
	}
	if got := decodeEvent(t, up[0]).Resource; len(got) == 0 {
		t.Error("rename payload has no resource")
	}
	pl = decodeEvent(t, up[0])
	if d, _ := resourceField(t, pl, "depends_on").([]any); len(d) != 1 || d[0] != dep.ID {
		t.Errorf("rename resource depends_on = %v, want [%s]", d, dep.ID)
	}
}

func TestTaskEvents(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	ctx := t.Context()
	_, ms := taskMilestone(t, svc)
	base := len(eventsOf(t, st, p.ID))

	v, id := newTask(t, svc, TaskInput{MilestoneID: ms, Title: "One", Description: "d", AcceptanceCriteria: "a"})
	es := eventsAfter(t, st, p.ID, base)
	// The first task also moves the milestone from empty.
	requireTypes(t, es, event.TaskCreated, event.MilestoneStatusChanged)
	if e := es[0]; e.Kind != domain.KindTask || e.ResourceID != id || e.Version != 1 {
		t.Errorf("event = %+v, want task %d version 1", e, id)
	}
	if got := resourceField(t, decodeEvent(t, es[0]), "id"); got != v.ID {
		t.Errorf("created resource id = %v, want %s", got, v.ID)
	}

	base = len(eventsOf(t, st, p.ID))
	if _, err := svc.UpdateTask(ctx, id, TaskPatch{Title: strPtr("Two")}); err != nil {
		t.Fatal(err)
	}
	es = eventsAfter(t, st, p.ID, base)
	requireTypes(t, es, event.TaskUpdated)
	if got := decodeEvent(t, es[0]).PreviousTitle; got != "One" {
		t.Errorf("previous_title = %q, want One", got)
	}

	base = len(eventsOf(t, st, p.ID))
	mustSet(t, svc, id, domain.StatusTodo, "ready")
	es = eventsAfter(t, st, p.ID, base)
	// PROPOSED to TODO also moves the milestone from articulating to ready.
	requireTypes(t, es, event.TaskStatusChanged, event.MilestoneStatusChanged)
	pl := decodeEvent(t, es[0])
	if pl.From != "PROPOSED" || pl.To != "TODO" {
		t.Errorf("from/to = %q/%q, want PROPOSED/TODO", pl.From, pl.To)
	}
	if got := resourceField(t, pl, "status"); got != "TODO" {
		t.Errorf("resource status = %v, want TODO", got)
	}
	if got := resourceField(t, pl, "title"); got != "Two" {
		t.Errorf("resource title = %v, want Two", got)
	}
}

func TestMilestoneStatusChangedEvents(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	_, ms := taskMilestone(t, svc)

	type step struct {
		name     string
		do       func() int64
		from, to string
	}
	var id int64
	steps := []step{
		{"first task", func() int64 { id = readyTask(t, svc, ms, "A"); return id }, domain.MilestoneEmpty, domain.MilestoneArticulating},
		{"to TODO", func() int64 { mustSet(t, svc, id, domain.StatusTodo, ""); return id }, domain.MilestoneArticulating, domain.MilestoneReady},
		{"to IN_PROGRESS", func() int64 { mustSet(t, svc, id, domain.StatusInProgress, ""); return id }, domain.MilestoneReady, domain.MilestoneInProgress},
		{"to DONE", func() int64 { mustSet(t, svc, id, domain.StatusDone, ""); return id }, domain.MilestoneInProgress, domain.MilestoneDone},
	}
	for _, s := range steps {
		base := len(eventsOf(t, st, p.ID))
		s.do()
		var got []event.Event
		for _, e := range eventsAfter(t, st, p.ID, base) {
			if e.Type == event.MilestoneStatusChanged {
				got = append(got, e)
			}
		}
		if s.from == "" {
			if len(got) != 0 {
				t.Errorf("%s: recorded %d milestone.status_changed, want none", s.name, len(got))
			}
			continue
		}
		if len(got) != 1 {
			t.Fatalf("%s: recorded %d milestone.status_changed, want 1", s.name, len(got))
		}
		pl := decodeEvent(t, got[0])
		if got[0].Kind != domain.KindMilestone || got[0].ResourceID != ms || pl.From != s.from || pl.To != s.to {
			t.Errorf("%s: event = %+v from %q to %q, want milestone %d from %q to %q", s.name, got[0], pl.From, pl.To, ms, s.from, s.to)
		}
		if res := resourceField(t, pl, "status"); res != s.to {
			t.Errorf("%s: resource status = %v, want %s", s.name, res, s.to)
		}
	}

	// A DONE milestone with a new open task reopens, and cancelling the only
	// open task finishes it again.
	open := readyTask(t, svc, ms, "B")
	mustSet(t, svc, open, domain.StatusTodo, "")
	base := len(eventsOf(t, st, p.ID))
	mustSet(t, svc, open, domain.StatusCancelled, "dropped")
	var last []event.Event
	for _, e := range eventsAfter(t, st, p.ID, base) {
		if e.Type == event.MilestoneStatusChanged {
			last = append(last, e)
		}
	}
	if len(last) != 1 {
		t.Fatalf("cancel recorded %d milestone.status_changed, want 1", len(last))
	}
	if pl := decodeEvent(t, last[0]); pl.To != domain.MilestoneDone {
		t.Errorf("cancel to = %q, want %q", pl.To, domain.MilestoneDone)
	}
}

func TestFailedWriteRecordsNoEvent(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	ctx := t.Context()
	_, ms := taskMilestone(t, svc)
	taskID := readyTask(t, svc, ms, "T")
	archivedInit := newInitiative(t, svc, "Old")
	archivedMs := milestoneID(t, newMilestone(t, svc, MilestoneInput{InitiativeID: archivedInit, Title: "Old M"}))
	if _, err := svc.CreateInitiative(ctx, InitiativeInput{Title: "Taken", Slug: "taken"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ArchiveInitiative(ctx, archivedInit, DocumentChoice{None: true}); err != nil {
		t.Fatal(err)
	}
	base := len(eventsOf(t, st, p.ID))

	tests := []struct {
		name string
		do   func() error
		want error
	}{
		{"blank initiative title", func() error {
			_, err := svc.CreateInitiative(ctx, InitiativeInput{Title: " "})
			return err
		}, domain.ErrInvalid},
		{"blank task title", func() error {
			_, err := svc.UpdateTask(ctx, taskID, TaskPatch{Title: strPtr("")})
			return err
		}, domain.ErrInvalid},
		{"invalid transition", func() error {
			_, err := svc.SetTaskStatus(ctx, taskID, domain.StatusDone, "")
			return err
		}, domain.ErrInvalid},
		{"archived milestone create", func() error {
			_, err := svc.CreateMilestone(ctx, MilestoneInput{InitiativeID: archivedInit, Title: "x"})
			return err
		}, ErrArchived},
		{"archived task create", func() error {
			_, err := svc.CreateTask(ctx, TaskInput{MilestoneID: archivedMs, Title: "x"})
			return err
		}, ErrArchived},
		{"archived initiative update", func() error {
			_, err := svc.UpdateInitiative(ctx, archivedInit, InitiativePatch{Title: strPtr("x")})
			return err
		}, ErrArchived},
		{"slug conflict", func() error {
			_, err := svc.CreateInitiative(ctx, InitiativeInput{Title: "Other", Slug: "taken"})
			return err
		}, store.ErrConflict},
		{"InTx fails after a write", func() error {
			return svc.InTx(ctx, func(tx *Service) error {
				if _, err := tx.CreateInitiative(ctx, InitiativeInput{Title: "Doomed"}); err != nil {
					return err
				}
				if _, err := tx.SetTaskStatus(ctx, taskID, domain.StatusTodo, ""); err != nil {
					return err
				}
				return errors.New("abort")
			})
		}, nil},
	}
	for _, tc := range tests {
		err := tc.do()
		switch {
		case err == nil:
			t.Errorf("%s: succeeded, want an error", tc.name)
		case tc.want != nil && !errors.Is(err, tc.want):
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
		if got := len(eventsOf(t, st, p.ID)); got != base {
			t.Fatalf("%s: %d events, want %d", tc.name, got, base)
		}
	}
}

func TestRecordRequiresTransaction(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	err := svc.record(t.Context(), event.InitiativeCreated, domain.KindInitiative, 1, map[string]string{"id": "I-1"}, event.Change{})
	if err == nil {
		t.Fatal("record outside a transaction succeeded")
	}
	if n := len(eventsOf(t, st, p.ID)); n != 0 {
		t.Errorf("%d events written, want none", n)
	}

	err = svc.InTx(t.Context(), func(tx *Service) error {
		return tx.record(t.Context(), event.InitiativeCreated, domain.KindInitiative, 1, map[string]string{"id": "I-1"}, event.Change{})
	})
	if err != nil {
		t.Fatalf("record in a transaction: %v", err)
	}
	if n := len(eventsOf(t, st, p.ID)); n != 1 {
		t.Errorf("%d events written, want 1", n)
	}
}
