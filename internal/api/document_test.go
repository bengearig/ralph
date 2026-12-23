package api

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

const documentsPath = "/v1/projects/alpha/documents"

// newDocument creates a document of alpha, project-wide when initiative is
// empty.
func (f *planFixture) newDocument(initiative, title string, kind domain.DocKind) service.DocumentView {
	f.t.Helper()
	body := map[string]any{"title": title, "kind": kind, "body": "About " + title}
	if initiative != "" {
		body["initiative_id"] = initiative
	}
	w := f.do(http.MethodPost, documentsPath, asJSON(f.t, body))
	return decoded[service.DocumentView](f.t, w, http.StatusCreated)
}

func (f *planFixture) getDocument(id string) service.DocumentView {
	f.t.Helper()
	return decoded[service.DocumentView](f.t, f.do(http.MethodGet, documentsPath+"/"+id, ""), http.StatusOK)
}

// documentAction posts to a sub-resource of the document and expects it to work.
func (f *planFixture) documentAction(id, action, body string) service.DocumentView {
	f.t.Helper()
	w := f.do(http.MethodPost, documentsPath+"/"+id+"/"+action, body)
	v := decoded[service.DocumentView](f.t, w, http.StatusOK)
	if tag := w.Header().Get("ETag"); tag != "" {
		f.t.Errorf("%s: ETag %q", action, tag)
	}
	return v
}

func (f *planFixture) archiveInitiativeKeeping(id string) {
	f.t.Helper()
	w := f.do(http.MethodPost, initiativesPath+"/"+id+"/archive", `{"promote":"none"}`)
	decoded[service.InitiativeView](f.t, w, http.StatusOK)
}

func (f *planFixture) documentIDs(query string) []string {
	f.t.Helper()
	var ids []string
	for _, v := range list[service.DocumentView](f.identityFixture, documentsPath+query).Items {
		ids = append(ids, v.ID)
	}
	return ids
}

func (f *planFixture) documentTag(id string) string {
	f.t.Helper()
	w := f.do(http.MethodGet, documentsPath+"/"+id, "")
	tag := w.Header().Get("ETag")
	if w.Code != http.StatusOK || tag == "" {
		f.t.Fatalf("GET %s: %d %s, ETag %q", id, w.Code, w.Body, tag)
	}
	return tag
}

func (f *planFixture) wantDocumentTagged(w *httptest.ResponseRecorder, id string) {
	f.t.Helper()
	read := f.do(http.MethodGet, documentsPath+"/"+id, "")
	if tag := w.Header().Get("ETag"); tag == "" || tag != read.Header().Get("ETag") || tag != entityTag(read.Body.Bytes()) {
		f.t.Errorf("ETag = %q, a GET sends %q", tag, read.Header().Get("ETag"))
	}
	if w.Body.String() != read.Body.String() {
		f.t.Errorf("body = %s, a GET sends %s", w.Body, read.Body)
	}
}

// documentState is every document of alpha with its body, to tell that nothing
// changed.
func (f *planFixture) documentState() string {
	f.t.Helper()
	var out strings.Builder
	for _, id := range f.documentIDs("?include_archived=true") {
		out.WriteString(f.do(http.MethodGet, documentsPath+"/"+id, "").Body.String())
	}
	return out.String()
}

func TestCreateAndGetDocument(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	initiative := f.initiative("alpha", "Shop").ID

	w := f.do(http.MethodPost, documentsPath, `{"title":" System Design ","kind":"DESIGN","body":" layers "}`)
	got := decoded[service.DocumentView](t, w, http.StatusCreated)
	if got.Title != "System Design" || got.Slug != "system-design" || got.Kind != "design" || got.Body != "layers" ||
		got.InitiativeID != "" || got.Archived || !strings.HasPrefix(got.ID, "D-") {
		t.Errorf("created %+v", got)
	}
	f.wantDocumentTagged(w, got.ID)

	for name, id := range map[string]string{
		"display ID": `"` + initiative + `"`, "number": bareID(initiative), "null": "null",
	} {
		w = f.do(http.MethodPost, documentsPath,
			`{"title":"`+name+`","kind":"note","slug":null,"initiative_id":`+id+`}`)
		v := decoded[service.DocumentView](t, w, http.StatusCreated)
		want := initiative
		if name == "null" {
			want = ""
		}
		if v.InitiativeID != want || v.Body != "" {
			t.Errorf("%s: created %+v", name, v)
		}
		f.wantDocumentTagged(w, v.ID)
	}

	w = f.do(http.MethodPost, documentsPath, `{"title":"System Design","kind":"note"}`)
	if v := decoded[service.DocumentView](t, w, http.StatusCreated); v.Slug != "system-design-2" {
		t.Errorf("slug = %q", v.Slug)
	}
	w = f.do(http.MethodPost, documentsPath, `{"title":"Other","kind":"note","slug":"manual"}`)
	if v := decoded[service.DocumentView](t, w, http.StatusCreated); v.Slug != "manual" {
		t.Errorf("slug = %q", v.Slug)
	}
	wantError(t, f.do(http.MethodPost, documentsPath, `{"title":"Again","kind":"note","slug":"manual"}`),
		http.StatusConflict, codeConflict)

	for _, id := range []string{got.ID, "d-" + bareID(got.ID), bareID(got.ID)} {
		if v := f.getDocument(id); !reflect.DeepEqual(v, got) {
			t.Errorf("GET %s = %+v, want %+v", id, v, got)
		}
	}
}

func TestUpdateDocument(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	created := f.newDocument("", "Design", domain.DocDesign)
	target := documentsPath + "/" + created.ID

	w := f.do(http.MethodPatch, target, `{"title":" Layers "}`)
	got := decoded[service.DocumentView](t, w, http.StatusOK)
	if got.Title != "Layers" || got.Slug != "design" || got.Kind != "design" || got.Body != "About Design" {
		t.Errorf("updated to %+v", got)
	}
	f.wantDocumentTagged(w, created.ID)

	w = f.do(http.MethodPatch, target, `{"title":null,"kind":"Decision","body":""}`)
	got = decoded[service.DocumentView](t, w, http.StatusOK)
	if got.Title != "Layers" || got.Kind != "decision" || got.Body != "" {
		t.Errorf("updated to %+v", got)
	}
	f.wantDocumentTagged(w, created.ID)

	before := f.documentState()
	for _, body := range []string{`{}`, `{"kind":null,"title":null,"body":null}`} {
		w = f.do(http.MethodPatch, target, body)
		if v := decoded[service.DocumentView](t, w, http.StatusOK); !reflect.DeepEqual(v, got) || f.documentState() != before {
			t.Errorf("%s answered %+v, want %+v", body, v, got)
		}
		f.wantDocumentTagged(w, created.ID)
	}
}

func TestDocumentValidation(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	initiative := f.initiative("alpha", "Shop").ID
	id := f.newDocument(initiative, "Design", domain.DocDesign).ID
	wide := f.newDocument("", "Wide", domain.DocNote).ID
	one := documentsPath + "/" + id
	before := f.documentState()

	type call struct{ method, target, body string }
	calls := map[string]call{
		"list limit":             {http.MethodGet, documentsPath + "?limit=501", ""},
		"list include_archived":  {http.MethodGet, documentsPath + "?include_archived=yes", ""},
		"list project_only":      {http.MethodGet, documentsPath + "?project_only=1", ""},
		"list unknown kind":      {http.MethodGet, documentsPath + "?kind=memo", ""},
		"list empty kind":        {http.MethodGet, documentsPath + "?kind=", ""},
		"list kind twice":        {http.MethodGet, documentsPath + "?kind=note&kind=design", ""},
		"list bad initiative":    {http.MethodGet, documentsPath + "?initiative_id=M-1", ""},
		"list empty initiative":  {http.MethodGet, documentsPath + "?initiative_id=", ""},
		"list both scopes":       {http.MethodGet, documentsPath + "?project_only=true&initiative_id=" + initiative, ""},
		"list unknown parameter": {http.MethodGet, documentsPath + "?force=true", ""},
		"list with a body":       {http.MethodGet, documentsPath, `{}`},
		"create without a body":  {http.MethodPost, documentsPath, ""},
		"create without a kind":  {http.MethodPost, documentsPath, `{"title":"x"}`},
		"create without a title": {http.MethodPost, documentsPath, `{"kind":"note"}`},
		"create blank title":     {http.MethodPost, documentsPath, `{"kind":"note","title":" "}`},
		"create unknown kind":    {http.MethodPost, documentsPath, `{"kind":"memo","title":"x"}`},
		"create empty slug":      {http.MethodPost, documentsPath, `{"kind":"note","title":"x","slug":""}`},
		"create bad slug":        {http.MethodPost, documentsPath, `{"kind":"note","title":"x","slug":"No Slug"}`},
		"create with an ID":      {http.MethodPost, documentsPath, `{"kind":"note","title":"x","id":"D-9"}`},
		"create empty initiative": {
			http.MethodPost, documentsPath, `{"kind":"note","title":"x","initiative_id":""}`,
		},
		"create bad initiative": {
			http.MethodPost, documentsPath, `{"kind":"note","title":"x","initiative_id":"D-1"}`,
		},
		"get with a parameter":      {http.MethodGet, one + "?include_archived=true", ""},
		"patch without a body":      {http.MethodPatch, one, ""},
		"patch to a blank title":    {http.MethodPatch, one, `{"title":" "}`},
		"patch to an unknown kind":  {http.MethodPatch, one, `{"kind":"memo"}`},
		"patch to an empty kind":    {http.MethodPatch, one, `{"kind":""}`},
		"patch of the slug":         {http.MethodPatch, one, `{"slug":"x"}`},
		"patch of the initiative":   {http.MethodPatch, one, `{"initiative_id":"I-1"}`},
		"delete force":              {http.MethodDelete, one + "?force=true", ""},
		"delete dry_run":            {http.MethodDelete, one + "?dry_run=yes", ""},
		"delete with a body":        {http.MethodDelete, one, `{}`},
		"archive with a body":       {http.MethodPost, one + "/archive", `{}`},
		"unarchive with a body":     {http.MethodPost, one + "/unarchive", `{}`},
		"promote without a body":    {http.MethodPost, one + "/promote", ""},
		"promote an unknown field":  {http.MethodPost, one + "/promote", `{"title":"x"}`},
		"promote an empty slug":     {http.MethodPost, one + "/promote", `{"slug":""}`},
		"promote a bad slug":        {http.MethodPost, one + "/promote", `{"slug":"No Slug"}`},
		"promote a project-wide":    {http.MethodPost, documentsPath + "/" + wide + "/promote", `{}`},
		"return without a body":     {http.MethodPost, one + "/return", ""},
		"return an empty slug":      {http.MethodPost, one + "/return", `{"slug":""}`},
		"return without any origin": {http.MethodPost, documentsPath + "/" + wide + "/return", `{}`},
	}
	for _, bad := range []string{"M-" + bareID(id), "x", "0", "-1", "D-"} {
		target := documentsPath + "/" + bad
		calls["get "+bad] = call{http.MethodGet, target, ""}
		calls["patch "+bad] = call{http.MethodPatch, target, `{}`}
		calls["delete "+bad] = call{http.MethodDelete, target, ""}
		calls["archive "+bad] = call{http.MethodPost, target + "/archive", ""}
		calls["unarchive "+bad] = call{http.MethodPost, target + "/unarchive", ""}
		calls["promote "+bad] = call{http.MethodPost, target + "/promote", `{}`}
		calls["return "+bad] = call{http.MethodPost, target + "/return", `{}`}
	}
	for name, c := range calls {
		t.Run(name, func(t *testing.T) {
			wantError(t, f.do(c.method, c.target, c.body), http.StatusBadRequest, codeInvalid)
		})
	}
	if got := f.documentState(); got != before {
		t.Errorf("a refused request changed %s to %s", before, got)
	}
}

func TestDocumentNotFound(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	elsewhere := f.initiative("beta", "Elsewhere").ID
	w := f.do(http.MethodPost, "/v1/projects/beta/documents",
		`{"kind":"note","title":"Theirs","initiative_id":"`+elsewhere+`"}`)
	other := decoded[service.DocumentView](t, w, http.StatusCreated)

	for _, id := range []string{"D-999", other.ID} {
		one := documentsPath + "/" + id
		for _, c := range []struct{ method, target, body string }{
			{http.MethodGet, one, ""},
			{http.MethodPatch, one, `{"title":"Taken"}`},
			{http.MethodDelete, one, ""},
			{http.MethodDelete, one + "?dry_run=true", ""},
			{http.MethodPost, one + "/archive", ""},
			{http.MethodPost, one + "/unarchive", ""},
			{http.MethodPost, one + "/promote", `{}`},
			{http.MethodPost, one + "/return", `{}`},
		} {
			wantError(t, f.do(c.method, c.target, c.body), http.StatusNotFound, codeNotFound)
		}
		wantError(t, f.do(http.MethodPatch, one, `{"title":"Taken"}`, ifMatchHeader, "*"),
			http.StatusNotFound, codeNotFound)
		wantError(t, f.do(http.MethodDelete, one, "", ifMatchHeader, "*"), http.StatusNotFound, codeNotFound)
	}
	for _, initiative := range []string{"I-999", elsewhere} {
		wantError(t, f.do(http.MethodGet, documentsPath+"?initiative_id="+initiative, ""),
			http.StatusNotFound, codeNotFound)
		wantError(t, f.do(http.MethodPost, documentsPath,
			`{"kind":"note","title":"x","initiative_id":"`+initiative+`"}`), http.StatusNotFound, codeNotFound)
	}
	if got := f.documentIDs("?include_archived=true"); len(got) != 0 {
		t.Errorf("alpha lists %v", got)
	}
	w = f.do(http.MethodGet, "/v1/projects/beta/documents/"+other.ID, "")
	if v := decoded[service.DocumentView](t, w, http.StatusOK); !reflect.DeepEqual(v, other) {
		t.Errorf("the other project's document is %+v, want %+v", v, other)
	}
}

func TestDocumentAccess(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	initiative := f.initiative("alpha", "Shop").ID
	id := f.newDocument(initiative, "Design", domain.DocDesign).ID
	promoted := f.newDocument(initiative, "Shared", domain.DocNote).ID
	f.documentAction(promoted, "promote", `{}`)
	one := documentsPath + "/" + id
	before := f.documentState()

	for _, target := range []string{documentsPath, one} {
		if w := f.send(f.readerSecret, http.MethodGet, target, ""); w.Code != http.StatusOK {
			t.Errorf("GET %s with a read grant: %d %s", target, w.Code, w.Body)
		}
	}
	for _, c := range []struct{ method, target, body string }{
		{http.MethodPost, documentsPath, `{"kind":"note","title":"x"}`},
		{http.MethodPatch, one, `{"title":"x"}`},
		{http.MethodDelete, one, ""},
		{http.MethodDelete, one + "?dry_run=true", ""},
		{http.MethodPost, one + "/archive", ""},
		{http.MethodPost, one + "/unarchive", ""},
		{http.MethodPost, one + "/promote", `{}`},
		{http.MethodPost, documentsPath + "/" + promoted + "/return", `{}`},
	} {
		wantError(t, f.send(f.readerSecret, c.method, c.target, c.body), http.StatusForbidden, codeForbidden)
	}
	wantError(t, f.send(f.readerSecret, http.MethodGet, "/v1/projects/beta/documents", ""),
		http.StatusNotFound, codeNotFound)
	if got := f.documentState(); got != before {
		t.Errorf("a refused request changed %s to %s", before, got)
	}
}

func TestPromoteAndReturnDocument(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	initiative := f.initiative("alpha", "Shop").ID
	id := f.newDocument(initiative, "Design", domain.DocDesign).ID

	got := f.documentAction(id, "promote", `{}`)
	if got.InitiativeID != "" || got.OriginInitiativeID != initiative || got.Slug != "design" || got.Body != "About Design" {
		t.Errorf("promoted to %+v", got)
	}
	got = f.documentAction(id, "return", `{"slug":null}`)
	if got.InitiativeID != initiative || got.OriginInitiativeID != "" || got.Slug != "design" {
		t.Errorf("returned to %+v", got)
	}
	if got = f.documentAction(id, "promote", `{"slug":"wide"}`); got.Slug != "wide" || got.InitiativeID != "" {
		t.Errorf("promoted to %+v", got)
	}
	if got = f.documentAction(id, "return", `{"slug":"home"}`); got.Slug != "home" || got.InitiativeID != initiative {
		t.Errorf("returned to %+v", got)
	}

	taken := f.newDocument("", "Home", domain.DocNote)
	before := f.documentState()
	wantError(t, f.do(http.MethodPost, documentsPath+"/"+id+"/promote", `{}`), http.StatusConflict, codeConflict)
	wantError(t, f.do(http.MethodPost, documentsPath+"/"+id+"/promote", `{"slug":"`+taken.Slug+`"}`),
		http.StatusConflict, codeConflict)
	if after := f.documentState(); after != before {
		t.Errorf("a refused promote changed %s to %s", before, after)
	}

	f.documentAction(id, "promote", `{"slug":"free"}`)
	f.newDocument(initiative, "Free", domain.DocNote)
	wantError(t, f.do(http.MethodPost, documentsPath+"/"+id+"/return", `{}`), http.StatusConflict, codeConflict)
}

func TestArchiveDocument(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	initiative := f.initiative("alpha", "Shop").ID
	id := f.newDocument(initiative, "Design", domain.DocDesign).ID
	promoted := f.newDocument(initiative, "Shared", domain.DocNote).ID
	f.documentAction(promoted, "promote", `{}`)
	one := documentsPath + "/" + id

	archived := f.documentAction(id, "archive", "")
	if !archived.Archived || archived.ArchivedAt == "" || archived.Body != "About Design" {
		t.Errorf("archived %+v", archived)
	}
	if again := f.documentAction(id, "archive", ""); again.ArchivedAt != archived.ArchivedAt {
		t.Errorf("archiving again answered %+v", again)
	}
	f.documentAction(promoted, "archive", "")
	if got := f.documentIDs(""); len(got) != 0 {
		t.Errorf("listed %v", got)
	}
	if got := f.documentIDs("?include_archived=true"); !slices.Equal(got, []string{id, promoted}) {
		t.Errorf("listed %v", got)
	}
	if got := f.getDocument(id); got.ArchivedAt != archived.ArchivedAt {
		t.Errorf("got %+v", got)
	}

	before := f.documentState()
	for _, c := range []struct{ method, target, body string }{
		{http.MethodPatch, one, `{"title":"x"}`},
		{http.MethodPost, one + "/promote", `{}`},
		{http.MethodPost, documentsPath + "/" + promoted + "/return", `{}`},
	} {
		wantError(t, f.do(c.method, c.target, c.body), http.StatusConflict, codeArchived)
	}
	wantError(t, f.do(http.MethodPatch, one, `{"title":"x"}`, ifMatchHeader, f.documentTag(id)),
		http.StatusConflict, codeArchived)
	if got := f.documentState(); got != before {
		t.Errorf("a refused request changed %s to %s", before, got)
	}
	decoded[service.DeleteView](t,
		f.do(http.MethodDelete, documentsPath+"/"+promoted, ""), http.StatusOK)

	for range 2 {
		if v := f.documentAction(id, "unarchive", ""); v.Archived || v.ArchivedAt != "" {
			t.Errorf("unarchived %+v", v)
		}
	}
	decoded[service.DocumentView](t, f.do(http.MethodPatch, one, `{"title":"x"}`), http.StatusOK)
}

func TestDocumentsOfAnArchivedInitiative(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	initiative := f.initiative("alpha", "Shop").ID
	id := f.newDocument(initiative, "Design", domain.DocDesign).ID
	promoted := f.newDocument(initiative, "Shared", domain.DocNote).ID
	f.documentAction(promoted, "promote", `{}`)
	f.archiveInitiativeKeeping(initiative)
	one := documentsPath + "/" + id

	before := f.documentState()
	for _, c := range []struct{ method, target, body string }{
		{http.MethodPost, documentsPath, `{"kind":"note","title":"x","initiative_id":"` + initiative + `"}`},
		{http.MethodPatch, one, `{"title":"x"}`},
		{http.MethodPost, one + "/promote", `{}`},
		{http.MethodPost, documentsPath + "/" + promoted + "/return", `{}`},
	} {
		wantError(t, f.do(c.method, c.target, c.body), http.StatusConflict, codeArchived)
	}
	if got := f.documentState(); got != before {
		t.Errorf("a refused request changed %s to %s", before, got)
	}
	if got := f.getDocument(id); !got.Archived || got.ArchivedAt != "" {
		t.Errorf("got %+v", got)
	}
	if got := f.documentIDs("?initiative_id=" + initiative); len(got) != 0 {
		t.Errorf("listed %v", got)
	}
	if got := f.documentIDs("?include_archived=true&initiative_id=" + initiative); !slices.Equal(got, []string{id}) {
		t.Errorf("listed %v", got)
	}
	if got := f.documentIDs(""); !slices.Equal(got, []string{promoted}) {
		t.Errorf("listed %v", got)
	}

	if v := f.documentAction(id, "archive", ""); v.ArchivedAt == "" {
		t.Errorf("archived %+v", v)
	}
	if v := f.documentAction(id, "unarchive", ""); v.ArchivedAt != "" || !v.Archived {
		t.Errorf("unarchived %+v", v)
	}
	decoded[service.DeleteView](t, f.do(http.MethodDelete, one, ""), http.StatusOK)
}

func TestDeleteDocument(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	id := f.newDocument("", "Design", domain.DocDesign).ID
	keep := f.newDocument("", "Keep", domain.DocNote).ID
	one := documentsPath + "/" + id
	want := service.DeleteView{ID: id, Kind: "document", Deleted: map[string]int{"documents": 1}}
	before := f.documentState()

	preview := decoded[service.DeleteView](t, f.do(http.MethodDelete, one+"?dry_run=true", ""), http.StatusOK)
	if !reflect.DeepEqual(preview, want) || f.documentState() != before {
		t.Errorf("dry run = %+v, want %+v", preview, want)
	}
	w := f.do(http.MethodDelete, one+"?dry_run=false", "")
	if got := decoded[service.DeleteView](t, w, http.StatusOK); !reflect.DeepEqual(got, want) {
		t.Errorf("delete = %+v, want %+v", got, want)
	}
	wantError(t, f.do(http.MethodGet, one, ""), http.StatusNotFound, codeNotFound)
	if got := f.documentIDs(""); !slices.Equal(got, []string{keep}) {
		t.Errorf("listed %v", got)
	}
}

func TestDocumentBodyTooLarge(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	initiative := f.initiative("alpha", "Shop").ID
	id := f.newDocument(initiative, "Design", domain.DocDesign).ID
	one := documentsPath + "/" + id
	before := f.documentState()

	huge := strings.Repeat("x", int(f.server.maxBodyBytes))
	for _, c := range []struct{ method, target, body string }{
		{http.MethodPost, documentsPath, `{"kind":"note","title":"x","body":"` + huge + `"}`},
		{http.MethodPatch, one, `{"body":"` + huge + `"}`},
		{http.MethodPost, one + "/promote", `{"slug":"` + huge + `"}`},
		{http.MethodPost, one + "/return", `{"slug":"` + huge + `"}`},
	} {
		wantError(t, f.do(c.method, c.target, c.body), http.StatusRequestEntityTooLarge, codeTooLarge)
	}
	if got := f.documentState(); got != before {
		t.Errorf("a refused request changed %s to %s", before, got)
	}
}

func TestDocumentListHasNoBodies(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	want := f.newDocument("", "Design", domain.DocDesign)

	w := f.do(http.MethodGet, documentsPath, "")
	got := decoded[page[service.DocumentView]](t, w, http.StatusOK)
	want.Body = ""
	if len(got.Items) != 1 || !reflect.DeepEqual(got.Items[0], want) {
		t.Errorf("listed %+v, want %+v", got.Items, want)
	}
	if strings.Contains(w.Body.String(), "About Design") || w.Header().Get("ETag") != "" {
		t.Errorf("body %s, ETag %q", w.Body, w.Header().Get("ETag"))
	}
}

func TestDocumentPaging(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	shop := f.initiative("alpha", "Shop").ID
	done := f.initiative("alpha", "Done").ID

	var all, active, wide, ofShop, ofDone, notes []string
	for i := range 12 {
		initiative := []string{"", shop, done}[i%3]
		kind := []domain.DocKind{domain.DocNote, domain.DocDesign}[i%2]
		id := f.newDocument(initiative, "Doc "+strconv.Itoa(i), kind).ID
		all = append(all, id)
		if initiative == done {
			ofDone = append(ofDone, id)
			continue
		}
		// One of each scope is archived on its own.
		if i == 3 || i == 4 {
			f.documentAction(id, "archive", "")
			continue
		}
		active = append(active, id)
		if initiative == "" {
			wide = append(wide, id)
		} else {
			ofShop = append(ofShop, id)
		}
		if kind == domain.DocNote {
			notes = append(notes, id)
		}
	}
	f.archiveInitiativeKeeping(done)
	id := func(v service.DocumentView) string { return v.ID }

	for query, want := range map[string][]string{
		"":                               active,
		"?include_archived=true":         all,
		"?project_only=false":            active,
		"?project_only=true":             wide,
		"?initiative_id=" + shop:         ofShop,
		"?initiative_id=" + bareID(done): nil,
		"?kind=NOTE":                     notes,
		"?kind=brief":                    nil,
		"?include_archived=true&initiative_id=" + done: ofDone,
	} {
		for _, limit := range []int{1, 2, 3, 500} {
			if got := walk(f.identityFixture, documentsPath+query, limit, id); !slices.Equal(got, want) {
				t.Errorf("%q limit %d: %v, want %v", query, limit, got, want)
			}
		}
	}

	encode := base64.RawURLEncoding.EncodeToString
	for _, query := range []string{
		"limit=0", "limit=ten", "cursor=", "cursor=!!",
		"cursor=" + encode([]byte("initiatives\x00"+active[0])),
		"cursor=" + encode([]byte("documents\x00D-999")),
	} {
		wantError(t, f.do(http.MethodGet, documentsPath+"?"+query, ""), http.StatusBadRequest, codeInvalid)
	}

	first := list[service.DocumentView](f.identityFixture, documentsPath+"?limit=1")
	wantError(t, f.do(http.MethodGet, documentsPath+"?initiative_id="+shop+"&cursor="+first.NextCursor, ""),
		http.StatusBadRequest, codeInvalid)
}

func TestDocumentIfMatch(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	initiative := f.initiative("alpha", "Shop").ID
	id := f.newDocument(initiative, "Design", domain.DocDesign).ID
	one := documentsPath + "/" + id

	stale := f.documentTag(id)
	w := f.do(http.MethodPatch, one, `{"body":"new"}`, ifMatchHeader, stale)
	decoded[service.DocumentView](t, w, http.StatusOK)
	f.wantDocumentTagged(w, id)
	current := w.Header().Get("ETag")
	if current == stale {
		t.Fatal("the tag did not change")
	}

	before := f.documentState()
	for _, tag := range []string{stale, "W/" + current, `"other"`, ""} {
		for _, c := range []struct{ method, target, body string }{
			{http.MethodPatch, one, `{"title":"Lost"}`},
			{http.MethodDelete, one, ""},
			{http.MethodDelete, one + "?dry_run=true", ""},
		} {
			wantError(t, f.do(c.method, c.target, c.body, ifMatchHeader, tag),
				http.StatusPreconditionFailed, codeVersionMismatch)
		}
	}
	for _, c := range []struct{ method, target, body string }{
		{http.MethodGet, documentsPath, ""},
		{http.MethodGet, one, ""},
		{http.MethodPost, documentsPath, `{"kind":"note","title":"x"}`},
		{http.MethodPost, one + "/archive", ""},
		{http.MethodPost, one + "/unarchive", ""},
		{http.MethodPost, one + "/promote", `{}`},
		{http.MethodPost, one + "/return", `{}`},
	} {
		wantError(t, f.do(c.method, c.target, c.body, ifMatchHeader, current), http.StatusBadRequest, codeInvalid)
	}
	if got := f.documentState(); got != before {
		t.Errorf("a refused request changed %s to %s", before, got)
	}

	for i, tag := range []string{`"other", ` + current, "*"} {
		w := f.do(http.MethodPatch, one, `{"title":"`+strconv.Itoa(i)+`"}`, ifMatchHeader, tag)
		decoded[service.DocumentView](t, w, http.StatusOK)
		current = w.Header().Get("ETag")
	}
	decoded[service.DeleteView](t,
		f.do(http.MethodDelete, one+"?dry_run=true", "", ifMatchHeader, current), http.StatusOK)
	decoded[service.DeleteView](t, f.do(http.MethodDelete, one, "", ifMatchHeader, current), http.StatusOK)
	wantError(t, f.do(http.MethodGet, one, ""), http.StatusNotFound, codeNotFound)
}
