package service

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func TestServiceSearch(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := newIndexedService(t)
	svc := env.svc
	f := createAll(t, svc)
	env.drain(t)
	iid, _, _, did, _ := f.ids(t)

	if _, err := svc.Search(ctx, SearchInput{Query: "  "}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("blank query err = %v, want ErrInvalid", err)
	}
	if _, err := svc.Search(ctx, SearchInput{Query: "index", Kinds: []domain.Kind{domain.KindNote}}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("note kind err = %v, want ErrInvalid", err)
	}
	if _, err := svc.Search(ctx, SearchInput{Query: "index", Kinds: []domain.Kind{"bogus"}}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("bogus kind err = %v, want ErrInvalid", err)
	}
	if _, err := svc.Search(ctx, SearchInput{Query: "index", InitiativeID: iid + 1000}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown initiative err = %v, want ErrNotFound", err)
	}
	if _, err := newService(t, env.st, svc.projectID).Search(ctx, SearchInput{Query: "index"}); err == nil || !strings.Contains(err.Error(), "search index is not configured") {
		t.Errorf("nil index err = %v", err)
	}

	view, err := svc.Search(ctx, SearchInput{Query: "project wide notes"})
	if err != nil {
		t.Fatal(err)
	}
	if view.Mode != "vector" || view.Pending != 0 || view.Hits == nil || len(view.Hits) == 0 {
		t.Fatalf("view = %+v", view)
	}
	top := view.Hits[0]
	if top.ID != f.projectDoc.ID || top.Kind != "document" || top.Title != "Reference" || top.InitiativeID != "" || top.Snippet == "" {
		t.Errorf("top hit = %+v, want the project-wide document without an initiative", top)
	}
	var withInit *HitView
	for i := range view.Hits {
		if view.Hits[i].ID == f.initDoc.ID {
			withInit = &view.Hits[i]
		}
	}
	if withInit == nil || withInit.InitiativeID != f.initiative.ID || withInit.Title != "Design" {
		t.Errorf("initiative document hit = %+v", withInit)
	}

	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	var generic map[string]any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"mode", "hits", "pending"} {
		if _, ok := generic[k]; !ok {
			t.Errorf("JSON lacks %q: %s", k, raw)
		}
	}
	if _, ok := generic["warnings"]; ok {
		t.Errorf("JSON has empty warnings: %s", raw)
	}
	first := generic["hits"].([]any)[0].(map[string]any)
	for _, k := range []string{"id", "kind", "title", "score", "snippet"} {
		if _, ok := first[k]; !ok {
			t.Errorf("hit JSON lacks %q: %s", k, raw)
		}
	}
	if _, ok := first["initiative_id"]; ok {
		t.Errorf("project-wide hit has initiative_id: %s", raw)
	}

	scoped, err := svc.Search(ctx, SearchInput{Query: "index", InitiativeID: iid, Kinds: []domain.Kind{domain.KindDocument}})
	if err != nil {
		t.Fatal(err)
	}
	if len(scoped.Hits) != 1 || scoped.Hits[0].ID != domain.FormatID(domain.KindDocument, did) {
		t.Errorf("scoped hits = %+v", scoped.Hits)
	}

}

func TestServiceSearchLimitAndIsolation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := newIndexedService(t)
	env.svc.searchLimit = 1
	createAll(t, env.svc)
	env.drain(t)

	view, err := env.svc.Search(ctx, SearchInput{Query: "index"})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Hits) != 1 {
		t.Errorf("default limit gave %d hits, want 1", len(view.Hits))
	}
	view, err = env.svc.Search(ctx, SearchInput{Query: "index", Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Hits) != 3 {
		t.Errorf("explicit limit gave %d hits, want 3", len(view.Hits))
	}

	other := domain.Project{Slug: "other", Name: "Other"}
	mustCreate(t, env.st.CreateProject(ctx, &other))
	otherSvc, err := New(env.st, Options{ProjectID: other.ID, Index: env.index})
	if err != nil {
		t.Fatal(err)
	}
	view, err = otherSvc.Search(ctx, SearchInput{Query: "index"})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Hits) != 0 || view.Hits == nil {
		t.Errorf("other project hits = %+v, want an empty non-nil list", view.Hits)
	}
}
