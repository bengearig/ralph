package service

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store"
)

func importLinks(t *testing.T, svc *Service, path string) []ImportLinkView {
	t.Helper()
	v, err := svc.GetImport(t.Context(), path)
	mustCreate(t, err)
	return v.Links
}

func countDocuments(t *testing.T, st store.Store, projectID int64) int {
	t.Helper()
	ds, err := st.ListDocuments(t.Context(), store.DocumentFilter{ProjectID: projectID})
	mustCreate(t, err)
	return len(ds)
}

func TestImportAsNewCreatesDocuments(t *testing.T) {
	t.Parallel()
	svc, st, project := projectService(t)
	ctx := t.Context()
	ini, err := svc.CreateInitiative(ctx, InitiativeInput{Title: "Init"})
	mustCreate(t, err)
	iid := parseID(t, ini.ID)

	files := []ImportFile{
		{Path: "docs/a.md", Content: "# Alpha\n\nbody a"},
		{Path: "notes/design-notes.txt", Content: "no heading here"},
	}
	out, err := svc.ImportAsNew(ctx, files, AsNewOptions{Kind: domain.DocDesign})
	mustCreate(t, err)
	if len(out) != 2 || out[0].Path != "docs/a.md" || out[1].Path != "notes/design-notes.txt" {
		t.Fatalf("outcomes = %+v", out)
	}
	for _, o := range out {
		if o.Outcome != AsNewCreated || o.Document == "" || o.Reason != "" {
			t.Errorf("outcome = %+v", o)
		}
	}
	wantTitles := []string{"Alpha", "design-notes"}
	for i, o := range out {
		d, err := svc.GetDocument(ctx, idOf(t, domain.KindDocument, o.Document))
		mustCreate(t, err)
		if d.Kind != string(domain.DocDesign) || d.Body != files[i].Content || d.Title != wantTitles[i] || d.InitiativeID != "" {
			t.Errorf("document %d = %+v", i, d)
		}
		im, err := st.GetImportByPath(ctx, project.ID, files[i].Path)
		mustCreate(t, err)
		hash := hashContent(files[i].Content)
		if im.Status != domain.ImportDone || im.ContentHash != hash || im.LastDoneHash != hash ||
			im.Size != int64(len(files[i].Content)) || im.Content != files[i].Content || im.ProcessedAt.IsZero() || im.Note != "" {
			t.Errorf("import %d = %+v", i, im)
		}
		want := []ImportLinkView{{Document: o.Document, Relation: string(domain.ImportCreated)}}
		if got := importLinks(t, svc, files[i].Path); !reflect.DeepEqual(got, want) {
			t.Errorf("links %d = %+v, want %+v", i, got, want)
		}
	}

	out, err = svc.ImportAsNew(ctx, []ImportFile{{Path: "docs/c.md", Content: "# C\n"}}, AsNewOptions{Kind: domain.DocReference, InitiativeID: iid})
	mustCreate(t, err)
	d, err := svc.GetDocument(ctx, idOf(t, domain.KindDocument, out[0].Document))
	mustCreate(t, err)
	if d.InitiativeID != ini.ID || d.Kind != string(domain.DocReference) {
		t.Errorf("initiative document = %+v", d)
	}
}

func TestImportTitle(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, path, content, want string
	}{
		{"heading", "a.md", "# Title\ntext", "Title"},
		{"spaced", "a.md", "#   Spaced   \n", "Spaced"},
		{"backtick fence", "a.md", "```\n# Hidden\n```\n# Real", "Real"},
		{"tilde fence", "a.md", "~~~\n# Hidden\n~~~\n# Real", "Real"},
		{"longer fence", "a.md", "````\n```\n# Hidden\n````\n# Real", "Real"},
		{"mismatched marker stays open", "a.md", "```\n~~~\n# Hidden\n```\n# Real", "Real"},
		{"indented three is a fence", "a.md", "   ```\n# Hidden\n   ```\n# Real", "Real"},
		{"indented four is not a fence", "a.md", "    ```\n# Title\n", "Title"},
		{"sub heading", "docs/x.md", "## Sub\n", "x"},
		{"bare hash skipped", "a.md", "#\n# \n# Next", "Next"},
		{"crlf", "a.md", "intro\r\n# Title\r\nbody\r\n", "Title"},
		{"crlf fence", "a.md", "```\r\n# Hidden\r\n```\r\n# Real\r\n", "Real"},
		{"base name", "docs/design-notes.md", "plain", "design-notes"},
		{"no extension", "Makefile", "all:", "Makefile"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := importTitle(ImportFile{Path: tc.path, Content: tc.content}); got != tc.want {
				t.Errorf("importTitle = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestImportAsNewRepeat(t *testing.T) {
	t.Parallel()
	svc, st, project := projectService(t)
	ctx := t.Context()
	opts := AsNewOptions{Kind: domain.DocReference}
	one := func(content string, o AsNewOptions) AsNewOutcome {
		t.Helper()
		out, err := svc.ImportAsNew(ctx, []ImportFile{{Path: "a.md", Content: content}}, o)
		mustCreate(t, err)
		if len(out) != 1 {
			t.Fatalf("outcomes = %+v", out)
		}
		return out[0]
	}

	first := one("# A\none", opts)
	if first.Outcome != AsNewCreated {
		t.Fatalf("first = %+v", first)
	}
	if got := one("# A\none", opts); got.Outcome != AsNewSkipped || got.Reason != AsNewReasonImported || got.Document != "" {
		t.Errorf("unchanged = %+v", got)
	}
	if got := one("# A\ntwo", opts); got.Outcome != AsNewRefused || got.Reason != AsNewChangedHint || got.Document != "" {
		t.Errorf("changed = %+v", got)
	}
	if !strings.Contains(AsNewChangedHint, "/"+names.CommandNamespace+":import") {
		t.Errorf("hint = %q", AsNewChangedHint)
	}
	if n := countDocuments(t, st, project.ID); n != 1 {
		t.Fatalf("documents = %d, want 1", n)
	}

	again := one("# A\ntwo", AsNewOptions{Kind: domain.DocReference, Again: true})
	if again.Outcome != AsNewCreated || again.Document == first.Document {
		t.Fatalf("again = %+v", again)
	}
	want := []ImportLinkView{
		{Document: first.Document, Relation: "created"},
		{Document: again.Document, Relation: "created"},
	}
	if got := importLinks(t, svc, "a.md"); !reflect.DeepEqual(got, want) {
		t.Errorf("links = %+v, want %+v", got, want)
	}
	im, err := st.GetImportByPath(ctx, project.ID, "a.md")
	mustCreate(t, err)
	if im.ContentHash != hashContent("# A\ntwo") || im.LastDoneHash != im.ContentHash || im.Status != domain.ImportDone {
		t.Errorf("import = %+v", im)
	}

	queueOne(t, svc, "p.md", "pending")
	out, err := svc.ImportAsNew(ctx, []ImportFile{{Path: "p.md", Content: "pending"}}, opts)
	mustCreate(t, err)
	if out[0].Outcome != AsNewCreated {
		t.Errorf("pending = %+v", out[0])
	}
	if v, err := svc.GetImport(ctx, "p.md"); err != nil || v.Status != "done" {
		t.Errorf("pending import = %+v, %v", v, err)
	}
}

func TestImportAsNewRejectsBeforeWriting(t *testing.T) {
	t.Parallel()
	st, w, other := twoWorlds(t)
	svc := newService(t, st, w.project.ID)
	ctx := t.Context()
	arch, err := svc.CreateInitiative(ctx, InitiativeInput{Title: "Old"})
	mustCreate(t, err)
	archID := parseID(t, arch.ID)
	_, err = svc.ArchiveInitiative(ctx, archID, DocumentChoice{None: true})
	mustCreate(t, err)

	good := ImportFile{Path: "ok.md", Content: "# Ok"}
	tests := []struct {
		name  string
		files []ImportFile
		opts  AsNewOptions
		check func(error) bool
	}{
		{"kind", []ImportFile{good}, AsNewOptions{Kind: "bogus"}, func(e error) bool { return errors.Is(e, domain.ErrInvalid) }},
		{"path", []ImportFile{good, {Path: "../x.md", Content: "x"}}, AsNewOptions{Kind: domain.DocReference}, func(e error) bool { return errors.Is(e, domain.ErrInvalid) }},
		{"other project", []ImportFile{good}, AsNewOptions{Kind: domain.DocReference, InitiativeID: other.initiative.ID}, func(e error) bool { return errors.Is(e, store.ErrNotFound) }},
		{"missing", []ImportFile{good}, AsNewOptions{Kind: domain.DocReference, InitiativeID: 99999}, func(e error) bool { return errors.Is(e, store.ErrNotFound) }},
		{"archived", []ImportFile{good}, AsNewOptions{Kind: domain.DocReference, InitiativeID: archID}, func(e error) bool {
			return errors.Is(e, ErrArchived) && strings.HasPrefix(e.Error(), "--as-new initiative")
		}},
	}
	docs := countDocuments(t, st, w.project.ID)
	for _, tc := range tests {
		out, err := svc.ImportAsNew(ctx, tc.files, tc.opts)
		if err == nil || !tc.check(err) || out != nil {
			t.Errorf("%s: out = %+v, err = %v", tc.name, out, err)
		}
		if n := countDocuments(t, st, w.project.ID); n != docs {
			t.Errorf("%s: documents = %d, want %d", tc.name, n, docs)
		}
		ims, err := st.ListImports(ctx, w.project.ID, nil)
		mustCreate(t, err)
		if len(ims) != 0 {
			t.Errorf("%s: imports = %+v", tc.name, ims)
		}
	}
}

var errCreateDoc = errors.New("document store down")

type failDocBody struct {
	store.Store
	body string
}

func (f failDocBody) CreateDocument(ctx context.Context, d *domain.Document) error {
	if d.Body == f.body {
		return errCreateDoc
	}
	return f.Store.CreateDocument(ctx, d)
}

func (f failDocBody) InTx(ctx context.Context, fn func(store.Store) error) error {
	return f.Store.InTx(ctx, func(st store.Store) error { return fn(failDocBody{st, f.body}) })
}

func TestImportAsNewFailureIsPerFile(t *testing.T) {
	t.Parallel()
	base := openTestStore(t)
	implicit, err := store.EnsureImplicitProject(t.Context(), base, "Project")
	mustCreate(t, err)
	st := failDocBody{Store: base, body: "# Bad"}
	svc := newService(t, st, implicit.Project.ID)
	ctx := t.Context()

	files := []ImportFile{
		{Path: "one.md", Content: "# One"},
		{Path: "bad.md", Content: "# Bad"},
		{Path: "three.md", Content: "# Three"},
	}
	out, err := svc.ImportAsNew(ctx, files, AsNewOptions{Kind: domain.DocReference})
	mustCreate(t, err)
	if len(out) != 3 || out[0].Outcome != AsNewCreated || out[2].Outcome != AsNewCreated {
		t.Fatalf("outcomes = %+v", out)
	}
	if out[1].Outcome != AsNewFailed || out[1].Reason != errCreateDoc.Error() || out[1].Document != "" {
		t.Errorf("failed outcome = %+v", out[1])
	}
	if _, err := base.GetImportByPath(ctx, implicit.Project.ID, "bad.md"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("bad.md import err = %v, want not found", err)
	}
	if n := countDocuments(t, base, implicit.Project.ID); n != 2 {
		t.Errorf("documents = %d, want 2", n)
	}
}

func TestImportAsNewProgress(t *testing.T) {
	t.Parallel()
	svc, _, _ := projectService(t)
	ctx := t.Context()
	type call struct {
		done, total int
		path        string
	}
	var calls []call
	opts := AsNewOptions{Kind: domain.DocReference, Progress: func(done, total int, path string) {
		calls = append(calls, call{done, total, path})
	}}

	_, err := svc.ImportAsNew(ctx, []ImportFile{{Path: "s.md", Content: "s"}, {Path: "r.md", Content: "r"}}, AsNewOptions{Kind: domain.DocReference})
	mustCreate(t, err)
	files := []ImportFile{
		{Path: "s.md", Content: "s"},
		{Path: "r.md", Content: "changed"},
		{Path: "n.md", Content: "n"},
	}
	out, err := svc.ImportAsNew(ctx, files, opts)
	mustCreate(t, err)
	if out[0].Outcome != AsNewSkipped || out[1].Outcome != AsNewRefused || out[2].Outcome != AsNewCreated {
		t.Fatalf("outcomes = %+v", out)
	}
	want := []call{{0, 3, ""}, {1, 3, "s.md"}, {2, 3, "r.md"}, {3, 3, "n.md"}}
	if !reflect.DeepEqual(calls, want) {
		t.Errorf("calls = %+v, want %+v", calls, want)
	}

	calls = nil
	out, err = svc.ImportAsNew(ctx, nil, opts)
	mustCreate(t, err)
	if out == nil || len(out) != 0 {
		t.Errorf("out = %#v, want empty non-nil", out)
	}
	if !reflect.DeepEqual(calls, []call{{0, 0, ""}}) {
		t.Errorf("empty calls = %+v", calls)
	}
}

func TestImportAsNewProgressFailure(t *testing.T) {
	t.Parallel()
	base := openTestStore(t)
	implicit, err := store.EnsureImplicitProject(t.Context(), base, "Project")
	mustCreate(t, err)
	svc := newService(t, failDocBody{Store: base, body: "bad"}, implicit.Project.ID)
	var paths []string
	_, err = svc.ImportAsNew(t.Context(), []ImportFile{{Path: "bad.md", Content: "bad"}, {Path: "ok.md", Content: "ok"}},
		AsNewOptions{Kind: domain.DocReference, Progress: func(_, _ int, p string) { paths = append(paths, p) }})
	mustCreate(t, err)
	if !reflect.DeepEqual(paths, []string{"", "bad.md", "ok.md"}) {
		t.Errorf("paths = %q", paths)
	}
}

func TestImportAsNewIndexesDocuments(t *testing.T) {
	t.Parallel()
	env := newIndexedService(t)
	out, err := env.svc.ImportAsNew(t.Context(), []ImportFile{{Path: "a.md", Content: "# Indexed\n\nsome searchable text"}}, AsNewOptions{Kind: domain.DocReference})
	mustCreate(t, err)
	if out[0].Outcome != AsNewCreated {
		t.Fatalf("outcome = %+v", out[0])
	}
	env.drain(t)
	cs := chunksOf(t, env.st, domain.KindDocument, idOf(t, domain.KindDocument, out[0].Document))
	requireEmbedded(t, "imported document", cs, 0)
}
