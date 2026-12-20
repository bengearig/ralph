package service

import (
	"errors"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/issuetracker/fake"
	"github.com/bengearig/ralph/internal/store"
)

var refreshTime = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

func countEvents(t *testing.T, st store.Store, projectID int64, typ event.Type) int {
	t.Helper()
	n := 0
	for _, ev := range eventsOf(t, st, projectID) {
		if ev.Type == typ {
			n++
		}
	}
	return n
}

func TestRefreshReplacesBriefKeepsPrevious(t *testing.T) {
	t.Parallel()
	env := newIndexedService(t)
	issue := testIssue()
	v, err := env.svc.CreateInitiativeFromIssue(t.Context(), issue)
	if err != nil {
		t.Fatal(err)
	}
	id := parseID(t, v.ID)
	fk := fake.New()
	issue.Body = "Rebuild the zorblax gasket.\n"
	issue.Revision = "rev-2"
	fk.Set(issue.Ref, issue)
	if _, err := env.svc.CheckSource(t.Context(), id, fk, refreshTime.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	project := env.svc.projectID
	updated := countEvents(t, env.st, project, event.InitiativeUpdated)
	created := countEvents(t, env.st, project, event.DocumentCreated)
	sourceUpdated := countEvents(t, env.st, project, event.InitiativeSourceUpdated)

	got, err := env.svc.RefreshSource(t.Context(), id, fk, refreshTime)
	if err != nil {
		t.Fatal(err)
	}
	if got.Drift || got.Revision != "rev-2" || !got.CheckedAt.Equal(refreshTime) || !got.DriftFlaggedAt.IsZero() {
		t.Errorf("view = %+v", got)
	}
	i, err := env.st.GetInitiative(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if want := issuetracker.Text(issue); i.Brief != want {
		t.Errorf("brief = %q, want %q", i.Brief, want)
	}
	if i.Title != "Add widgets" {
		t.Errorf("title = %q, want it unchanged", i.Title)
	}
	src, err := env.st.GetInitiativeSource(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if src.SnapshotHash != issuetracker.Hash(issuetracker.Text(issue)) || src.Revision != "rev-2" || src.DriftFlagged() {
		t.Errorf("source = %+v", src)
	}
	docs, err := env.svc.ListDocuments(t.Context(), DocumentFilter{InitiativeID: id, Kind: domain.DocBrief})
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 || docs[0].Title != "Brief before refresh from acme/widgets#12 (2026-12-20)" {
		t.Fatalf("documents = %+v", docs)
	}
	doc, err := env.svc.GetDocument(t.Context(), mustDocID(t, docs[0].ID))
	if err != nil {
		t.Fatal(err)
	}
	if doc.Body != v.Brief {
		t.Errorf("kept brief = %q, want %q", doc.Body, v.Brief)
	}
	if n := countEvents(t, env.st, project, event.InitiativeUpdated) - updated; n != 1 {
		t.Errorf("initiative.updated events = %d, want 1", n)
	}
	if n := countEvents(t, env.st, project, event.DocumentCreated) - created; n != 1 {
		t.Errorf("document.created events = %d, want 1", n)
	}
	if n := countEvents(t, env.st, project, event.InitiativeSourceUpdated) - sourceUpdated; n != 1 {
		t.Errorf("initiative.source_updated events = %d, want 1", n)
	}
	env.drain(t)
	res, err := env.svc.Search(t.Context(), SearchInput{Query: "Rebuild the zorblax gasket."})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, h := range res.Hits {
		if h.ID == v.ID {
			found = true
		}
	}
	if !found {
		t.Errorf("search hits = %+v, want the initiative", res.Hits)
	}
}

func TestRefreshWithEmptyPreviousBriefMakesNoDocument(t *testing.T) {
	t.Parallel()
	e := newCheckEnv(t)
	empty := ""
	if _, err := e.svc.UpdateInitiative(t.Context(), e.id, InitiativePatch{Brief: &empty}); err != nil {
		t.Fatal(err)
	}
	e.change("New text.", "rev-2")
	if _, err := e.svc.RefreshSource(t.Context(), e.id, e.fk, refreshTime); err != nil {
		t.Fatal(err)
	}
	docs, err := e.svc.ListDocuments(t.Context(), DocumentFilter{InitiativeID: e.id})
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 0 {
		t.Errorf("documents = %+v, want none", docs)
	}
	i, err := e.st.GetInitiative(t.Context(), e.id)
	if err != nil {
		t.Fatal(err)
	}
	if want := issuetracker.Text(e.issue); i.Brief != want {
		t.Errorf("brief = %q, want %q", i.Brief, want)
	}
}

func TestRefreshUnreachableChangesNothing(t *testing.T) {
	t.Parallel()
	e := newCheckEnv(t)
	before := e.source(t)
	events := len(eventsOf(t, e.st, e.project.ID))
	e.fk.SetReadError(e.ref, errors.New("tracker down"))

	if _, err := e.svc.RefreshSource(t.Context(), e.id, e.fk, refreshTime); err == nil {
		t.Fatal("RefreshSource succeeded against an unreachable tracker")
	}
	if got := e.source(t); got != before {
		t.Errorf("source = %+v, want %+v", got, before)
	}
	e.requireBrief(t)
	docs, err := e.svc.ListDocuments(t.Context(), DocumentFilter{InitiativeID: e.id})
	if err != nil || len(docs) != 0 {
		t.Errorf("documents = %+v, %v; want none", docs, err)
	}
	if n := len(eventsOf(t, e.st, e.project.ID)); n != events {
		t.Errorf("events = %d, want %d", n, events)
	}
}

func TestRefreshWithoutSourceAndArchived(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 0)
	id := newInitiative(t, svc, "Plain")
	if _, err := svc.RefreshSource(t.Context(), id, fake.New(), refreshTime); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("without source: error = %v, want ErrNotFound", err)
	}

	e := newCheckEnv(t)
	e.change("New text.", "rev-2")
	if _, err := e.svc.ArchiveInitiative(t.Context(), e.id, DocumentChoice{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RefreshSource(t.Context(), e.id, e.fk, refreshTime); !errors.Is(err, ErrArchived) {
		t.Errorf("archived: error = %v, want ErrArchived", err)
	}
	e.requireBrief(t)
}

func TestRefreshThenCheckFindsNoDrift(t *testing.T) {
	t.Parallel()
	e := newCheckEnv(t)
	e.change("New text.", "rev-2")
	if _, err := e.svc.CheckSource(t.Context(), e.id, e.fk, refreshTime); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RefreshSource(t.Context(), e.id, e.fk, refreshTime.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.CheckSource(t.Context(), e.id, e.fk, refreshTime.Add(2*time.Hour))
	if err != nil || res.State != DriftNone {
		t.Fatalf("check after refresh = %+v, %v; want no_drift", res, err)
	}
}

func TestInitiativeViewCarriesSource(t *testing.T) {
	t.Parallel()
	e := newCheckEnv(t)
	plain := newInitiative(t, e.svc, "Plain")
	e.change("New text.", "rev-2")
	if _, err := e.svc.CheckSource(t.Context(), e.id, e.fk, refreshTime); err != nil {
		t.Fatal(err)
	}

	got, err := e.svc.GetInitiative(t.Context(), e.id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Source == nil || !got.Source.Drift || got.Source.Namespace != "acme" || got.Source.Number != 12 || !got.Source.DriftFlaggedAt.Equal(refreshTime) {
		t.Errorf("get source = %+v", got.Source)
	}
	if v, err := e.svc.GetInitiative(t.Context(), plain); err != nil || v.Source != nil {
		t.Errorf("plain get = %+v, %v; want no source", v.Source, err)
	}
	all, err := e.svc.ListInitiatives(t.Context(), ListOptions{})
	if err != nil || len(all) != 2 {
		t.Fatalf("list = %+v, %v", all, err)
	}
	if all[0].Source == nil || !all[0].Source.Drift || all[0].Source.URL != "https://github.com/acme/widgets/issues/12" {
		t.Errorf("list source = %+v", all[0].Source)
	}
	if all[1].Source != nil {
		t.Errorf("plain list source = %+v, want none", all[1].Source)
	}
}

func mustDocID(t *testing.T, s string) int64 {
	t.Helper()
	id, err := domain.ParseID(domain.KindDocument, s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}
