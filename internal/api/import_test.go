package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

const importsPath = alphaPath + "/imports"

func filesBody(pairs ...string) string {
	var files []string
	for i := 0; i < len(pairs); i += 2 {
		files = append(files, `{"path":"`+pairs[i]+`","content":"`+pairs[i+1]+`"}`)
	}
	return `{"files":[` + strings.Join(files, ",") + `]}`
}

func recordPath(path string) string {
	return importsPath + "/record?path=" + url.QueryEscape(path)
}

func (f *cloneFixture) queue(pairs ...string) []service.ImportOutcome {
	f.t.Helper()
	return decoded[queuedImportsView](f.t, f.do(http.MethodPost, importsPath, filesBody(pairs...)), http.StatusOK).Queued
}

func (f *cloneFixture) asNew(body string) []service.AsNewOutcome {
	f.t.Helper()
	return decoded[importedView](f.t, f.do(http.MethodPost, importsPath+"/as-new", body), http.StatusOK).Imported
}

func (f *cloneFixture) imports(query string) []string {
	f.t.Helper()
	var paths []string
	for _, v := range list[service.ImportView](f.identityFixture, importsPath+query).Items {
		if v.Content != "" {
			f.t.Errorf("%s is listed with its content", v.Path)
		}
		paths = append(paths, v.Path)
	}
	return paths
}

func TestImportRoutes(t *testing.T) {
	t.Parallel()
	f := newCloneFixture(t, defaultConfig(t))

	got := f.queue("docs/b.md", "B", "docs/a b&c.md", "A", "empty.md", "")
	want := []service.ImportOutcome{
		{Path: "docs/b.md", Outcome: service.OutcomeNew},
		{Path: "docs/a b&c.md", Outcome: service.OutcomeNew},
		{Path: "empty.md", Outcome: service.OutcomeNew},
	}
	if !slices.Equal(got, want) {
		t.Errorf("queued = %+v, want %+v", got, want)
	}
	if got := f.queue("docs/b.md", "B")[0].Outcome; got != service.OutcomeQueued {
		t.Errorf("queued again = %q", got)
	}
	if got := f.queue(); len(got) != 0 {
		t.Errorf("queuing nothing = %+v", got)
	}

	if got := f.imports(""); !slices.Equal(got, []string{"docs/a b&c.md", "docs/b.md", "empty.md"}) {
		t.Errorf("listed = %q", got)
	}
	first := list[service.ImportView](f.identityFixture, importsPath+"?limit=2")
	if len(first.Items) != 2 || first.NextCursor == "" {
		t.Fatalf("first page = %+v", first)
	}
	if got := f.imports("?limit=2&cursor=" + first.NextCursor); !slices.Equal(got, []string{"empty.md"}) {
		t.Errorf("second page = %q", got)
	}

	record := decoded[service.ImportView](t, f.do(http.MethodGet, recordPath("docs/a b&c.md"), ""), http.StatusOK)
	if record.Content != "A" || record.Status != string(domain.ImportPending) || record.Size != 1 {
		t.Errorf("record = %+v", record)
	}

	doc := f.document(f.mine.initiative, "Design", domain.DocDesign).ID
	resolved := decoded[service.ImportView](t, f.do(http.MethodPost, importsPath+"/resolve",
		`{"path":"docs/b.md","status":"DONE","links":[{"document":"`+doc+`","relation":"created"}]}`), http.StatusOK)
	if resolved.Status != string(domain.ImportDone) || resolved.Content != "B" ||
		!slices.Equal(resolved.Links, []service.ImportLinkView{{Document: doc, Relation: "created"}}) {
		t.Errorf("resolved = %+v", resolved)
	}
	if got := f.imports("?statuses=done&statuses=skipped"); !slices.Equal(got, []string{"docs/b.md"}) {
		t.Errorf("done or skipped = %q", got)
	}
	if got := f.queue("docs/b.md", "B")[0].Outcome; got != service.OutcomeUnchanged {
		t.Errorf("unchanged = %q", got)
	}
	if got := f.queue("docs/b.md", "B2")[0].Outcome; got != service.OutcomeChanged {
		t.Errorf("changed = %q", got)
	}

	for name, tt := range map[string]struct{ target, body, message string }{
		"no files":       {importsPath, `{}`, "files is required"},
		"null files":     {importsPath, `{"files":null}`, "files is required"},
		"no path":        {importsPath, `{"files":[{"content":"x"}]}`, "files.path is required"},
		"no content":     {importsPath, `{"files":[{"path":"x.md"}]}`, "files.content is required"},
		"escaping path":  {importsPath, filesBody("fine.md", "x", "../x.md", "x"), "import path"},
		"unknown field":  {importsPath, `{"files":[{"path":"x.md","content":"x","mode":1}]}`, "unknown field"},
		"as-new kind":    {importsPath + "/as-new", `{"files":[],"kind":"nope"}`, "nope"},
		"as-new scope":   {importsPath + "/as-new", `{"files":[],"initiative_id":"M-1"}`, "M-1"},
		"no status":      {importsPath + "/resolve", `{"path":"empty.md"}`, "status is required"},
		"bad status":     {importsPath + "/resolve", `{"path":"empty.md","status":"queued"}`, "queued"},
		"back to queue":  {importsPath + "/resolve", `{"path":"empty.md","status":"pending"}`, "pending"},
		"no note":        {importsPath + "/resolve", `{"path":"empty.md","status":"skipped"}`, "note is required"},
		"bare link":      {importsPath + "/resolve", `{"path":"empty.md","status":"done","links":[{}]}`, "links.document is required"},
		"no relation":    {importsPath + "/resolve", `{"path":"empty.md","status":"done","links":[{"document":1}]}`, "links.relation is required"},
		"bad relation":   {importsPath + "/resolve", `{"path":"empty.md","status":"done","links":[{"document":1,"relation":"x"}]}`, "relation"},
		"no task reason": {importsPath + "/tasks", `{"milestone_id":1,"title":"t","status":"DONE"}`, "reason is required"},
		"task status": {
			importsPath + "/tasks", `{"milestone_id":"` + f.mine.milestone + `","title":"t","status":"IN_PROGRESS","reason":"r"}`,
			"IN_PROGRESS",
		},
	} {
		detail := wantError(t, f.do(http.MethodPost, tt.target, tt.body), http.StatusBadRequest, codeInvalid)
		if !strings.Contains(detail.Message, tt.message) {
			t.Errorf("%s: message %q does not say %q", name, detail.Message, tt.message)
		}
	}
	if got := f.imports(""); slices.Contains(got, "fine.md") {
		t.Errorf("a refused request queued %q", got)
	}
	wantError(t, f.do(http.MethodGet, importsPath+"/record", ""), http.StatusBadRequest, codeInvalid)
	wantError(t, f.do(http.MethodGet, importsPath+"?statuses=nope", ""), http.StatusBadRequest, codeInvalid)
	wantError(t, f.do(http.MethodGet, recordPath("absent.md"), ""), http.StatusNotFound, codeNotFound)
	wantError(t, f.do(http.MethodPost, importsPath+"/resolve", `{"path":"absent.md","status":"done"}`),
		http.StatusNotFound, codeNotFound)
}

func TestImportAsNewRoute(t *testing.T) {
	t.Parallel()
	f := newCloneFixture(t, defaultConfig(t))
	body := `{"files":[{"path":"a.md","content":"# Title\n"}],"initiative_id":"` + f.mine.initiative + `"}`

	got := f.asNew(body)
	if len(got) != 1 || got[0].Outcome != service.AsNewCreated || got[0].Document == "" {
		t.Fatalf("imported = %+v", got)
	}
	doc := decoded[service.DocumentView](t, f.do(http.MethodGet, alphaPath+"/documents/"+got[0].Document, ""),
		http.StatusOK)
	if doc.Title != "Title" || doc.Kind != string(domain.DocReference) || doc.InitiativeID != f.mine.initiative {
		t.Errorf("document = %+v", doc)
	}
	if got := f.asNew(body); got[0].Outcome != service.AsNewSkipped {
		t.Errorf("repeat = %+v", got)
	}
	changed := filesBody("a.md", "Other")
	if got := f.asNew(changed); got[0].Outcome != service.AsNewRefused {
		t.Errorf("changed = %+v", got)
	}
	again := f.asNew(strings.TrimSuffix(changed, "}") + `,"again":true,"kind":"Note"}`)
	if again[0].Outcome != service.AsNewCreated || again[0].Document == doc.ID {
		t.Errorf("again = %+v", again)
	}
	wantError(t, f.do(http.MethodPost, importsPath+"/as-new",
		`{"files":[],"initiative_id":"`+f.theirs.initiative+`"}`), http.StatusNotFound, codeNotFound)
}

// failDocStore fails to create a document whose body is "# Bad".
type failDocStore struct{ store.Store }

func (f failDocStore) CreateDocument(ctx context.Context, d *domain.Document) error {
	if d.Body == "# Bad" {
		return errors.New("disk on fire")
	}
	return f.Store.CreateDocument(ctx, d)
}

func (f failDocStore) InTx(ctx context.Context, fn func(store.Store) error) error {
	return f.Store.InTx(ctx, func(tx store.Store) error { return fn(failDocStore{tx}) })
}

func TestImportAsNewHidesInternalErrors(t *testing.T) {
	t.Parallel()
	f := newCloneFixture(t, defaultConfig(t))
	f.server.services = appservice.NewFactory(failDocStore{f.store}, defaultConfig(t), nil)

	got := f.asNew(filesBody("bad.md", "# Bad", "good.md", "# Good"))
	if len(got) != 2 || got[0].Outcome != service.AsNewFailed || got[0].Reason != messageInternal ||
		got[1].Outcome != service.AsNewCreated {
		t.Errorf("imported = %+v", got)
	}
}

func TestImportTaskRoute(t *testing.T) {
	t.Parallel()
	f := newCloneFixture(t, defaultConfig(t))
	body := func(milestone string) string {
		return `{"milestone_id":"` + milestone + `","title":"Old","status":"blocked","reason":"Waiting.","source":"TODO.md"}`
	}

	w := f.do(http.MethodPost, importsPath+"/tasks", body(f.mine.milestone))
	task := decoded[service.TaskView](t, w, http.StatusCreated)
	if task.Status != string(domain.StatusBlocked) || task.BlockedReason != "Waiting." || len(task.Notes) != 1 ||
		!strings.Contains(task.Notes[0].Body, "TODO.md") || w.Header().Get("ETag") == "" {
		t.Errorf("task = %+v", task)
	}
	for _, foreign := range []string{f.theirs.milestone, f.mine.oneOffMilestone, "M-999"} {
		wantError(t, f.do(http.MethodPost, importsPath+"/tasks", body(foreign)), http.StatusNotFound, codeNotFound)
	}
}

func TestImportRouteAccess(t *testing.T) {
	t.Parallel()
	f := newCloneFixture(t, defaultConfig(t))
	f.queue("a.md", "A")
	theirs := decoded[service.DocumentView](t, f.do(http.MethodPost, "/v1/projects/beta/documents",
		`{"kind":"note","title":"Theirs"}`), http.StatusCreated).ID

	for _, target := range []string{importsPath, recordPath("a.md")} {
		if w := f.send(f.readerSecret, http.MethodGet, target, ""); w.Code != http.StatusOK {
			t.Errorf("a reader reads %s: %d %s", target, w.Code, w.Body)
		}
		wantError(t, f.send(f.stranger, http.MethodGet, target, ""), http.StatusNotFound, codeNotFound)
	}
	for _, target := range []string{"", "/as-new", "/resolve", "/tasks"} {
		wantError(t, f.send(f.readerSecret, http.MethodPost, importsPath+target, filesBody("b.md", "B")),
			http.StatusForbidden, codeForbidden)
		wantError(t, f.send(f.stranger, http.MethodPost, importsPath+target, filesBody("b.md", "B")),
			http.StatusNotFound, codeNotFound)
	}

	const beta = "/v1/projects/beta/imports"
	if items := list[service.ImportView](f.identityFixture, beta).Items; len(items) != 0 {
		t.Errorf("beta lists %+v", items)
	}
	wantError(t, f.do(http.MethodGet, beta+"/record?path=a.md", ""), http.StatusNotFound, codeNotFound)
	wantError(t, f.do(http.MethodPost, beta+"/resolve", `{"path":"a.md","status":"done"}`),
		http.StatusNotFound, codeNotFound)
	wantError(t, f.do(http.MethodPost, importsPath+"/resolve",
		`{"path":"a.md","status":"done","links":[{"document":"`+theirs+`","relation":"created"}]}`),
		http.StatusNotFound, codeNotFound)
	if got := f.imports("?statuses=pending"); !slices.Equal(got, []string{"a.md"}) {
		t.Errorf("pending = %q", got)
	}
}

func TestImportRoutesOverTheBodyLimit(t *testing.T) {
	t.Parallel()
	f := newCloneFixture(t, defaultConfig(t))
	big := filesBody("a.md", "A", "big.md", strings.Repeat("x", int(f.server.maxBodyBytes)))
	for _, target := range []string{importsPath, importsPath + "/as-new"} {
		detail := wantError(t, f.do(http.MethodPost, target, big), http.StatusRequestEntityTooLarge, codeTooLarge)
		if !strings.Contains(detail.Message, "server.max_body_bytes") {
			t.Errorf("%s: message %q does not name the setting", target, detail.Message)
		}
	}
	if got := f.imports(""); len(got) != 0 {
		t.Errorf("an oversized request queued %q", got)
	}
}
