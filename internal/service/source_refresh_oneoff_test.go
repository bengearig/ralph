package service

import (
	"errors"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/issuetracker/fake"
	"github.com/bengearig/ralph/internal/store"
)

type oneOffRefreshEnv struct {
	env    indexedEnv
	svc    *Service
	fk     *fake.Tracker
	issue  issuetracker.Issue
	taskID int64
	hidden int64
}

// newOneOffRefreshEnv makes a one-off with the given description and criteria,
// linked to the fake tracker's issue, whose text then changes.
func newOneOffRefreshEnv(t *testing.T, description, criteria string) *oneOffRefreshEnv {
	t.Helper()
	env := newIndexedService(t)
	v, err := env.svc.CreateOneOff(t.Context(), OneOffInput{Title: "Fix it", Description: description, AcceptanceCriteria: criteria})
	if err != nil {
		t.Fatal(err)
	}
	is, _ := implicitRows(t, env.st, env.svc.projectID)
	issue := testIssue()
	src := domain.InitiativeSource{
		InitiativeID: is[0].ID,
		Provider:     issue.Ref.Provider, Namespace: issue.Ref.Namespace, Repository: issue.Ref.Repository, IssueNumber: issue.Ref.Number,
		URL:            issue.URL,
		SnapshotHash:   issuetracker.Hash(issuetracker.Text(issue)),
		Revision:       issue.Revision,
		CheckedAt:      refreshTime.Add(-48 * time.Hour),
		DriftFlaggedAt: refreshTime.Add(-24 * time.Hour),
	}
	if err := env.st.CreateInitiativeSource(t.Context(), &src); err != nil {
		t.Fatal(err)
	}
	fk := fake.New()
	issue.Body = "Rebuild the zorblax gasket.\n"
	issue.Revision = "rev-2"
	fk.Set(issue.Ref, issue)
	return &oneOffRefreshEnv{env: env, svc: env.svc.WithImplicit(), fk: fk, issue: issue, taskID: taskIDOf(t, v), hidden: is[0].ID}
}

func (e *oneOffRefreshEnv) task(t *testing.T) domain.Task {
	t.Helper()
	tk, err := e.env.st.GetTask(t.Context(), e.taskID)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func (e *oneOffRefreshEnv) notes(t *testing.T) []domain.TaskNote {
	t.Helper()
	notes, err := e.env.st.ListTaskNotes(t.Context(), e.taskID)
	if err != nil {
		t.Fatal(err)
	}
	return notes
}

func TestRefreshSourceOneOff(t *testing.T) {
	t.Parallel()
	e := newOneOffRefreshEnv(t, "Old description.", "It works.")
	text := issuetracker.Text(e.issue)

	view, err := e.svc.RefreshSource(t.Context(), e.hidden, e.fk, refreshTime)
	if err != nil {
		t.Fatal(err)
	}
	if view.Drift || view.Revision != "rev-2" || !view.CheckedAt.Equal(refreshTime) {
		t.Errorf("view = %+v", view)
	}
	tk := e.task(t)
	if tk.Description != text || tk.AcceptanceCriteria != "It works." || tk.Title != "Fix it" || tk.Status != domain.StatusTodo {
		t.Errorf("task = %+v", tk)
	}
	i, err := e.env.st.GetInitiative(t.Context(), e.hidden)
	if err != nil {
		t.Fatal(err)
	}
	if i.Brief != text || i.Title != "Fix it" {
		t.Errorf("hidden initiative = %+v", i)
	}
	notes := e.notes(t)
	want := "Description before refresh from acme/widgets#12 (2026-12-20):\nOld description."
	if len(notes) != 1 || notes[0].Kind != domain.NoteGeneral || notes[0].Body != want {
		t.Errorf("notes = %+v, want one NOTE %q", notes, want)
	}
	src, err := e.env.st.GetInitiativeSource(t.Context(), e.hidden)
	if err != nil {
		t.Fatal(err)
	}
	if src.SnapshotHash != issuetracker.Hash(text) || src.Revision != "rev-2" || !src.CheckedAt.Equal(refreshTime) || src.DriftFlagged() {
		t.Errorf("source = %+v", src)
	}
	docs, err := e.svc.ListDocuments(t.Context(), DocumentFilter{InitiativeID: e.hidden})
	if err != nil || len(docs) != 0 {
		t.Errorf("documents = %+v, %v; want none", docs, err)
	}
}

func TestRefreshSourceOneOffKeepsStatus(t *testing.T) {
	t.Parallel()
	e := newOneOffRefreshEnv(t, "Old description.", "It works.")
	if _, err := e.svc.SetTaskStatus(t.Context(), e.taskID, domain.StatusInProgress, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetTaskStatus(t.Context(), e.taskID, domain.StatusDone, "finished"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RefreshSource(t.Context(), e.hidden, e.fk, refreshTime); err != nil {
		t.Fatal(err)
	}
	tk := e.task(t)
	if tk.Status != domain.StatusDone || tk.Description != issuetracker.Text(e.issue) {
		t.Errorf("task = %+v, want DONE with the issue text", tk)
	}
}

func TestRefreshSourceOneOffTrackerFailureChangesNothing(t *testing.T) {
	t.Parallel()
	e := newOneOffRefreshEnv(t, "Old description.", "It works.")
	e.fk.SetReadError(e.issue.Ref, errors.New("tracker down"))
	before := e.task(t)
	srcBefore, err := e.env.st.GetInitiativeSource(t.Context(), e.hidden)
	if err != nil {
		t.Fatal(err)
	}
	events := len(eventsOf(t, e.env.st, e.env.svc.projectID))

	if _, err := e.svc.RefreshSource(t.Context(), e.hidden, e.fk, refreshTime); err == nil {
		t.Fatal("RefreshSource succeeded against an unreachable tracker")
	}
	if got := e.task(t); got != before {
		t.Errorf("task = %+v, want %+v", got, before)
	}
	if n := len(e.notes(t)); n != 0 {
		t.Errorf("notes = %d, want none", n)
	}
	src, err := e.env.st.GetInitiativeSource(t.Context(), e.hidden)
	if err != nil || src != srcBefore {
		t.Errorf("source = %+v, %v; want %+v", src, err, srcBefore)
	}
	if n := len(eventsOf(t, e.env.st, e.env.svc.projectID)); n != events {
		t.Errorf("events = %d, want %d", n, events)
	}
}

func TestRefreshSourceOneOffEmptyDescriptionAddsNoNote(t *testing.T) {
	t.Parallel()
	e := newOneOffRefreshEnv(t, "", "")
	if _, err := e.svc.RefreshSource(t.Context(), e.hidden, e.fk, refreshTime); err != nil {
		t.Fatal(err)
	}
	tk := e.task(t)
	if tk.Description != issuetracker.Text(e.issue) || tk.Status != domain.StatusProposed {
		t.Errorf("task = %+v", tk)
	}
	if n := len(e.notes(t)); n != 0 {
		t.Errorf("notes = %d, want none", n)
	}
}

func TestRefreshSourceOneOffHiddenWithoutImplicitIsNotFound(t *testing.T) {
	t.Parallel()
	e := newOneOffRefreshEnv(t, "Old.", "Ok.")
	if _, err := e.env.svc.RefreshSource(t.Context(), e.hidden, e.fk, refreshTime); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RefreshSource = %v, want ErrNotFound", err)
	}
}

func TestRefreshSourceInitiativeUnchanged(t *testing.T) {
	t.Parallel()
	e := newCheckEnv(t)
	e.change("New text.", "rev-2")
	res, err := e.svc.RefreshSourceKeepingBrief(t.Context(), e.id, e.fk, refreshTime)
	if err != nil {
		t.Fatal(err)
	}
	if res.PreviousBrief == "" {
		t.Error("the initiative path did not create its brief document")
	}
	docs, err := e.svc.ListDocuments(t.Context(), DocumentFilter{InitiativeID: e.id, Kind: domain.DocBrief})
	if err != nil || len(docs) != 1 {
		t.Errorf("documents = %+v, %v; want one brief document", docs, err)
	}
}
