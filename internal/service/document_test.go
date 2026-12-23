package service

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

func strPtr(s string) *string { return &s }

func newDocument(t *testing.T, svc *Service, in DocumentInput) DocumentView {
	t.Helper()
	v, err := svc.CreateDocument(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func docID(t *testing.T, v DocumentView) int64 {
	t.Helper()
	id, err := domain.ParseID(domain.KindDocument, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCreateDocument(t *testing.T) {
	t.Parallel()
	svc, st, _ := projectService(t)
	ctx := t.Context()
	init1 := newInitiative(t, svc, "One")
	init2 := newInitiative(t, svc, "Two")

	v, err := svc.CreateDocument(ctx, DocumentInput{Kind: domain.DocDesign, Title: "  Data Model  ", Body: "\n body \n"})
	if err != nil {
		t.Fatal(err)
	}
	if v.ID != "D-1" || v.Slug != "data-model" || v.Title != "Data Model" || v.Body != "body" || v.Kind != "design" || v.InitiativeID != "" {
		t.Errorf("project-wide view = %+v", v)
	}
	dup, err := svc.CreateDocument(ctx, DocumentInput{Kind: domain.DocDesign, Title: "Data Model"})
	if err != nil {
		t.Fatal(err)
	}
	if dup.Slug != "data-model-2" {
		t.Errorf("duplicate slug = %q, want data-model-2", dup.Slug)
	}

	inInit, err := svc.CreateDocument(ctx, DocumentInput{InitiativeID: init1, Kind: domain.DocDesign, Title: "Data Model"})
	if err != nil {
		t.Fatal(err)
	}
	if inInit.Slug != "data-model" || inInit.InitiativeID != "I-1" {
		t.Errorf("initiative view = %+v", inInit)
	}
	other, err := svc.CreateDocument(ctx, DocumentInput{InitiativeID: init2, Kind: domain.DocNote, Title: "Data Model"})
	if err != nil {
		t.Fatal(err)
	}
	if other.Slug != "data-model" {
		t.Errorf("other initiative slug = %q", other.Slug)
	}
	again, err := svc.CreateDocument(ctx, DocumentInput{InitiativeID: init1, Kind: domain.DocDesign, Title: "Data Model"})
	if err != nil {
		t.Fatal(err)
	}
	if again.Slug != "data-model-2" {
		t.Errorf("same initiative duplicate slug = %q", again.Slug)
	}

	explicit, err := svc.CreateDocument(ctx, DocumentInput{Kind: domain.DocNote, Title: "Whatever", Slug: "chosen"})
	if err != nil {
		t.Fatal(err)
	}
	if explicit.Slug != "chosen" {
		t.Errorf("explicit slug = %q", explicit.Slug)
	}
	if _, err := svc.CreateDocument(ctx, DocumentInput{Kind: domain.DocNote, Title: "Else", Slug: "chosen"}); !errors.Is(err, store.ErrConflict) {
		t.Errorf("explicit duplicate slug error = %v, want store.ErrConflict", err)
	}
	if _, err := svc.CreateDocument(ctx, DocumentInput{Kind: domain.DocNote, Title: "Else", Slug: "Bad Slug"}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("bad slug error = %v, want domain.ErrInvalid", err)
	}
	fallback, err := svc.CreateDocument(ctx, DocumentInput{Kind: domain.DocReference, Title: "!!!"})
	if err != nil {
		t.Fatal(err)
	}
	if fallback.Slug != "reference" {
		t.Errorf("fallback slug = %q, want reference", fallback.Slug)
	}

	if _, err := svc.CreateDocument(ctx, DocumentInput{Kind: "bogus", Title: "X"}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("bad kind error = %v, want domain.ErrInvalid", err)
	}
	if _, err := svc.CreateDocument(ctx, DocumentInput{Kind: domain.DocNote, Title: "  "}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("blank title error = %v, want domain.ErrInvalid", err)
	}

	mustCreate(t, st.SetInitiativeArchived(ctx, init2, time.Now()))
	if _, err := svc.CreateDocument(ctx, DocumentInput{InitiativeID: init2, Kind: domain.DocNote, Title: "Late"}); !errors.Is(err, ErrArchived) {
		t.Errorf("archived initiative error = %v, want ErrArchived", err)
	}

	twoSt, w1, w2 := twoWorlds(t)
	foreign := newService(t, twoSt, w1.project.ID)
	if _, err := foreign.CreateDocument(ctx, DocumentInput{InitiativeID: w2.initiative.ID, Kind: domain.DocNote, Title: "X"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("other project's initiative error = %v, want store.ErrNotFound", err)
	}
}

func TestListDocuments(t *testing.T) {
	t.Parallel()
	svc, st, _ := projectService(t)
	ctx := t.Context()
	i1 := newInitiative(t, svc, "One")
	i2 := newInitiative(t, svc, "Two")
	p1 := newDocument(t, svc, DocumentInput{Kind: domain.DocReference, Title: "P1", Body: "text"})
	a1 := newDocument(t, svc, DocumentInput{InitiativeID: i1, Kind: domain.DocDesign, Title: "A1", Body: "text"})
	b1 := newDocument(t, svc, DocumentInput{InitiativeID: i2, Kind: domain.DocDesign, Title: "B1"})
	p2 := newDocument(t, svc, DocumentInput{Kind: domain.DocDesign, Title: "P2"})

	check := func(name string, f DocumentFilter, want ...DocumentView) {
		t.Helper()
		got, err := svc.ListDocuments(ctx, f)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var ids, wantIDs []string
		for _, v := range got {
			ids = append(ids, v.ID)
			if v.Body != "" {
				t.Errorf("%s: %s has a body in a list", name, v.ID)
			}
		}
		for _, v := range want {
			wantIDs = append(wantIDs, v.ID)
		}
		if strings.Join(ids, ",") != strings.Join(wantIDs, ",") {
			t.Errorf("%s: ids = %v, want %v", name, ids, wantIDs)
		}
	}
	check("both", DocumentFilter{}, p1, a1, b1, p2)
	check("initiative", DocumentFilter{InitiativeID: i1}, a1)
	check("project only", DocumentFilter{ProjectOnly: true}, p1, p2)
	check("kind", DocumentFilter{Kind: domain.DocDesign}, a1, b1, p2)
	check("kind in scope", DocumentFilter{ProjectOnly: true, Kind: domain.DocDesign}, p2)

	if _, err := svc.ListDocuments(ctx, DocumentFilter{InitiativeID: i1, ProjectOnly: true}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("combined filter error = %v, want domain.ErrInvalid", err)
	}
	if _, err := svc.ListDocuments(ctx, DocumentFilter{Kind: "bogus"}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("bad kind error = %v, want domain.ErrInvalid", err)
	}
	if _, err := svc.ListDocuments(ctx, DocumentFilter{InitiativeID: 999}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown initiative error = %v, want store.ErrNotFound", err)
	}

	mustCreate(t, st.SetDocumentArchived(ctx, docID(t, p2), time.Now()))
	mustCreate(t, st.SetInitiativeArchived(ctx, i2, time.Now()))
	check("hidden archive", DocumentFilter{}, p1, a1)
	check("hidden initiative", DocumentFilter{InitiativeID: i2})
	all, err := svc.ListDocuments(ctx, DocumentFilter{IncludeArchived: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 4 {
		t.Fatalf("include archived listed %d documents, want 4", len(all))
	}
	for _, v := range all {
		wantArchived := v.ID == p2.ID || v.ID == b1.ID
		if v.Archived != wantArchived {
			t.Errorf("%s archived = %v, want %v", v.ID, v.Archived, wantArchived)
		}
	}

	got, err := svc.GetDocument(ctx, docID(t, p1))
	if err != nil {
		t.Fatal(err)
	}
	if got.Body != "text" {
		t.Errorf("Get body = %q, want text", got.Body)
	}
	gb, err := svc.GetDocument(ctx, docID(t, b1))
	if err != nil {
		t.Fatal(err)
	}
	if !gb.Archived || gb.ArchivedAt != "" {
		t.Errorf("document of an archived initiative = %+v", gb)
	}
	if _, err := svc.GetDocument(ctx, 999); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("missing document error = %v, want store.ErrNotFound", err)
	}
}

func TestUpdateDocumentUnchanged(t *testing.T) {
	t.Parallel()
	svc, st, p := projectService(t)
	ctx := t.Context()
	in := newInitiative(t, svc, "One")
	v := newDocument(t, svc, DocumentInput{InitiativeID: in, Kind: domain.DocNote, Title: "Title", Body: "body"})
	id := docID(t, v)
	stored, err := svc.GetDocument(ctx, id)
	mustCreate(t, err)

	kind := domain.DocNote
	for name, patch := range map[string]DocumentPatch{
		"empty":         {},
		"stored values": {Kind: &kind, Title: strPtr("  Title "), Body: strPtr("\n body \n")},
	} {
		row, err := st.GetDocument(ctx, id)
		mustCreate(t, err)
		events := len(eventsOf(t, st, p.ID))
		got, err := svc.UpdateDocument(ctx, id, patch)
		if err != nil || !reflect.DeepEqual(got, stored) {
			t.Errorf("%s: view = %+v, %v; want %+v", name, got, err, stored)
		}
		after, err := st.GetDocument(ctx, id)
		mustCreate(t, err)
		if !after.UpdatedAt.Equal(row.UpdatedAt) {
			t.Errorf("%s: updated_at moved from %v to %v", name, row.UpdatedAt, after.UpdatedAt)
		}
		requireTypes(t, eventsAfter(t, st, p.ID, events))
	}

	row, err := st.GetDocument(ctx, id)
	mustCreate(t, err)
	events := len(eventsOf(t, st, p.ID))
	_, err = svc.UpdateDocument(ctx, id, DocumentPatch{Body: strPtr("other")})
	mustCreate(t, err)
	after, err := st.GetDocument(ctx, id)
	mustCreate(t, err)
	if !after.UpdatedAt.After(row.UpdatedAt) {
		t.Errorf("a change left updated_at at %v", row.UpdatedAt)
	}
	requireTypes(t, eventsAfter(t, st, p.ID, events), event.DocumentUpdated)

	mustCreate(t, st.SetInitiativeArchived(ctx, in, time.Now()))
	if _, err := svc.UpdateDocument(ctx, id, DocumentPatch{}); !errors.Is(err, ErrArchived) {
		t.Errorf("archived: err = %v, want ErrArchived", err)
	}
}

func TestUpdateDocument(t *testing.T) {
	t.Parallel()
	svc, st, _ := projectService(t)
	ctx := t.Context()
	in := newInitiative(t, svc, "One")
	v := newDocument(t, svc, DocumentInput{InitiativeID: in, Kind: domain.DocNote, Title: "Old", Body: "old"})
	id := docID(t, v)

	kind := domain.DocDecision
	got, err := svc.UpdateDocument(ctx, id, DocumentPatch{Kind: &kind, Title: strPtr("  New  "), Body: strPtr("\n new body \n")})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "decision" || got.Title != "New" || got.Body != "new body" || got.Slug != v.Slug || got.InitiativeID != "I-1" {
		t.Errorf("updated view = %+v", got)
	}
	again, err := svc.UpdateDocument(ctx, id, DocumentPatch{})
	if err != nil {
		t.Fatal(err)
	}
	if again.Title != "New" || again.Body != "new body" {
		t.Errorf("empty patch changed the document: %+v", again)
	}

	if _, err := svc.UpdateDocument(ctx, id, DocumentPatch{Title: strPtr("  ")}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("blank title error = %v, want domain.ErrInvalid", err)
	}
	bad := domain.DocKind("bogus")
	if _, err := svc.UpdateDocument(ctx, id, DocumentPatch{Kind: &bad}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("bad kind error = %v, want domain.ErrInvalid", err)
	}
	if _, err := svc.UpdateDocument(ctx, 999, DocumentPatch{}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("missing document error = %v, want store.ErrNotFound", err)
	}

	mustCreate(t, st.SetDocumentArchived(ctx, id, time.Now()))
	if _, err := svc.UpdateDocument(ctx, id, DocumentPatch{Body: strPtr("x")}); !errors.Is(err, ErrArchived) {
		t.Errorf("archived document error = %v, want ErrArchived", err)
	}
	mustCreate(t, st.SetDocumentArchived(ctx, id, time.Time{}))
	mustCreate(t, st.SetInitiativeArchived(ctx, in, time.Now()))
	if _, err := svc.UpdateDocument(ctx, id, DocumentPatch{Body: strPtr("x")}); !errors.Is(err, ErrArchived) {
		t.Errorf("archived initiative error = %v, want ErrArchived", err)
	}
}

func TestPromoteAndReturn(t *testing.T) {
	t.Parallel()
	svc, st, _ := projectService(t)
	ctx := t.Context()
	in := newInitiative(t, svc, "One")
	v := newDocument(t, svc, DocumentInput{InitiativeID: in, Kind: domain.DocDesign, Title: "Design", Body: "body"})
	id := docID(t, v)

	if _, err := svc.ReturnDocument(ctx, id, ""); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("returning a never-promoted document error = %v, want domain.ErrInvalid", err)
	}
	if _, err := svc.PromoteDocument(ctx, id, "Bad Slug"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("bad slug error = %v, want domain.ErrInvalid", err)
	}

	p, err := svc.PromoteDocument(ctx, id, "")
	if err != nil {
		t.Fatal(err)
	}
	if p.InitiativeID != "" || p.OriginInitiativeID != "I-1" || p.Slug != "design" || p.Body != "body" || p.Archived {
		t.Errorf("promoted view = %+v", p)
	}
	got, err := svc.GetDocument(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, p) {
		t.Errorf("Get after promote = %+v, want %+v", got, p)
	}
	if _, err := svc.PromoteDocument(ctx, id, ""); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("promoting a project-wide document error = %v, want domain.ErrInvalid", err)
	}

	r, err := svc.ReturnDocument(ctx, id, "")
	if err != nil {
		t.Fatal(err)
	}
	if r.InitiativeID != "I-1" || r.OriginInitiativeID != "" || r.Slug != "design" {
		t.Errorf("returned view = %+v", r)
	}
	stored, err := st.GetDocument(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if stored.InitiativeID == nil || *stored.InitiativeID != in || stored.OriginInitiativeID != nil {
		t.Errorf("stored scope = %v origin %v", stored.InitiativeID, stored.OriginInitiativeID)
	}

	clash := newDocument(t, svc, DocumentInput{Kind: domain.DocNote, Title: "Design"})
	_, err = svc.PromoteDocument(ctx, id, "")
	if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), clash.ID) {
		t.Fatalf("promote clash error = %v, want store.ErrConflict naming %s", err, clash.ID)
	}
	p, err = svc.PromoteDocument(ctx, id, "design-from-one")
	if err != nil {
		t.Fatal(err)
	}
	if p.Slug != "design-from-one" || p.OriginInitiativeID != "I-1" {
		t.Errorf("promoted with slug = %+v", p)
	}

	taken := newDocument(t, svc, DocumentInput{InitiativeID: in, Kind: domain.DocNote, Title: "Taken", Slug: "design-from-one"})
	_, err = svc.ReturnDocument(ctx, id, "")
	if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), taken.ID) {
		t.Fatalf("return clash error = %v, want store.ErrConflict naming %s", err, taken.ID)
	}
	r, err = svc.ReturnDocument(ctx, id, "design-back")
	if err != nil {
		t.Fatal(err)
	}
	if r.Slug != "design-back" || r.InitiativeID != "I-1" {
		t.Errorf("returned with slug = %+v", r)
	}

	p, err = svc.PromoteDocument(ctx, id, "")
	if err != nil {
		t.Fatal(err)
	}
	mustCreate(t, st.SetInitiativeArchived(ctx, in, time.Now()))
	if _, err := svc.ReturnDocument(ctx, id, ""); !errors.Is(err, ErrArchived) {
		t.Errorf("archived origin error = %v, want ErrArchived", err)
	}
	mustCreate(t, st.SetInitiativeArchived(ctx, in, time.Time{}))
	mustCreate(t, st.SetDocumentArchived(ctx, id, time.Now()))
	if _, err := svc.ReturnDocument(ctx, id, ""); !errors.Is(err, ErrArchived) {
		t.Errorf("archived document return error = %v, want ErrArchived", err)
	}
	other := newDocument(t, svc, DocumentInput{InitiativeID: in, Kind: domain.DocNote, Title: "Other"})
	otherID := docID(t, other)
	mustCreate(t, st.SetDocumentArchived(ctx, otherID, time.Now()))
	if _, err := svc.PromoteDocument(ctx, otherID, ""); !errors.Is(err, ErrArchived) {
		t.Errorf("archived document promote error = %v, want ErrArchived", err)
	}
	if p.OriginInitiativeID != "I-1" {
		t.Errorf("origin = %q", p.OriginInitiativeID)
	}
}

func TestDocumentsAreProjectScoped(t *testing.T) {
	t.Parallel()
	st, w1, w2 := twoWorlds(t)
	ctx := t.Context()
	svc2 := newService(t, st, w2.project.ID)

	for name, id := range map[string]int64{"initiative document": w1.initDoc.ID, "project document": w1.projectDoc.ID} {
		if _, err := svc2.GetDocument(ctx, id); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: Get error = %v, want store.ErrNotFound", name, err)
		}
		if _, err := svc2.UpdateDocument(ctx, id, DocumentPatch{Body: strPtr("x")}); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: Update error = %v, want store.ErrNotFound", name, err)
		}
		if _, err := svc2.PromoteDocument(ctx, id, ""); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: Promote error = %v, want store.ErrNotFound", name, err)
		}
		if _, err := svc2.ReturnDocument(ctx, id, ""); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: Return error = %v, want store.ErrNotFound", name, err)
		}
	}
	if _, err := svc2.ListDocuments(ctx, DocumentFilter{InitiativeID: w1.initiative.ID}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("List of another project's initiative error = %v, want store.ErrNotFound", err)
	}
	got, err := svc2.ListDocuments(ctx, DocumentFilter{IncludeArchived: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range got {
		if id := docID(t, v); id == w1.initDoc.ID || id == w1.projectDoc.ID {
			t.Errorf("list leaked %s", v.ID)
		}
	}
	if len(got) != 2 {
		t.Errorf("second project lists %d documents, want its own 2", len(got))
	}
}
