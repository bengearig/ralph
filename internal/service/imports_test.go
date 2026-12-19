package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"reflect"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func queueOne(t *testing.T, svc *Service, path, content string) string {
	t.Helper()
	out, err := svc.QueueImports(t.Context(), []ImportFile{{Path: path, Content: content}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || out[0].Path != path {
		t.Fatalf("outcomes = %+v", out)
	}
	return out[0].Outcome
}

func resolve(t *testing.T, svc *Service, path string, status domain.ImportStatus, note string) ImportView {
	t.Helper()
	v, err := svc.ResolveImport(t.Context(), path, status, note, nil)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestQueueImportsOutcomes(t *testing.T) {
	t.Parallel()
	svc, _, _ := projectService(t)
	ctx := t.Context()

	if got := queueOne(t, svc, "docs/a.md", "one"); got != OutcomeNew {
		t.Fatalf("first queue = %q, want new", got)
	}
	sum := sha256.Sum256([]byte("one"))
	v, err := svc.GetImport(ctx, "docs/a.md")
	if err != nil {
		t.Fatal(err)
	}
	if v.Status != "pending" || v.ContentHash != hex.EncodeToString(sum[:]) || v.Size != 3 || v.Content != "one" || v.Changed {
		t.Errorf("new view = %+v", v)
	}
	if got := queueOne(t, svc, "docs/a.md", "one"); got != OutcomeQueued {
		t.Errorf("again while pending = %q, want queued", got)
	}

	resolve(t, svc, "docs/a.md", domain.ImportDone, "")
	if got := queueOne(t, svc, "docs/a.md", "one"); got != OutcomeUnchanged {
		t.Errorf("same after done = %q, want unchanged", got)
	}
	if got := queueOne(t, svc, "docs/a.md", "two"); got != OutcomeChanged {
		t.Errorf("changed after done = %q, want changed", got)
	}
	v, err = svc.GetImport(ctx, "docs/a.md")
	if err != nil {
		t.Fatal(err)
	}
	if v.Status != "pending" || v.Note != "" || v.ProcessedAt != "" || !v.Changed || v.Content != "two" || v.Size != 3 {
		t.Errorf("changed view = %+v", v)
	}

	queueOne(t, svc, "docs/b.md", "b")
	resolve(t, svc, "docs/b.md", domain.ImportSkipped, "not needed")
	if got := queueOne(t, svc, "docs/b.md", "b"); got != OutcomeUnchanged {
		t.Errorf("same after skipped = %q, want unchanged", got)
	}

	queueOne(t, svc, "docs/c.md", "c")
	resolve(t, svc, "docs/c.md", domain.ImportDeferred, "later")
	if got := queueOne(t, svc, "docs/c.md", "c"); got != OutcomeQueued {
		t.Errorf("same after deferred = %q, want queued", got)
	}
}

func TestQueueImportsValidatesBeforeWriting(t *testing.T) {
	t.Parallel()
	svc, _, _ := projectService(t)
	ctx := t.Context()

	out, err := svc.QueueImports(ctx, []ImportFile{{Path: "ok.md", Content: "x"}, {Path: "../x.md", Content: "y"}}, nil)
	if !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("error = %v, want ErrInvalid", err)
	}
	if out != nil {
		t.Errorf("outcomes = %+v, want none", out)
	}
	list, err := svc.ListImports(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Errorf("queued %+v, want nothing", list)
	}
}

type failingImportStore struct {
	store.Store
	creates *int
	failAt  int
}

func (f failingImportStore) InTx(ctx context.Context, fn func(store.Store) error) error {
	return f.Store.InTx(ctx, func(inner store.Store) error {
		return fn(failingImportStore{Store: inner, creates: f.creates, failAt: f.failAt})
	})
}

func (f failingImportStore) CreateImport(ctx context.Context, im *domain.Import) error {
	*f.creates++
	if *f.creates == f.failAt {
		return errInjected
	}
	return f.Store.CreateImport(ctx, im)
}

type progressCall struct {
	done, total int
	path        string
}

func TestQueueImportsProgress(t *testing.T) {
	t.Parallel()
	svc, _, _ := projectService(t)
	ctx := t.Context()

	var calls []progressCall
	record := func(done, total int, path string) { calls = append(calls, progressCall{done, total, path}) }
	files := []ImportFile{{Path: "a.md", Content: "a"}, {Path: "b.md", Content: "b"}, {Path: "c.md", Content: "c"}}
	if _, err := svc.QueueImports(ctx, files, record); err != nil {
		t.Fatal(err)
	}
	want := []progressCall{{0, 3, ""}, {1, 3, "a.md"}, {2, 3, "b.md"}, {3, 3, "c.md"}}
	if !reflect.DeepEqual(calls, want) {
		t.Errorf("calls = %v, want %v", calls, want)
	}

	calls = nil
	if _, err := svc.QueueImports(ctx, nil, record); err != nil {
		t.Fatal(err)
	}
	if want := []progressCall{{0, 0, ""}}; !reflect.DeepEqual(calls, want) {
		t.Errorf("empty calls = %v, want %v", calls, want)
	}

	freshSvc, freshStore, freshProject := projectService(t)
	creates := 0
	failing := newService(t, failingImportStore{Store: freshStore, creates: &creates, failAt: 3}, freshProject.ID)
	calls = nil
	more := []ImportFile{{Path: "d.md"}, {Path: "e.md"}, {Path: "f.md"}, {Path: "g.md"}}
	out, err := failing.QueueImports(ctx, more, record)
	if !errors.Is(err, errInjected) {
		t.Fatalf("error = %v, want the injected failure", err)
	}
	if out != nil {
		t.Errorf("outcomes = %+v, want none", out)
	}
	want = []progressCall{{0, 4, ""}, {1, 4, "d.md"}, {2, 4, "e.md"}}
	if !reflect.DeepEqual(calls, want) {
		t.Errorf("calls = %v, want %v", calls, want)
	}
	list, err := freshSvc.ListImports(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Errorf("records = %+v, want none", list)
	}
}

func TestListAndGetImports(t *testing.T) {
	t.Parallel()
	st, a, b := twoWorlds(t)
	ctx := t.Context()
	svc := newService(t, st, a.project.ID)
	other := newService(t, st, b.project.ID)

	empty, err := svc.ListImports(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if empty == nil || len(empty) != 0 {
		t.Errorf("empty list = %#v, want non-nil empty", empty)
	}

	if _, err := svc.QueueImports(ctx, []ImportFile{{Path: "z.md", Content: "z"}, {Path: "a.md", Content: "a"}, {Path: "m/n.md", Content: "n"}}, nil); err != nil {
		t.Fatal(err)
	}
	queueOne(t, other, "hidden.md", "h")
	resolve(t, svc, "m/n.md", domain.ImportDone, "")

	list, err := svc.ListImports(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, v := range list {
		paths = append(paths, v.Path)
		if v.Content != "" {
			t.Errorf("%s lists content", v.Path)
		}
		if v.Links == nil {
			t.Errorf("%s has nil links", v.Path)
		}
	}
	if want := []string{"a.md", "m/n.md", "z.md"}; !reflect.DeepEqual(paths, want) {
		t.Errorf("paths = %v, want %v", paths, want)
	}

	pending, err := svc.ListImports(ctx, []domain.ImportStatus{domain.ImportPending})
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 2 || pending[0].Path != "a.md" || pending[1].Path != "z.md" {
		t.Errorf("pending = %+v", pending)
	}
	none, err := svc.ListImports(ctx, []domain.ImportStatus{domain.ImportSkipped})
	if err != nil {
		t.Fatal(err)
	}
	if none == nil || len(none) != 0 {
		t.Errorf("skipped list = %#v, want non-nil empty", none)
	}

	if _, err := svc.ResolveImport(ctx, "a.md", domain.ImportDone, "", []ImportLinkInput{{Document: domain.FormatID(domain.KindDocument, a.projectDoc.ID), Relation: domain.ImportCreated}}); err != nil {
		t.Fatal(err)
	}
	got, err := svc.GetImport(ctx, "a.md")
	if err != nil {
		t.Fatal(err)
	}
	if got.Content != "a" || len(got.Links) != 1 || got.Links[0].Document != domain.FormatID(domain.KindDocument, a.projectDoc.ID) {
		t.Errorf("get = %+v", got)
	}
	if _, err := svc.GetImport(ctx, "missing.md"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown path error = %v, want ErrNotFound", err)
	}
	if _, err := svc.GetImport(ctx, "hidden.md"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("other project's path error = %v, want ErrNotFound", err)
	}
	if _, err := other.GetImport(ctx, "a.md"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("other project reads our path: %v", err)
	}
	theirs, err := other.ListImports(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(theirs) != 1 || theirs[0].Path != "hidden.md" {
		t.Errorf("other list = %+v", theirs)
	}
}

func TestResolveImportStatuses(t *testing.T) {
	t.Parallel()
	svc, _, _ := projectService(t)
	ctx := t.Context()
	queueOne(t, svc, "a.md", "a")

	for _, st := range []domain.ImportStatus{domain.ImportPending, "bogus", ""} {
		if _, err := svc.ResolveImport(ctx, "a.md", st, "note", nil); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("status %q error = %v, want ErrInvalid", st, err)
		}
	}
	for _, st := range []domain.ImportStatus{domain.ImportSkipped, domain.ImportDeferred} {
		for _, note := range []string{"", " \t\n"} {
			if _, err := svc.ResolveImport(ctx, "a.md", st, note, nil); !errors.Is(err, domain.ErrInvalid) {
				t.Errorf("status %q note %q error = %v, want ErrInvalid", st, note, err)
			}
		}
	}
	if _, err := svc.ResolveImport(ctx, "missing.md", domain.ImportDone, "", nil); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown path error = %v, want ErrNotFound", err)
	}

	v := resolve(t, svc, "a.md", domain.ImportDeferred, "  later  ")
	if v.Status != "deferred" || v.Note != "later" || v.ProcessedAt != "" {
		t.Errorf("deferred view = %+v", v)
	}
	v = resolve(t, svc, "a.md", domain.ImportDone, "")
	if v.Status != "done" || v.ProcessedAt == "" || v.Changed || v.Content != "a" {
		t.Errorf("done view = %+v", v)
	}
	for _, st := range []domain.ImportStatus{domain.ImportDone, domain.ImportSkipped, domain.ImportDeferred} {
		if _, err := svc.ResolveImport(ctx, "a.md", st, "again", nil); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("resolving done as %q error = %v, want ErrInvalid", st, err)
		}
	}

	queueOne(t, svc, "b.md", "b")
	v = resolve(t, svc, "b.md", domain.ImportSkipped, "no value")
	if v.Status != "skipped" || v.Note != "no value" || v.ProcessedAt != "" {
		t.Errorf("skipped view = %+v", v)
	}
	if _, err := svc.ResolveImport(ctx, "b.md", domain.ImportDone, "", nil); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("resolving skipped error = %v, want ErrInvalid", err)
	}
}

func TestResolveImportLinks(t *testing.T) {
	t.Parallel()
	st, a, b := twoWorlds(t)
	ctx := t.Context()
	svc := newService(t, st, a.project.ID)
	queueOne(t, svc, "a.md", "a")

	d1 := domain.FormatID(domain.KindDocument, a.initDoc.ID)
	d2 := domain.FormatID(domain.KindDocument, a.projectDoc.ID)
	foreign := domain.FormatID(domain.KindDocument, b.projectDoc.ID)
	missing := domain.FormatID(domain.KindDocument, 9999)

	unresolved := func(label string) {
		t.Helper()
		v, err := svc.GetImport(ctx, "a.md")
		if err != nil {
			t.Fatal(err)
		}
		if v.Status != "pending" || len(v.Links) != 0 {
			t.Errorf("%s left %+v", label, v)
		}
	}
	bad := []struct {
		label string
		links []ImportLinkInput
		want  error
	}{
		{"relation", []ImportLinkInput{{d1, domain.ImportCreated}, {d2, "bogus"}}, domain.ErrInvalid},
		{"malformed", []ImportLinkInput{{d1, domain.ImportCreated}, {"doc-2", domain.ImportUpdated}}, domain.ErrInvalid},
		{"missing", []ImportLinkInput{{d1, domain.ImportCreated}, {missing, domain.ImportUpdated}}, store.ErrNotFound},
		{"foreign", []ImportLinkInput{{d1, domain.ImportCreated}, {foreign, domain.ImportUpdated}}, store.ErrNotFound},
	}
	for _, c := range bad {
		if _, err := svc.ResolveImport(ctx, "a.md", domain.ImportDone, "", c.links); !errors.Is(err, c.want) {
			t.Errorf("%s error = %v, want %v", c.label, err, c.want)
		}
		unresolved(c.label)
	}

	v, err := svc.ResolveImport(ctx, "a.md", domain.ImportDone, "", []ImportLinkInput{
		{d1, domain.ImportCreated}, {d2, domain.ImportUpdated}, {d1, domain.ImportDecision}, {d1, domain.ImportCreated},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []ImportLinkView{{d1, "created"}, {d1, "decision"}, {d2, "updated"}}
	if len(v.Links) != len(want) {
		t.Fatalf("links = %+v, want %d links", v.Links, len(want))
	}
	for _, l := range want {
		if !containsLink(v.Links, l) {
			t.Errorf("links = %+v, missing %+v", v.Links, l)
		}
	}
}

func containsLink(links []ImportLinkView, want ImportLinkView) bool {
	for _, l := range links {
		if l == want {
			return true
		}
	}
	return false
}
