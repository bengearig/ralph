package service

import (
	"errors"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/store"
)

func TestCreateOneOffFromIssue(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	issue := testIssue()

	v, err := svc.CreateOneOffFromIssue(t.Context(), issue)
	if err != nil {
		t.Fatal(err)
	}
	text := issuetracker.Text(issue)
	if v.Status != string(domain.StatusProposed) || !v.OneOff || v.Title != "Add widgets" || v.Description != text || v.AcceptanceCriteria != "" {
		t.Fatalf("view = %+v, want a PROPOSED one-off with the issue's title and text", v)
	}
	if v.Source == nil || v.Source.Number != 12 || v.Source.URL != issue.URL || v.Source.Repository != "widgets" {
		t.Errorf("Source = %+v, want the issue link", v.Source)
	}

	is, ms := implicitRows(t, st, p.ID)
	if len(is) != 1 || len(ms) != 1 || is[0].Brief != text {
		t.Fatalf("implicit rows = %+v, %+v; want one initiative whose brief is the description", is, ms)
	}
	src, err := st.GetInitiativeSource(t.Context(), is[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if src.Provider != "github" || src.Namespace != "acme" || src.Repository != "widgets" || src.IssueNumber != 12 ||
		src.URL != issue.URL || src.Revision != "rev-1" {
		t.Errorf("source = %+v", src)
	}
	if src.SnapshotHash != issuetracker.Hash(v.Description) {
		t.Errorf("SnapshotHash = %q, want the hash of the description", src.SnapshotHash)
	}
	if src.CheckedAt.IsZero() || src.DriftFlagged() {
		t.Errorf("CheckedAt = %v, drift = %t; want a check time and no drift", src.CheckedAt, src.DriftFlagged())
	}
	requireTypes(t, eventsOf(t, st, p.ID), event.TaskCreated)
}

func TestCreateOneOffFromIssueBlankTitle(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	issue := testIssue()
	issue.Title = "  "

	if _, err := svc.CreateOneOffFromIssue(t.Context(), issue); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("error = %v, want domain.ErrInvalid", err)
	}
	is, ms := implicitRows(t, st, p.ID)
	if len(is) != 0 || len(ms) != 0 {
		t.Errorf("rows = %+v, %+v; want none", is, ms)
	}
	if es := eventsOf(t, st, p.ID); len(es) != 0 {
		t.Errorf("events = %v, want none", typesOf(es))
	}
}

func TestCreateOneOffFromIssueIsAtomic(t *testing.T) {
	t.Parallel()
	_, st, project := projectService(t)
	svc := newService(t, failingSourceStore{Store: st}, project.ID)

	if _, err := svc.CreateOneOffFromIssue(t.Context(), testIssue()); !errors.Is(err, errInjected) {
		t.Fatalf("error = %v, want the injected failure", err)
	}
	is, ms := implicitRows(t, st, project.ID)
	if len(is) != 0 || len(ms) != 0 {
		t.Errorf("rows = %+v, %+v; want none", is, ms)
	}
	ts, err := st.ListTasks(t.Context(), store.TaskFilter{ProjectID: project.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 0 {
		t.Errorf("tasks = %+v, want none", ts)
	}
	if es := eventsOf(t, st, project.ID); len(es) != 0 {
		t.Errorf("events = %v, want none", typesOf(es))
	}
}

func TestCreateOneOffFromIssueTwice(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	first, err := svc.CreateOneOffFromIssue(t.Context(), testIssue())
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.CreateOneOffFromIssue(t.Context(), testIssue())
	if err != nil {
		t.Fatalf("second one-off from the same issue: %v", err)
	}
	if first.ID == second.ID {
		t.Errorf("both one-offs are %s", first.ID)
	}
	if is, _ := implicitRows(t, st, p.ID); len(is) != 2 {
		t.Errorf("implicit initiatives = %d, want 2", len(is))
	}
}
