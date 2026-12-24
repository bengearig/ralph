package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

const initiativesPath = "/v1/projects/alpha/initiatives"

// planFixture is the identity fixture with a write grant for root on the
// projects alpha and beta, and a principal that only reads alpha.
type planFixture struct {
	*identityFixture
	beta         domain.Project
	readerSecret string
}

func newPlanFixture(t *testing.T) *planFixture {
	t.Helper()
	f := &planFixture{identityFixture: newIdentityFixture(t, nil)}
	f.beta = f.project("beta")
	f.grant(f.root, f.alpha, domain.RoleWrite)
	f.grant(f.root, f.beta, domain.RoleWrite)
	reader := f.principal("reader")
	f.grant(reader, f.alpha, domain.RoleRead)
	f.readerSecret, _ = f.key(reader, nil)
	return f
}

// svc seeds what the API has no route for yet.
func (f *planFixture) svc(p domain.Project) *service.Service {
	f.t.Helper()
	s, err := f.server.services.Service(p.ID, domain.Principal{})
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

func (f *planFixture) initiative(slug, title string) service.InitiativeView {
	f.t.Helper()
	w := f.do(http.MethodPost, "/v1/projects/"+slug+"/initiatives", `{"title":"`+title+`"}`)
	return decoded[service.InitiativeView](f.t, w, http.StatusCreated)
}

func (f *planFixture) get(id string) service.InitiativeView {
	f.t.Helper()
	return decoded[service.InitiativeView](f.t, f.do(http.MethodGet, initiativesPath+"/"+id, ""), http.StatusOK)
}

func (f *planFixture) listed(query string) []service.InitiativeView {
	f.t.Helper()
	return list[service.InitiativeView](f.identityFixture, initiativesPath+query).Items
}

func (f *planFixture) tag(id string) string {
	f.t.Helper()
	w := f.do(http.MethodGet, initiativesPath+"/"+id, "")
	tag := w.Header().Get("ETag")
	if w.Code != http.StatusOK || tag == "" {
		f.t.Fatalf("GET %s: %d %s, ETag %q", id, w.Code, w.Body, tag)
	}
	return tag
}

// wantTagged checks that w sends what a GET of the initiative does, with its tag.
func (f *planFixture) wantTagged(w *httptest.ResponseRecorder, id string) {
	f.t.Helper()
	read := f.do(http.MethodGet, initiativesPath+"/"+id, "")
	if tag := w.Header().Get("ETag"); tag == "" || tag != read.Header().Get("ETag") || tag != entityTag(read.Body.Bytes()) {
		f.t.Errorf("ETag = %q, a GET sends %q", tag, read.Header().Get("ETag"))
	}
	if w.Body.String() != read.Body.String() {
		f.t.Errorf("body = %s, a GET sends %s", w.Body, read.Body)
	}
}

func (f *planFixture) milestone(initiative, title string) service.MilestoneView {
	f.t.Helper()
	id, err := domain.ParseID(domain.KindInitiative, initiative)
	if err != nil {
		f.t.Fatal(err)
	}
	v, err := f.svc(f.alpha).CreateMilestone(f.t.Context(), service.MilestoneInput{InitiativeID: id, Title: title})
	if err != nil {
		f.t.Fatal(err)
	}
	return v
}

func (f *planFixture) document(initiative, title string, kind domain.DocKind) service.DocumentView {
	f.t.Helper()
	var id int64
	if initiative != "" {
		var err error
		if id, err = domain.ParseID(domain.KindInitiative, initiative); err != nil {
			f.t.Fatal(err)
		}
	}
	v, err := f.svc(f.alpha).CreateDocument(f.t.Context(),
		service.DocumentInput{InitiativeID: id, Kind: kind, Title: title})
	if err != nil {
		f.t.Fatal(err)
	}
	return v
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// state is everything of alpha's initiatives, to tell that nothing changed.
func (f *planFixture) state() string {
	f.t.Helper()
	out := f.do(http.MethodGet, initiativesPath+"?include_archived=true", "").Body.String()
	status, err := f.svc(f.alpha).Status(f.t.Context(), 0, service.ListOptions{IncludeArchived: true})
	if err != nil {
		f.t.Fatal(err)
	}
	docs, err := f.svc(f.alpha).ListDocuments(f.t.Context(), service.DocumentFilter{IncludeArchived: true})
	if err != nil {
		f.t.Fatal(err)
	}
	return out + asJSON(f.t, status) + asJSON(f.t, docs)
}

func TestCreateAndGetInitiative(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)

	w := f.do(http.MethodPost, initiativesPath,
		`{"title":" Web Shop ","brief":" sell ","parent_card":"PROJ-1","sprint":"S1"}`)
	got := decoded[service.InitiativeView](t, w, http.StatusCreated)
	if got.Title != "Web Shop" || got.Slug != "web-shop" || got.Brief != "sell" || got.ParentCard != "PROJ-1" ||
		got.Sprint != "S1" || !strings.HasPrefix(got.ID, "I-") {
		t.Errorf("created %+v", got)
	}
	f.wantTagged(w, got.ID)

	w = f.do(http.MethodPost, initiativesPath, `{"title":"Web Shop","slug":null}`)
	if v := decoded[service.InitiativeView](t, w, http.StatusCreated); v.Slug != "web-shop-2" {
		t.Errorf("slug = %q", v.Slug)
	}
	w = f.do(http.MethodPost, initiativesPath, `{"title":"Docs","slug":"manual"}`)
	if v := decoded[service.InitiativeView](t, w, http.StatusCreated); v.Slug != "manual" {
		t.Errorf("slug = %q", v.Slug)
	}
	wantError(t, f.do(http.MethodPost, initiativesPath, `{"title":"Other","slug":"manual"}`),
		http.StatusConflict, codeConflict)

	number := strings.TrimPrefix(got.ID, "I-")
	for _, id := range []string{got.ID, "i-" + number, number} {
		if v := f.get(id); !reflect.DeepEqual(v, got) {
			t.Errorf("GET %s = %+v, want %+v", id, v, got)
		}
	}
}

func TestUpdateInitiative(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	w := f.do(http.MethodPost, initiativesPath, `{"title":"Shop","brief":"b","parent_card":"PROJ-1","sprint":"S1"}`)
	created := decoded[service.InitiativeView](t, w, http.StatusCreated)
	target := initiativesPath + "/" + created.ID

	w = f.do(http.MethodPatch, target, `{"title":" Store "}`)
	got := decoded[service.InitiativeView](t, w, http.StatusOK)
	if got.Title != "Store" || got.Slug != "shop" || got.Brief != "b" || got.ParentCard != "PROJ-1" || got.Sprint != "S1" {
		t.Errorf("updated to %+v", got)
	}
	f.wantTagged(w, created.ID)

	w = f.do(http.MethodPatch, target, `{"title":null,"brief":"","parent_card":"","sprint":""}`)
	got = decoded[service.InitiativeView](t, w, http.StatusOK)
	if got.Title != "Store" || got.Brief != "" || got.ParentCard != "" || got.Sprint != "" {
		t.Errorf("cleared to %+v", got)
	}
	f.wantTagged(w, created.ID)

	before := f.state()
	w = f.do(http.MethodPatch, target, `{}`)
	if v := decoded[service.InitiativeView](t, w, http.StatusOK); !reflect.DeepEqual(v, got) || f.state() != before {
		t.Errorf("an empty patch answered %+v, want %+v", v, got)
	}
}

func TestInitiativeValidation(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	id := f.initiative("alpha", "Shop").ID
	f.document(id, "Design", domain.DocDesign)
	one := initiativesPath + "/" + id
	before := f.state()

	type call struct{ method, target, body string }
	calls := map[string]call{
		"list limit":                {http.MethodGet, initiativesPath + "?limit=501", ""},
		"list include_archived":     {http.MethodGet, initiativesPath + "?include_archived=yes", ""},
		"list unknown parameter":    {http.MethodGet, initiativesPath + "?force=true", ""},
		"list with a body":          {http.MethodGet, initiativesPath, `{}`},
		"create without a body":     {http.MethodPost, initiativesPath, ""},
		"create without a title":    {http.MethodPost, initiativesPath, `{}`},
		"create with a blank title": {http.MethodPost, initiativesPath, `{"title":" "}`},
		"create with an empty slug": {http.MethodPost, initiativesPath, `{"title":"x","slug":""}`},
		"create with a bad slug":    {http.MethodPost, initiativesPath, `{"title":"x","slug":"No Slug"}`},
		"create with a bad card":    {http.MethodPost, initiativesPath, `{"title":"x","parent_card":"nope"}`},
		"create with a bad sprint":  {http.MethodPost, initiativesPath, `{"title":"x","sprint":"a\nb"}`},
		"create with an ID":         {http.MethodPost, initiativesPath, `{"title":"x","id":"I-9"}`},
		"get with a parameter":      {http.MethodGet, one + "?include_archived=true", ""},
		"patch without a body":      {http.MethodPatch, one, ""},
		"patch to a blank title":    {http.MethodPatch, one, `{"title":" "}`},
		"patch of the slug":         {http.MethodPatch, one, `{"slug":"x"}`},
		"patch to a bad card":       {http.MethodPatch, one, `{"title":"y","parent_card":"nope"}`},
		"delete force":              {http.MethodDelete, one + "?force=yes", ""},
		"delete dry_run":            {http.MethodDelete, one + "?dry_run=", ""},
		"delete with a body":        {http.MethodDelete, one, `{}`},
		"archive without a body":    {http.MethodPost, one + "/archive", ""},
		"archive unknown field":     {http.MethodPost, one + "/archive", `{"documents":"all"}`},
		"promote a number":          {http.MethodPost, one + "/archive", `{"promote":1}`},
		"promote one ID":            {http.MethodPost, one + "/archive", `{"promote":"D-1"}`},
		"promote an empty word":     {http.MethodPost, one + "/archive", `{"promote":""}`},
		"promote a wrong prefix":    {http.MethodPost, one + "/archive", `{"promote":["T-1"]}`},
		"promote a fraction":        {http.MethodPost, one + "/archive", `{"promote":[1.5]}`},
		"promote a null":            {http.MethodPost, one + "/archive", `{"promote":[null]}`},
		"promote a mix":             {http.MethodPost, one + "/archive", `{"promote":["all","D-1"]}`},
		"promote an unknown ID":     {http.MethodPost, one + "/archive", `{"promote":["D-99"]}`},
		"unarchive with a body":     {http.MethodPost, one + "/unarchive", `{}`},
	}
	for _, bad := range []string{"M-" + strings.TrimPrefix(id, "I-"), "x", "0", "-1", "I-"} {
		target := initiativesPath + "/" + bad
		calls["get "+bad] = call{http.MethodGet, target, ""}
		calls["patch "+bad] = call{http.MethodPatch, target, `{}`}
		calls["delete "+bad] = call{http.MethodDelete, target, ""}
		calls["archive "+bad] = call{http.MethodPost, target + "/archive", `{}`}
		calls["unarchive "+bad] = call{http.MethodPost, target + "/unarchive", ""}
	}
	for name, c := range calls {
		t.Run(name, func(t *testing.T) {
			wantError(t, f.do(c.method, c.target, c.body), http.StatusBadRequest, codeInvalid)
		})
	}
	for _, target := range []string{initiativesPath, one} {
		wantError(t, f.do(http.MethodGet, target, "", ifMatchHeader, "*"), http.StatusBadRequest, codeInvalid)
	}
	if got := f.state(); got != before {
		t.Errorf("a refused request changed %s to %s", before, got)
	}
}

func TestInitiativeNotFound(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	other := f.initiative("beta", "Elsewhere")
	if _, err := f.svc(f.alpha).CreateOneOff(t.Context(), service.OneOffInput{Title: "Fix"}); err != nil {
		t.Fatal(err)
	}
	hidden, err := f.store.ListInitiatives(t.Context(),
		store.InitiativeFilter{ProjectID: f.alpha.ID, Implicit: store.ImplicitOnly})
	if err != nil || len(hidden) != 1 {
		t.Fatalf("hidden initiatives = %v, %v", hidden, err)
	}

	for _, id := range []string{"I-999", other.ID, domain.FormatID(domain.KindInitiative, hidden[0].ID)} {
		one := initiativesPath + "/" + id
		for _, c := range []struct{ method, target, body string }{
			{http.MethodGet, one, ""},
			{http.MethodPatch, one, `{"title":"Taken"}`},
			{http.MethodDelete, one, ""},
			{http.MethodDelete, one + "?force=true", ""},
			{http.MethodDelete, one + "?dry_run=true", ""},
			{http.MethodPost, one + "/archive", `{"promote":"all"}`},
			{http.MethodPost, one + "/unarchive", ""},
		} {
			wantError(t, f.do(c.method, c.target, c.body), http.StatusNotFound, codeNotFound)
		}
		for _, method := range []string{http.MethodPatch, http.MethodDelete} {
			body := ""
			if method == http.MethodPatch {
				body = `{"title":"Taken"}`
			}
			wantError(t, f.do(method, one, body, ifMatchHeader, "*"), http.StatusNotFound, codeNotFound)
		}
	}
	if got := f.listed("?include_archived=true"); len(got) != 0 {
		t.Errorf("alpha lists %+v", got)
	}
	w := f.do(http.MethodGet, "/v1/projects/beta/initiatives/"+other.ID, "")
	if v := decoded[service.InitiativeView](t, w, http.StatusOK); !reflect.DeepEqual(v, other) {
		t.Errorf("the other project's initiative is %+v, want %+v", v, other)
	}
}

func TestInitiativeAccess(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	id := f.initiative("alpha", "Shop").ID
	one := initiativesPath + "/" + id
	before := f.state()

	for _, target := range []string{initiativesPath, one} {
		if w := f.send(f.readerSecret, http.MethodGet, target, ""); w.Code != http.StatusOK {
			t.Errorf("GET %s with a read grant: %d %s", target, w.Code, w.Body)
		}
	}
	for _, c := range []struct{ method, target, body string }{
		{http.MethodPost, initiativesPath, `{"title":"x"}`},
		{http.MethodPatch, one, `{"title":"x"}`},
		{http.MethodDelete, one, ""},
		{http.MethodDelete, one + "?dry_run=true", ""},
		{http.MethodPost, one + "/archive", `{}`},
		{http.MethodPost, one + "/unarchive", ""},
	} {
		wantError(t, f.send(f.readerSecret, c.method, c.target, c.body), http.StatusForbidden, codeForbidden)
	}
	wantError(t, f.send(f.readerSecret, http.MethodGet, "/v1/projects/beta/initiatives", ""),
		http.StatusNotFound, codeNotFound)
	if got := f.state(); got != before {
		t.Errorf("a refused request changed %s to %s", before, got)
	}
}

func TestArchiveInitiative(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	id := f.initiative("alpha", "Shop").ID
	keep := f.initiative("alpha", "Other").ID
	one := initiativesPath + "/" + id

	w := f.do(http.MethodPost, one+"/archive", `{}`)
	archived := decoded[service.InitiativeView](t, w, http.StatusOK)
	if archived.ArchivedAt == "" || len(archived.PromotedDocuments) != 0 || w.Header().Get("ETag") != "" {
		t.Errorf("archived %+v, ETag %q", archived, w.Header().Get("ETag"))
	}
	again := decoded[service.InitiativeView](t, f.do(http.MethodPost, one+"/archive", `{}`), http.StatusOK)
	if again.ArchivedAt != archived.ArchivedAt {
		t.Errorf("archiving again answered %+v", again)
	}
	if got := f.listed(""); len(got) != 1 || got[0].ID != keep {
		t.Errorf("listed %+v", got)
	}
	if got := f.listed("?include_archived=false"); len(got) != 1 {
		t.Errorf("listed %+v", got)
	}
	if got := f.listed("?include_archived=true"); len(got) != 2 || got[0].ID != id || got[0].ArchivedAt == "" {
		t.Errorf("listed %+v", got)
	}
	if got := f.get(id); got.ArchivedAt != archived.ArchivedAt {
		t.Errorf("got %+v", got)
	}
	wantError(t, f.do(http.MethodPatch, one, `{"title":"x"}`), http.StatusConflict, codeArchived)
	wantError(t, f.do(http.MethodPatch, one, `{"title":"x"}`, ifMatchHeader, f.tag(id)),
		http.StatusConflict, codeArchived)

	for range 2 {
		w := f.do(http.MethodPost, one+"/unarchive", "")
		if v := decoded[service.InitiativeView](t, w, http.StatusOK); v.ArchivedAt != "" {
			t.Errorf("unarchived %+v", v)
		}
	}
	decoded[service.InitiativeView](t, f.do(http.MethodPatch, one, `{"title":"x"}`), http.StatusOK)
}

func TestArchiveInitiativeDocumentChoice(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		promote  func(design, note service.DocumentView) string
		promoted func(design, note service.DocumentView) []string
	}{
		"none": {
			func(_, _ service.DocumentView) string { return `"none"` },
			func(_, _ service.DocumentView) []string { return nil },
		},
		"all": {
			func(_, _ service.DocumentView) string { return `"all"` },
			func(d, n service.DocumentView) []string { return []string{d.ID, n.ID} },
		},
		"a display ID": {
			func(d, _ service.DocumentView) string { return `["` + strings.ToLower(d.ID) + `"]` },
			func(d, _ service.DocumentView) []string { return []string{d.ID} },
		},
		"a number": {
			func(_, n service.DocumentView) string { return `[` + strings.TrimPrefix(n.ID, "D-") + `]` },
			func(_, n service.DocumentView) []string { return []string{n.ID} },
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newPlanFixture(t)
			id := f.initiative("alpha", "Shop").ID
			design := f.document(id, "Design", domain.DocDesign)
			note := f.document(id, "Scratch", domain.DocNote)
			target := initiativesPath + "/" + id + "/archive"
			before := f.state()

			for _, body := range []string{`{}`, `{"promote":[]}`, `{"promote":null}`} {
				detail := wantError(t, f.do(http.MethodPost, target, body),
					http.StatusConflict, codeDocumentChoiceRequired)
				if !strings.Contains(detail.Message, design.ID) || !strings.Contains(detail.Message, note.ID) {
					t.Errorf("message = %q", detail.Message)
				}
				want := &documentChoiceDetail{
					Initiative: id,
					Documents: []service.DocumentSummary{
						{ID: design.ID, Kind: design.Kind, Title: design.Title},
						{ID: note.ID, Kind: note.Kind, Title: note.Title},
					},
					Suggested: []service.DocumentSummary{{ID: design.ID, Kind: design.Kind, Title: design.Title}},
				}
				if !reflect.DeepEqual(detail.DocumentChoice, want) {
					t.Errorf("document_choice = %+v, want %+v", detail.DocumentChoice, want)
				}
			}
			if got := f.state(); got != before {
				t.Errorf("a refused archive changed %s to %s", before, got)
			}

			w := f.do(http.MethodPost, target, `{"promote":`+tt.promote(design, note)+`}`)
			got := decoded[service.InitiativeView](t, w, http.StatusOK)
			if want := tt.promoted(design, note); got.ArchivedAt == "" || !slices.Equal(got.PromotedDocuments, want) {
				t.Errorf("promoted %v, want %v", got.PromotedDocuments, want)
			}
		})
	}
}

func TestDeleteInitiative(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	empty := f.initiative("alpha", "Empty").ID
	id := f.initiative("alpha", "Shop").ID
	f.milestone(id, "First")
	f.document(id, "Design", domain.DocDesign)
	one := initiativesPath + "/" + id
	before := f.state()

	for _, query := range []string{"", "?force=false", "?dry_run=true"} {
		wantError(t, f.do(http.MethodDelete, one+query, ""), http.StatusConflict, codeNeedsForce)
	}
	preview := decoded[service.DeleteView](t, f.do(http.MethodDelete, one+"?dry_run=true&force=true", ""), http.StatusOK)
	want := service.DeleteView{ID: id, Kind: "initiative", Deleted: map[string]int{"milestones": 1, "documents": 1}}
	if !reflect.DeepEqual(preview, want) {
		t.Errorf("dry run = %+v, want %+v", preview, want)
	}
	if got := f.state(); got != before {
		t.Errorf("a dry run or a refusal changed %s to %s", before, got)
	}

	got := decoded[service.DeleteView](t, f.do(http.MethodDelete, one+"?force=true", ""), http.StatusOK)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("delete = %+v, want %+v", got, want)
	}
	wantError(t, f.do(http.MethodGet, one, ""), http.StatusNotFound, codeNotFound)

	decoded[service.InitiativeView](t,
		f.do(http.MethodPost, initiativesPath+"/"+empty+"/archive", `{}`), http.StatusOK)
	got = decoded[service.DeleteView](t, f.do(http.MethodDelete, initiativesPath+"/"+empty, ""), http.StatusOK)
	if got.ID != empty || len(f.listed("?include_archived=true")) != 0 {
		t.Errorf("deleted %+v", got)
	}
}

func TestInitiativeWritesInAnArchivedProject(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	id := f.initiative("alpha", "Shop").ID
	one := initiativesPath + "/" + id
	before := f.state()
	decoded[service.ProjectView](t, f.do(http.MethodPost, "/v1/projects/alpha/archive", ""), http.StatusOK)

	for _, c := range []struct{ method, target, body string }{
		{http.MethodPost, initiativesPath, `{"title":"x"}`},
		{http.MethodPatch, one, `{"title":"x"}`},
		{http.MethodDelete, one, ""},
		{http.MethodDelete, one + "?dry_run=true", ""},
		{http.MethodPost, one + "/archive", `{}`},
		{http.MethodPost, one + "/unarchive", ""},
	} {
		wantError(t, f.do(c.method, c.target, c.body), http.StatusConflict, codeArchived)
	}
	f.get(id)
	if got := f.state(); got != before {
		t.Errorf("a refused request changed %s to %s", before, got)
	}
}

func TestInitiativePaging(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	var all, active []string
	for i := range 7 {
		id := f.initiative("alpha", "Plan "+strconv.Itoa(i)).ID
		all = append(all, id)
		if i%3 == 0 {
			decoded[service.InitiativeView](t,
				f.do(http.MethodPost, initiativesPath+"/"+id+"/archive", `{}`), http.StatusOK)
		} else {
			active = append(active, id)
		}
	}
	f.initiative("beta", "Elsewhere")
	id := func(v service.InitiativeView) string { return v.ID }

	for _, limit := range []int{1, 2, 4, 7, 500} {
		if got := walk(f.identityFixture, initiativesPath, limit, id); !slices.Equal(got, active) {
			t.Errorf("limit %d: %v, want %v", limit, got, active)
		}
		if got := walk(f.identityFixture, initiativesPath+"?include_archived=true", limit, id); !slices.Equal(got, all) {
			t.Errorf("limit %d with archived: %v, want %v", limit, got, all)
		}
	}

	encode := base64.RawURLEncoding.EncodeToString
	for _, query := range []string{
		"limit=0", "limit=501", "limit=ten", "cursor=", "cursor=!!",
		"cursor=" + encode([]byte("projects\x00"+active[0])),
		"cursor=" + encode([]byte("initiatives\x00I-999")),
	} {
		wantError(t, f.do(http.MethodGet, initiativesPath+"?"+query, ""), http.StatusBadRequest, codeInvalid)
	}

	first := list[service.InitiativeView](f.identityFixture, initiativesPath+"?limit=1")
	next := initiativesPath + "?cursor=" + first.NextCursor
	decoded[service.InitiativeView](t,
		f.do(http.MethodPost, initiativesPath+"/"+active[0]+"/archive", `{}`), http.StatusOK)
	wantError(t, f.do(http.MethodGet, next, ""), http.StatusBadRequest, codeInvalid)
	rest := list[service.InitiativeView](f.identityFixture, next+"&include_archived=true")
	if len(rest.Items) != 5 || rest.NextCursor != "" {
		t.Errorf("%d items, cursor %q", len(rest.Items), rest.NextCursor)
	}
}

func TestInitiativeIfMatch(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	id := f.initiative("alpha", "Shop").ID
	f.milestone(id, "First")
	one := initiativesPath + "/" + id

	stale := f.tag(id)
	w := f.do(http.MethodPatch, one, `{"title":"Store"}`, ifMatchHeader, stale)
	decoded[service.InitiativeView](t, w, http.StatusOK)
	f.wantTagged(w, id)
	current := w.Header().Get("ETag")
	if current == stale {
		t.Fatal("the tag did not change")
	}

	before := f.state()
	for _, tag := range []string{stale, "W/" + current, `"other"`, ""} {
		for _, c := range []struct{ method, target, body string }{
			{http.MethodPatch, one, `{"title":"Lost"}`},
			{http.MethodDelete, one + "?force=true", ""},
			{http.MethodDelete, one + "?force=true&dry_run=true", ""},
		} {
			wantError(t, f.do(c.method, c.target, c.body, ifMatchHeader, tag),
				http.StatusPreconditionFailed, codeVersionMismatch)
		}
	}
	if got := f.state(); got != before {
		t.Errorf("a stale request changed %s to %s", before, got)
	}

	for i, tag := range []string{`"other", ` + current, "*"} {
		w := f.do(http.MethodPatch, one, `{"brief":"`+strconv.Itoa(i)+`"}`, ifMatchHeader, tag)
		decoded[service.InitiativeView](t, w, http.StatusOK)
		current = w.Header().Get("ETag")
	}
	decoded[service.DeleteView](t,
		f.do(http.MethodDelete, one+"?force=true&dry_run=true", "", ifMatchHeader, current), http.StatusOK)
	decoded[service.DeleteView](t,
		f.do(http.MethodDelete, one+"?force=true", "", ifMatchHeader, current), http.StatusOK)
	wantError(t, f.do(http.MethodGet, one, ""), http.StatusNotFound, codeNotFound)
}

func TestConcurrentInitiativeUpdates(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	id := f.initiative("alpha", "Shop").ID
	one := initiativesPath + "/" + id

	for round := range 10 {
		tag := f.tag(id)
		var responses [2]*httptest.ResponseRecorder
		var wg sync.WaitGroup
		for i := range responses {
			wg.Go(func() {
				body := `{"title":"round ` + strconv.Itoa(round) + ` writer ` + strconv.Itoa(i) + `"}`
				responses[i] = f.do(http.MethodPatch, one, body, ifMatchHeader, tag)
			})
		}
		wg.Wait()

		winner, loser := responses[0], responses[1]
		if winner.Code != http.StatusOK {
			winner, loser = loser, winner
		}
		won := decoded[service.InitiativeView](t, winner, http.StatusOK)
		wantError(t, loser, http.StatusPreconditionFailed, codeVersionMismatch)
		if got := f.get(id); got.Title != won.Title {
			t.Errorf("title = %q, want the winner's %q", got.Title, won.Title)
		}
	}
}
