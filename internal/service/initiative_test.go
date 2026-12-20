package service

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

func projectService(t *testing.T) (*Service, store.Store, domain.Project) {
	t.Helper()
	st := openTestStore(t)
	implicit, err := store.EnsureImplicitProject(t.Context(), st, "Project")
	if err != nil {
		t.Fatal(err)
	}
	return newService(t, st, implicit.Project.ID), st, implicit.Project
}

func parseID(t *testing.T, display string) int64 {
	t.Helper()
	id, err := domain.ParseID(domain.KindInitiative, display)
	if err != nil {
		t.Fatalf("ParseID(%q): %v", display, err)
	}
	return id
}

func TestCreateInitiative(t *testing.T) {
	t.Parallel()
	svc, _, _ := projectService(t)
	ctx := t.Context()

	v, err := svc.CreateInitiative(ctx, InitiativeInput{Title: "  Build Things  ", Brief: "\n  line one\n\n  line two  \n"})
	if err != nil {
		t.Fatal(err)
	}
	if v.ID != "I-1" || v.Title != "Build Things" || v.Slug != "build-things" {
		t.Errorf("view = %+v", v)
	}
	if v.Brief != "line one\n\n  line two" {
		t.Errorf("brief = %q", v.Brief)
	}
	if v.CreatedAt == "" || v.CreatedAt != v.UpdatedAt || v.ArchivedAt != "" {
		t.Errorf("times: created %q updated %q archived %q", v.CreatedAt, v.UpdatedAt, v.ArchivedAt)
	}

	second, err := svc.CreateInitiative(ctx, InitiativeInput{Title: "Build Things"})
	if err != nil {
		t.Fatal(err)
	}
	if second.Slug != "build-things-2" {
		t.Errorf("second slug = %q, want build-things-2", second.Slug)
	}

	explicit, err := svc.CreateInitiative(ctx, InitiativeInput{Title: "Other", Slug: "my-slug"})
	if err != nil {
		t.Fatal(err)
	}
	if explicit.Slug != "my-slug" {
		t.Errorf("explicit slug = %q", explicit.Slug)
	}

	fallback, err := svc.CreateInitiative(ctx, InitiativeInput{Title: "!!!"})
	if err != nil {
		t.Fatal(err)
	}
	if fallback.Slug != "initiative" {
		t.Errorf("fallback slug = %q", fallback.Slug)
	}

	for _, title := range []string{"", "  \t\n"} {
		if _, err := svc.CreateInitiative(ctx, InitiativeInput{Title: title}); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("title %q error = %v, want domain.ErrInvalid", title, err)
		}
	}

	got, err := svc.GetInitiative(ctx, parseID(t, v.ID))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, v) {
		t.Errorf("Get = %+v, want %+v", got, v)
	}
}

func TestCreateInitiativeBelongsToServiceProject(t *testing.T) {
	t.Parallel()
	st, a, b := twoWorlds(t)
	svcA := newService(t, st, a.project.ID)
	svcB := newService(t, st, b.project.ID)
	ctx := t.Context()

	va, err := svcA.CreateInitiative(ctx, InitiativeInput{Title: "From A"})
	if err != nil {
		t.Fatal(err)
	}
	vb, err := svcB.CreateInitiative(ctx, InitiativeInput{Title: "From B"})
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name string
		svc  *Service
		own  InitiativeView
		peer InitiativeView
	}{{"A", svcA, va, vb}, {"B", svcB, vb, va}} {
		list, err := c.svc.ListInitiatives(ctx, ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != 2 || list[1].ID != c.own.ID {
			t.Errorf("%s list = %+v, want the seeded initiative then %s", c.name, list, c.own.ID)
		}
		for _, v := range list {
			if v.ID == c.peer.ID {
				t.Errorf("%s lists the other project's %s", c.name, v.ID)
			}
		}
		if _, err := c.svc.GetInitiative(ctx, parseID(t, c.peer.ID)); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s Get of the other project's initiative error = %v, want ErrNotFound", c.name, err)
		}
	}
}

func TestListInitiatives(t *testing.T) {
	t.Parallel()
	svc, st, _ := projectService(t)
	ctx := t.Context()

	var ids []int64
	for _, title := range []string{"One", "Two", "Three"} {
		v, err := svc.CreateInitiative(ctx, InitiativeInput{Title: title})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, parseID(t, v.ID))
	}
	if err := st.SetInitiativeArchived(ctx, ids[1], time.Now()); err != nil {
		t.Fatal(err)
	}

	assertIDs := func(name string, opts ListOptions, want ...string) {
		t.Helper()
		got, err := svc.ListInitiatives(ctx, opts)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) {
			t.Fatalf("%s = %+v, want IDs %v", name, got, want)
		}
		for n, v := range got {
			if v.ID != want[n] {
				t.Errorf("%s[%d] = %s, want %s", name, n, v.ID, want[n])
			}
		}
	}
	assertIDs("default", ListOptions{}, "I-1", "I-3")
	assertIDs("include archived", ListOptions{IncludeArchived: true}, "I-1", "I-2", "I-3")

	empty, _, _ := projectService(t)
	got, err := empty.ListInitiatives(ctx, ListOptions{})
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("empty list = %#v, %v; want a non-nil empty slice", got, err)
	}
}

func TestUpdateInitiative(t *testing.T) {
	t.Parallel()
	svc, st, _ := projectService(t)
	ctx := t.Context()
	str := func(s string) *string { return &s }

	created, err := svc.CreateInitiative(ctx, InitiativeInput{Title: "Original", Brief: "brief"})
	if err != nil {
		t.Fatal(err)
	}
	id := parseID(t, created.ID)
	updatedAt := func(v InitiativeView) time.Time {
		at, err := time.Parse(time.RFC3339, v.UpdatedAt)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}

	v, err := svc.UpdateInitiative(ctx, id, InitiativePatch{Title: str("  Renamed  ")})
	if err != nil {
		t.Fatal(err)
	}
	if v.Title != "Renamed" || v.Brief != "brief" || v.Slug != created.Slug {
		t.Errorf("title-only update = %+v", v)
	}
	if updatedAt(v).Before(updatedAt(created)) {
		t.Errorf("updated_at %s is before %s", v.UpdatedAt, created.UpdatedAt)
	}

	v, err = svc.UpdateInitiative(ctx, id, InitiativePatch{Brief: str("  new brief  ")})
	if err != nil {
		t.Fatal(err)
	}
	if v.Title != "Renamed" || v.Brief != "new brief" || v.Slug != created.Slug {
		t.Errorf("brief-only update = %+v", v)
	}

	v, err = svc.UpdateInitiative(ctx, id, InitiativePatch{Brief: str("")})
	if err != nil {
		t.Fatal(err)
	}
	if v.Brief != "" || v.Title != "Renamed" {
		t.Errorf("clearing update = %+v", v)
	}
	got, err := svc.GetInitiative(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Brief != "" || got.Title != "Renamed" || got.Slug != created.Slug {
		t.Errorf("stored = %+v", got)
	}

	if _, err := svc.UpdateInitiative(ctx, id, InitiativePatch{Title: str("   ")}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("blank title error = %v, want domain.ErrInvalid", err)
	}
	if _, err := svc.UpdateInitiative(ctx, 9999, InitiativePatch{Title: str("x")}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown ID error = %v, want ErrNotFound", err)
	}

	if err := st.SetInitiativeArchived(ctx, id, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateInitiative(ctx, id, InitiativePatch{Title: str("again")}); !errors.Is(err, ErrArchived) {
		t.Errorf("archived error = %v, want ErrArchived", err)
	}
}

// failingStore creates the initiative the second time, then fails, so a
// missing rollback would leave the row behind.
type failingStore struct {
	store.Store
	creates *int
}

var errInjected = errors.New("injected failure")

func (f failingStore) InTx(ctx context.Context, fn func(store.Store) error) error {
	return f.Store.InTx(ctx, func(inner store.Store) error {
		return fn(failingStore{Store: inner, creates: f.creates})
	})
}

func (f failingStore) CreateInitiative(ctx context.Context, i *domain.Initiative) error {
	*f.creates++
	if err := f.Store.CreateInitiative(ctx, i); err != nil {
		return err
	}
	if *f.creates == 2 {
		return errInjected
	}
	return nil
}

func TestInitiativeWritesAreTransactional(t *testing.T) {
	t.Parallel()
	_, st, project := projectService(t)
	ctx := t.Context()
	creates := 0
	svc := newService(t, failingStore{Store: st, creates: &creates}, project.ID)

	if _, err := svc.CreateInitiative(ctx, InitiativeInput{Title: "Kept"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateInitiative(ctx, InitiativeInput{Title: "Lost"}); !errors.Is(err, errInjected) {
		t.Fatalf("error = %v, want the injected failure", err)
	}

	got, err := st.ListInitiatives(ctx, store.InitiativeFilter{ProjectID: project.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Title != "Kept" {
		t.Errorf("initiatives = %+v, want only \"Kept\"", got)
	}
}

func TestInitiativeParentCardAndSprint(t *testing.T) {
	t.Parallel()
	svc, st, p := projectService(t)
	ctx := t.Context()

	v, err := svc.CreateInitiative(ctx, InitiativeInput{Title: "Alpha", ParentCard: " PROJ-123 ", Sprint: "  Sprint 42  "})
	if err != nil {
		t.Fatal(err)
	}
	if v.ParentCard != "PROJ-123" || v.Sprint != "Sprint 42" {
		t.Fatalf("created = %q, %q, want trimmed values", v.ParentCard, v.Sprint)
	}
	id := parseID(t, v.ID)

	got, err := svc.UpdateInitiative(ctx, id, InitiativePatch{Title: strPtr("Beta")})
	if err != nil {
		t.Fatal(err)
	}
	if got.ParentCard != "PROJ-123" || got.Sprint != "Sprint 42" {
		t.Errorf("update leaving them out = %q, %q, want kept", got.ParentCard, got.Sprint)
	}
	if got, err = svc.GetInitiative(ctx, id); err != nil || got.ParentCard != "PROJ-123" || got.Sprint != "Sprint 42" {
		t.Errorf("get = %+v, %v", got, err)
	}

	after := len(eventsOf(t, st, p.ID))
	if got, err = svc.UpdateInitiative(ctx, id, InitiativePatch{ParentCard: strPtr("A_B-9"), Sprint: strPtr(" Sprint 43 ")}); err != nil {
		t.Fatal(err)
	}
	if got.ParentCard != "A_B-9" || got.Sprint != "Sprint 43" {
		t.Errorf("changed = %q, %q", got.ParentCard, got.Sprint)
	}
	es := eventsAfter(t, st, p.ID, after)
	requireTypes(t, es, event.InitiativeUpdated)
	pl := decodeEvent(t, es[0])
	if resourceField(t, pl, "parent_card") != "A_B-9" || resourceField(t, pl, "sprint") != "Sprint 43" {
		t.Errorf("payload resource = %s, want the new values", pl.Resource)
	}

	after = len(eventsOf(t, st, p.ID))
	if _, err = svc.UpdateInitiative(ctx, id, InitiativePatch{ParentCard: strPtr("A_B-9"), Sprint: strPtr("Sprint 43")}); err != nil {
		t.Fatal(err)
	}
	if n := len(eventsOf(t, st, p.ID)); n != after {
		t.Errorf("update changing nothing recorded %d events", n-after)
	}

	if got, err = svc.UpdateInitiative(ctx, id, InitiativePatch{ParentCard: strPtr(""), Sprint: strPtr(" ")}); err != nil {
		t.Fatal(err)
	}
	if got.ParentCard != "" || got.Sprint != "" {
		t.Errorf("cleared = %q, %q", got.ParentCard, got.Sprint)
	}
	cleared := decodeEvent(t, eventsAfter(t, st, p.ID, after)[0])
	if resourceField(t, cleared, "parent_card") != nil || resourceField(t, cleared, "sprint") != nil {
		t.Errorf("cleared payload still carries parent_card: %s", cleared.Resource)
	}

	for _, key := range []string{"PROJ-123", "A_B-9"} {
		if _, err := svc.UpdateInitiative(ctx, id, InitiativePatch{ParentCard: strPtr(key)}); err != nil {
			t.Errorf("parent card %q: %v", key, err)
		}
	}
	long := strings.Repeat("s", 256)
	invalid := map[string]InitiativePatch{
		"lowercase":      {ParentCard: strPtr("proj-1")},
		"no dash":        {ParentCard: strPtr("PROJ123")},
		"no number":      {ParentCard: strPtr("PROJ-")},
		"newline":        {Sprint: strPtr("Sprint\n42")},
		"carriage":       {Sprint: strPtr("Sprint\r42")},
		"too long":       {Sprint: strPtr(long)},
		"invalid + good": {ParentCard: strPtr("bad"), Sprint: strPtr("fine")},
	}
	for name, patch := range invalid {
		if _, err := svc.UpdateInitiative(ctx, id, patch); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("update %s: err = %v, want ErrInvalid", name, err)
		}
	}
	if _, err := svc.CreateInitiative(ctx, InitiativeInput{Title: "Bad", ParentCard: "proj-1"}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("create with bad parent card: err = %v", err)
	}
	if _, err := svc.CreateInitiative(ctx, InitiativeInput{Title: "Bad", Sprint: long}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("create with long sprint: err = %v", err)
	}
	if _, err := svc.UpdateInitiative(ctx, id, InitiativePatch{Sprint: strPtr(strings.Repeat("s", 255))}); err != nil {
		t.Errorf("255-character sprint: %v", err)
	}
	if g, _ := svc.GetInitiative(ctx, id); g.ParentCard != "A_B-9" {
		t.Errorf("rejected updates changed the parent card to %q", g.ParentCard)
	}
}
