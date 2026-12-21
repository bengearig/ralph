package service

import (
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/issuetracker"
)

type oneOffEventEnv struct {
	*oneOffRefreshEnv
	milestone int64
}

func newOneOffEventEnv(t *testing.T) oneOffEventEnv {
	t.Helper()
	e := newOneOffRefreshEnv(t, "Body", "Criteria")
	_, ms := implicitRows(t, e.env.st, e.svc.projectID)
	return oneOffEventEnv{oneOffRefreshEnv: e, milestone: ms[0].ID}
}

func (e oneOffEventEnv) count(t *testing.T) int {
	t.Helper()
	return len(eventsOf(t, e.env.st, e.svc.projectID))
}

func (e oneOffEventEnv) merge(t *testing.T) {
	t.Helper()
	if ok, err := e.svc.RecordMilestoneMerged(t.Context(), e.milestone, mergedTime); err != nil || !ok {
		t.Fatalf("RecordMilestoneMerged = %v, %v", ok, err)
	}
}

func (e oneOffEventEnv) requireTaskEvent(t *testing.T, es []event.Event, typ event.Type) event.Payload {
	t.Helper()
	requireTypes(t, es, typ)
	pl := requireEvent(t, es[0], domain.KindTask, e.taskID)
	if got := resourceField(t, pl, "one_off"); got != true {
		t.Errorf("%s one_off = %v, want true", typ, got)
	}
	if got := resourceField(t, pl, "milestone_id"); got != nil {
		t.Errorf("%s milestone_id = %v, want none", typ, got)
	}
	return pl
}

func TestOneOffMergeRecordsTaskMerged(t *testing.T) {
	t.Parallel()
	e := newOneOffEventEnv(t)
	base := e.count(t)

	e.merge(t)
	es := eventsAfter(t, e.env.st, e.svc.projectID, base)
	pl := e.requireTaskEvent(t, es, event.TaskMerged)
	if pl.Resource == nil || !strings.Contains(string(pl.Resource), `"source":{`) {
		t.Errorf("payload resource = %s, want the source", pl.Resource)
	}
	m, err := e.env.st.GetMilestone(t.Context(), e.milestone)
	if err != nil || !m.MergedAt.Equal(mergedTime) {
		t.Errorf("milestone merged_at = %v, %v, want %v", m.MergedAt, err, mergedTime)
	}

	base = e.count(t)
	if ok, err := e.svc.RecordMilestoneMerged(t.Context(), e.milestone, mergedTime.Add(1)); err != nil || ok {
		t.Fatalf("second call = %v, %v, want false", ok, err)
	}
	if n := len(eventsAfter(t, e.env.st, e.svc.projectID, base)); n != 0 {
		t.Errorf("second call recorded %d events", n)
	}
}

func TestOneOffPullRequestRecordsTaskUpdated(t *testing.T) {
	t.Parallel()
	e := newOneOffEventEnv(t)
	ctx := t.Context()
	base := e.count(t)

	if err := e.svc.RecordMilestonePullRequest(ctx, e.milestone, prRecord(7)); err != nil {
		t.Fatal(err)
	}
	e.requireTaskEvent(t, eventsAfter(t, e.env.st, e.svc.projectID, base), event.TaskUpdated)

	base = e.count(t)
	if _, err := e.svc.ClearMilestonePullRequest(ctx, e.milestone); err != nil {
		t.Fatal(err)
	}
	e.requireTaskEvent(t, eventsAfter(t, e.env.st, e.svc.projectID, base), event.TaskUpdated)

	base = e.count(t)
	if _, err := e.svc.ClearMilestonePullRequest(ctx, e.milestone); err != nil {
		t.Fatal(err)
	}
	if n := len(eventsAfter(t, e.env.st, e.svc.projectID, base)); n != 0 {
		t.Errorf("clearing nothing recorded %d events", n)
	}
}

// sourceChanges runs the source changes of a one-off: a link created, a flag
// cleared and set, and a check that moves only the check time.
func (e oneOffEventEnv) sourceChanges(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	base := e.count(t)

	other, err := e.svc.CreateOneOff(ctx, OneOffInput{Title: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	is, _ := implicitRows(t, e.env.st, e.svc.projectID)
	otherHidden := mustHidden(t, is, "Other")
	err = e.svc.InTx(ctx, func(tx *Service) error {
		_, err := tx.createSource(ctx, sourceInput(otherHidden))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	es := eventsAfter(t, e.env.st, e.svc.projectID, base)
	requireTypes(t, es, event.TaskCreated, event.TaskUpdated)
	if es[1].ResourceID != taskIDOf(t, other) {
		t.Errorf("link event resource = %d, want %d", es[1].ResourceID, taskIDOf(t, other))
	}
	if got := resourceField(t, decodeEvent(t, es[1]), "source"); got == nil {
		t.Errorf("link event has no source")
	}

	base = e.count(t)
	if _, err := e.svc.CheckSource(ctx, e.hidden, e.fk, refreshTime); err != nil {
		t.Fatal(err)
	}
	if n := len(eventsAfter(t, e.env.st, e.svc.projectID, base)); n != 0 {
		t.Errorf("a check changing only the check time recorded %d events", n)
	}

	original := testIssue()
	e.fk.Set(original.Ref, original)
	base = e.count(t)
	if res, err := e.svc.CheckSource(ctx, e.hidden, e.fk, refreshTime); err != nil || res.State != DriftCleared {
		t.Fatalf("clearing check = %+v, %v", res, err)
	}
	pl := e.requireTaskEvent(t, eventsAfter(t, e.env.st, e.svc.projectID, base), event.TaskUpdated)
	if !strings.Contains(string(pl.Resource), `"source":{`) {
		t.Errorf("cleared event resource = %s, want the source", pl.Resource)
	}

	e.fk.Set(original.Ref, e.issue)
	base = e.count(t)
	if res, err := e.svc.CheckSource(ctx, e.hidden, e.fk, refreshTime); err != nil || res.State != DriftFlagged {
		t.Fatalf("flagging check = %+v, %v", res, err)
	}
	e.requireTaskEvent(t, eventsAfter(t, e.env.st, e.svc.projectID, base), event.TaskUpdated)
}

func TestOneOffSourceChangesRecordTaskUpdated(t *testing.T) {
	t.Parallel()
	newOneOffEventEnv(t).sourceChanges(t)
}

func TestOneOffNoHiddenResourceEvents(t *testing.T) {
	t.Parallel()
	e := newOneOffEventEnv(t)
	e.merge(t)
	if err := e.svc.RecordMilestonePullRequest(t.Context(), e.milestone, prRecord(7)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ClearMilestonePullRequest(t.Context(), e.milestone); err != nil {
		t.Fatal(err)
	}
	e.sourceChanges(t)

	is, ms := implicitRows(t, e.env.st, e.svc.projectID)
	hiddenIDs := map[string]bool{}
	for _, i := range is {
		hiddenIDs[domain.FormatID(domain.KindInitiative, i.ID)] = true
	}
	for _, m := range ms {
		hiddenIDs[domain.FormatID(domain.KindMilestone, m.ID)] = true
	}
	for _, ev := range eventsOf(t, e.env.st, e.svc.projectID) {
		if ev.Kind != domain.KindTask {
			t.Errorf("event %d is %s of kind %s, want a task event", ev.ID, ev.Type, ev.Kind)
		}
		for id := range hiddenIDs {
			if strings.Contains(string(ev.Payload), `"`+id+`"`) {
				t.Errorf("event %d (%s) payload names %s: %s", ev.ID, ev.Type, id, ev.Payload)
			}
		}
	}
}

func TestRealMilestoneEventsUnchanged(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	ctx := t.Context()
	pid := projectOf(t, e)
	base := len(eventsOf(t, e.st, pid))

	if err := e.svc.RecordMilestonePullRequest(ctx, e.milestone, prRecord(7)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ClearMilestonePullRequest(ctx, e.milestone); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordMilestoneMerged(ctx, e.milestone, mergedTime); err != nil {
		t.Fatal(err)
	}
	requireTypes(t, eventsAfter(t, e.st, pid, base), event.PullRequestRecorded, event.PullRequestCleared, event.MilestoneMerged)

	base = len(eventsOf(t, e.st, pid))
	if _, err := e.svc.CreateInitiativeFromIssue(ctx, issuetracker.Issue{
		Ref:   issuetracker.Ref{Provider: "github", Namespace: "acme", Repository: "widgets", Number: 3},
		Title: "From issue",
	}); err != nil {
		t.Fatal(err)
	}
	requireTypes(t, eventsAfter(t, e.st, pid, base), event.InitiativeCreated, event.InitiativeSourceLinked)
}
