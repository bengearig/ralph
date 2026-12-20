package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/store"
)

func testIssue() issuetracker.Issue {
	return issuetracker.Issue{
		Ref:      issuetracker.Ref{Provider: "github", Namespace: "acme", Repository: "widgets", Number: 12},
		Title:    "  Add widgets ",
		Body:     "Make them.\n",
		State:    issuetracker.StateOpen,
		URL:      "https://github.com/acme/widgets/issues/12",
		Revision: "rev-1",
	}
}

func TestCreateInitiativeFromIssue(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	issue := testIssue()

	v, err := svc.CreateInitiativeFromIssue(t.Context(), issue)
	if err != nil {
		t.Fatal(err)
	}
	if v.Title != "Add widgets" || v.Brief != issuetracker.Text(issue) {
		t.Fatalf("initiative = %q, %q; want the title and Text", v.Title, v.Brief)
	}
	id := parseID(t, v.ID)
	src, err := st.GetInitiativeSource(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if src.Provider != "github" || src.Namespace != "acme" || src.Repository != "widgets" || src.IssueNumber != 12 ||
		src.URL != issue.URL || src.Revision != "rev-1" {
		t.Errorf("source = %+v", src)
	}
	if src.SnapshotHash != issuetracker.Hash(v.Brief) {
		t.Errorf("SnapshotHash = %q, want the hash of the brief", src.SnapshotHash)
	}
	if src.CheckedAt.IsZero() || src.DriftFlagged() {
		t.Errorf("CheckedAt = %v, drift = %t; want a check time and no drift", src.CheckedAt, src.DriftFlagged())
	}
	requireTypes(t, eventsOf(t, st, p.ID), event.InitiativeCreated, event.InitiativeSourceLinked)
}

func TestCreateInitiativeFromIssueIsAtomic(t *testing.T) {
	t.Parallel()
	_, st, project := projectService(t)
	svc := newService(t, failingSourceStore{Store: st}, project.ID)

	if _, err := svc.CreateInitiativeFromIssue(t.Context(), testIssue()); !errors.Is(err, errInjected) {
		t.Fatalf("error = %v, want the injected failure", err)
	}
	got, err := st.ListInitiatives(t.Context(), store.InitiativeFilter{ProjectID: project.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("initiatives = %+v, want none", got)
	}
	if es := eventsOf(t, st, project.ID); len(es) != 0 {
		t.Errorf("events = %v, want none", typesOf(es))
	}
}

type failingSourceStore struct{ store.Store }

func (f failingSourceStore) InTx(ctx context.Context, fn func(store.Store) error) error {
	return f.Store.InTx(ctx, func(inner store.Store) error {
		return fn(failingSourceStore{Store: inner})
	})
}

func (failingSourceStore) CreateInitiativeSource(context.Context, *domain.InitiativeSource) error {
	return errInjected
}

func TestSecondInitiativeFromSameIssueIsAccepted(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	first, err := svc.CreateInitiativeFromIssue(t.Context(), testIssue())
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.CreateInitiativeFromIssue(t.Context(), testIssue())
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == second.ID {
		t.Fatalf("both initiatives are %s", first.ID)
	}
	srcs, err := st.ListInitiativeSourcesByIssue(t.Context(), p.ID, "github", "acme", "widgets", 12)
	if err != nil || len(srcs) != 2 {
		t.Fatalf("sources = %d, %v; want 2", len(srcs), err)
	}
}

func TestBlankTitleIsInvalid(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	issue := testIssue()
	issue.Title = " \n\t"
	if _, err := svc.CreateInitiativeFromIssue(t.Context(), issue); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "title") {
		t.Fatalf("error = %v, want ErrInvalid naming the title", err)
	}
	if es := eventsOf(t, st, p.ID); len(es) != 0 {
		t.Errorf("events = %v, want none", typesOf(es))
	}
}
