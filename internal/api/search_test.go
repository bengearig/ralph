package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/embed/fake"
	"github.com/bengearig/ralph/internal/processor"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

const (
	searchPath = "/v1/projects/alpha/search"
	indexPath  = "/v1/projects/alpha/index"
)

// embeddingFactory is the server's factory with an embedder of the test's own.
type embeddingFactory struct {
	st   store.Store
	opts service.Options
}

func (f embeddingFactory) Service(projectID int64, by domain.Principal) (*service.Service, error) {
	opts := f.opts
	opts.ProjectID = projectID
	opts.Actor = service.Actor{ID: by.ID, Name: by.Name}
	return service.New(f.st, opts)
}

type searchFixture struct {
	*planFixture
	embedder *fake.Embedder
	factory  embeddingFactory
}

func newSearchFixture(t *testing.T) *searchFixture {
	t.Helper()
	f := &searchFixture{planFixture: newPlanFixture(t), embedder: fake.New()}
	opts := appservice.Options(defaultConfig(t), nil)
	opts.Index.Embedder = f.embedder
	f.factory = embeddingFactory{st: f.store, opts: opts}
	f.server.services = f.factory
	return f
}

// index embeds everything of the project, as the server's processor would.
func (f *searchFixture) index(p domain.Project) {
	f.t.Helper()
	if _, err := f.svc(p).Reindex(f.t.Context(), false, nil); err != nil {
		f.t.Fatal(err)
	}
}

// processQueue runs one processor pass over the project's index inbox.
func (f *searchFixture) processQueue(p domain.Project, o processor.PassOptions) {
	f.t.Helper()
	pr, err := processor.New(processor.Options{Store: f.store, ProjectID: p.ID, Indexer: f.factory.opts.Index})
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := pr.Once(f.t.Context(), o); err != nil {
		f.t.Fatal(err)
	}
}

func (f *planFixture) search(query string) service.SearchView {
	f.t.Helper()
	w := f.do(http.MethodGet, searchPath+query, "")
	if tag := w.Header().Get("ETag"); tag != "" {
		f.t.Errorf("ETag %q on a search", tag)
	}
	return decoded[service.SearchView](f.t, w, http.StatusOK)
}

func (f *planFixture) indexStatus() service.IndexStatusView {
	f.t.Helper()
	w := f.do(http.MethodGet, indexPath, "")
	if tag := w.Header().Get("ETag"); tag != "" {
		f.t.Errorf("ETag %q on the index status", tag)
	}
	return decoded[service.IndexStatusView](f.t, w, http.StatusOK)
}

func hitIDs(v service.SearchView) []string {
	ids := []string{}
	for _, h := range v.Hits {
		ids = append(ids, h.ID)
	}
	slices.Sort(ids)
	return ids
}

type searchWorld struct {
	shop, old, milestone, task, design, wide, retired, oneOff string
}

// searchWorld fills alpha with every kind of searchable thing, and beta with
// the same words.
func (f *planFixture) searchWorld() searchWorld {
	f.t.Helper()
	var w searchWorld
	w.shop = f.initiative("alpha", "Zebra shop").ID
	w.old = f.initiative("alpha", "Zebra archive").ID
	w.milestone = f.createMilestone("alpha", w.shop, "Zebra cart").ID
	w.task = f.task(w.milestone, "Zebra checkout").ID
	w.design = f.newDocument(w.shop, "Zebra design", domain.DocDesign).ID
	w.wide = f.newDocument("", "Zebra notes", domain.DocNote).ID
	w.retired = f.newDocument("", "Zebra retired", domain.DocNote).ID
	f.documentAction(w.retired, "archive", "")
	f.archiveInitiativeKeeping(w.old)
	task, _, _ := f.hiddenOneOff()
	w.oneOff = task.ID
	title := "Zebra fix"
	if _, err := f.svc(f.alpha).UpdateTask(f.t.Context(), idOf(f.t, domain.KindTask, w.oneOff),
		service.TaskPatch{Title: &title}); err != nil {
		f.t.Fatal(err)
	}
	other := f.initiative("beta", "Zebra elsewhere").ID
	f.createMilestone("beta", other, "Zebra foreign")
	return w
}

func idOf(t *testing.T, kind domain.Kind, display string) int64 {
	t.Helper()
	id, err := domain.ParseID(kind, display)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func sorted(ids ...string) []string {
	slices.Sort(ids)
	return ids
}

// wantSearchResults checks the results and every filter over the search world,
// in either mode.
func (f *planFixture) wantSearchResults(w searchWorld, mode string) {
	t := f.t
	t.Helper()
	live := sorted(w.shop, w.milestone, w.task, w.design, w.wide, w.oneOff)
	all := sorted(w.shop, w.old, w.milestone, w.task, w.design, w.wide, w.retired, w.oneOff)
	for query, want := range map[string][]string{
		"":                                              live,
		"&include_archived=false":                       live,
		"&include_archived=true":                        all,
		"&kinds=task":                                   sorted(w.task, w.oneOff),
		"&kinds=Initiative&kinds=milestone":             sorted(w.shop, w.milestone),
		"&kinds=document":                               sorted(w.design, w.wide),
		"&initiative_id=" + w.shop:                      sorted(w.shop, w.milestone, w.task, w.design),
		"&initiative_id=" + bareID(w.shop):              sorted(w.shop, w.milestone, w.task, w.design),
		"&initiative_id=" + w.old:                       {},
		"&kinds=task&initiative_id=" + w.shop:           {w.task},
		"&include_archived=true&initiative_id=" + w.old: {w.old},
		"&limit=100":                                    live,
		"&limit=" + strconv.Itoa(int(^uint(0)>>1)):      live,
	} {
		got := f.search("?query=zebra" + query)
		if got.Mode != mode || got.Pending != 0 || len(got.Warnings) != 0 || !slices.Equal(hitIDs(got), want) {
			t.Errorf("%q: mode %s, pending %d, warnings %v, hits %v, want %v",
				query, got.Mode, got.Pending, got.Warnings, hitIDs(got), want)
		}
	}

	for _, h := range f.search("?query=zebra&include_archived=true").Hits {
		initiative := ""
		switch h.ID {
		case w.shop, w.milestone, w.task, w.design:
			initiative = w.shop
		case w.old:
			initiative = w.old
		}
		if h.InitiativeID != initiative || h.Title == "" || h.Snippet == "" || h.Kind == "" {
			t.Errorf("hit %+v, want initiative %q", h, initiative)
		}
	}

	full := f.search("?query=zebra")
	if got := f.search("?query=zebra&limit=2"); !reflect.DeepEqual(got.Hits, full.Hits[:2]) {
		t.Errorf("limit=2 gave %+v, want the best two of %+v", got.Hits, full.Hits)
	}
	if got := f.search("?query=" + url.QueryEscape("nothing-like-it !?")); mode == "keyword" && len(got.Hits) != 0 {
		t.Errorf("unmatched keywords gave %+v", got.Hits)
	}
}

func TestSearch(t *testing.T) {
	t.Parallel()
	f := newSearchFixture(t)
	w := f.searchWorld()
	f.index(f.alpha)
	f.index(f.beta)
	f.wantSearchResults(w, "vector")

	want, err := f.svc(f.alpha).Search(t.Context(), service.SearchInput{Query: "zebra"})
	if err != nil {
		t.Fatal(err)
	}
	if body := f.do(http.MethodGet, searchPath+"?query=zebra", "").Body.String(); body != asJSON(t, want) {
		t.Errorf("search = %s, the service says %s", body, asJSON(t, want))
	}

	f.newDocument("", "Zebra late", domain.DocNote)
	got := f.search("?query=zebra")
	if got.Pending == 0 || len(got.Warnings) != 1 {
		t.Errorf("with a new document: pending %d, warnings %v", got.Pending, got.Warnings)
	}
}

func TestSearchByKeyword(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	w := f.searchWorld()
	f.wantSearchResults(w, "keyword")

	want := service.IndexStatusView{Mode: "keyword", Failed: []service.IndexFailureView{}}
	if got := f.indexStatus(); !reflect.DeepEqual(got, want) {
		t.Errorf("index status = %+v, want %+v", got, want)
	}
}

func TestSearchDefaultLimit(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	cfg := defaultConfig(t)
	cfg.Search.Limit = 2
	f.server.services = appservice.NewFactory(f.store, cfg, nil)
	for _, title := range []string{"Zebra a", "Zebra b", "Zebra c"} {
		f.newDocument("", title, domain.DocNote)
	}
	if got := f.search("?query=zebra"); len(got.Hits) != 2 {
		t.Errorf("default limit gave %d hits, want 2", len(got.Hits))
	}
	if got := f.search("?query=zebra&limit=3"); len(got.Hits) != 3 {
		t.Errorf("limit=3 gave %d hits", len(got.Hits))
	}
}

func TestSearchValidation(t *testing.T) {
	t.Parallel()
	f := newSearchFixture(t)
	shop := f.initiative("alpha", "Shop").ID
	other := f.initiative("beta", "Elsewhere").ID
	_, hidden, _ := f.hiddenOneOff()
	calls := f.embedder.Calls()

	for name, tt := range map[string]struct {
		target, body string
		header       []string
		status       int
		code         string
	}{
		"no query":             {searchPath, "", nil, 400, codeInvalid},
		"empty query":          {searchPath + "?query=", "", nil, 400, codeInvalid},
		"blank query":          {searchPath + "?query=+%09", "", nil, 400, codeInvalid},
		"query twice":          {searchPath + "?query=a&query=b", "", nil, 400, codeInvalid},
		"unknown kind":         {searchPath + "?query=a&kinds=epic", "", nil, 400, codeInvalid},
		"unsearchable kind":    {searchPath + "?query=a&kinds=note", "", nil, 400, codeInvalid},
		"empty kind":           {searchPath + "?query=a&kinds=", "", nil, 400, codeInvalid},
		"one bad kind":         {searchPath + "?query=a&kinds=task&kinds=x", "", nil, 400, codeInvalid},
		"zero limit":           {searchPath + "?query=a&limit=0", "", nil, 400, codeInvalid},
		"negative limit":       {searchPath + "?query=a&limit=-1", "", nil, 400, codeInvalid},
		"limit not a number":   {searchPath + "?query=a&limit=ten", "", nil, 400, codeInvalid},
		"empty limit":          {searchPath + "?query=a&limit=", "", nil, 400, codeInvalid},
		"limit out of range":   {searchPath + "?query=a&limit=99999999999999999999", "", nil, 400, codeInvalid},
		"limit twice":          {searchPath + "?query=a&limit=1&limit=2", "", nil, 400, codeInvalid},
		"bad archived":         {searchPath + "?query=a&include_archived=yes", "", nil, 400, codeInvalid},
		"wrong prefix":         {searchPath + "?query=a&initiative_id=M-1", "", nil, 400, codeInvalid},
		"empty initiative":     {searchPath + "?query=a&initiative_id=", "", nil, 400, codeInvalid},
		"unknown initiative":   {searchPath + "?query=a&initiative_id=I-999", "", nil, 404, codeNotFound},
		"another's initiative": {searchPath + "?query=a&initiative_id=" + other, "", nil, 404, codeNotFound},
		"hidden initiative":    {searchPath + "?query=a&initiative_id=" + hidden, "", nil, 404, codeNotFound},
		"paging":               {searchPath + "?query=a&cursor=x", "", nil, 400, codeInvalid},
		"body":                 {searchPath + "?query=a&initiative_id=" + shop, `{}`, nil, 400, codeInvalid},
		"If-Match":             {searchPath + "?query=a", "", []string{"If-Match", "*"}, 400, codeInvalid},
		"index parameter":      {indexPath + "?include_archived=true", "", nil, 400, codeInvalid},
		"index body":           {indexPath, `{}`, nil, 400, codeInvalid},
		"index If-Match":       {indexPath, "", []string{"If-Match", "*"}, 400, codeInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			wantError(t, f.do(http.MethodGet, tt.target, tt.body, tt.header...), tt.status, tt.code)
		})
	}
	if got := f.embedder.Calls(); got != calls {
		t.Errorf("refused requests called the embedder %d times", got-calls)
	}
	for _, target := range []string{searchPath + "?query=a", indexPath} {
		wantError(t, f.do(http.MethodPost, target, ""), http.StatusMethodNotAllowed, codeMethodNotAllowed)
	}
	// There is no reindex route.
	wantError(t, f.do(http.MethodPost, indexPath+"/reindex", ""), http.StatusNotFound, codeNotFound)
}

func TestSearchAccess(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	f.initiative("alpha", "Zebra")
	for _, target := range []string{searchPath + "?query=zebra", indexPath} {
		if w := f.send(f.readerSecret, http.MethodGet, target, ""); w.Code != http.StatusOK {
			t.Errorf("GET %s with a read grant: %d %s", target, w.Code, w.Body)
		}
	}
	for _, target := range []string{"/v1/projects/beta/search?query=zebra", "/v1/projects/beta/index"} {
		wantError(t, f.send(f.readerSecret, http.MethodGet, target, ""), http.StatusNotFound, codeNotFound)
	}
}

func TestSearchWithTheEmbedderFailing(t *testing.T) {
	t.Parallel()
	f := newSearchFixture(t)
	f.initiative("alpha", "Zebra")
	wantError(t, f.do(http.MethodGet, searchPath+"?query=zebra", ""), http.StatusServiceUnavailable, codeUnavailable)

	f.index(f.alpha)
	for _, cause := range []error{embed.ErrUnavailable, errors.New("broken pipe")} {
		f.embedder.FailWith(cause)
		wantError(t, f.do(http.MethodGet, searchPath+"?query=zebra", ""), http.StatusServiceUnavailable, codeUnavailable)
	}
}

func TestSearchWithOllamaUnreachable(t *testing.T) {
	t.Parallel()
	var down atomic.Bool
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		body, err := io.ReadAll(r.Body)
		var in struct{ Input []string }
		if err == nil {
			err = json.Unmarshal(body, &in)
		}
		if err != nil {
			t.Error(err)
		}
		vectors := make([][]float32, len(in.Input))
		for i := range vectors {
			vectors[i] = []float32{1, 0}
		}
		if err := json.NewEncoder(w).Encode(map[string]any{"embeddings": vectors}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(ollama.Close)
	loaded, err := config.Load(config.Sources{Environ: []string{
		"RALPH_EMBEDDINGS__PROVIDER=ollama", "RALPH_EMBEDDINGS__OLLAMA__BASE_URL=" + ollama.URL,
	}})
	if err != nil {
		t.Fatal(err)
	}
	f := newPlanFixture(t)
	f.server.services = appservice.NewFactory(f.store, loaded.Config, nil)
	f.initiative("alpha", "Zebra")
	if _, err := f.svc(f.alpha).Reindex(t.Context(), false, nil); err != nil {
		t.Fatal(err)
	}
	if got := f.search("?query=zebra"); got.Mode != "vector" || len(got.Hits) != 1 {
		t.Fatalf("with the embedder up: %+v", got)
	}

	down.Store(true)
	wantError(t, f.do(http.MethodGet, searchPath+"?query=zebra", ""), http.StatusServiceUnavailable, codeUnavailable)
	ollama.Close()
	wantError(t, f.do(http.MethodGet, searchPath+"?query=zebra", ""), http.StatusServiceUnavailable, codeUnavailable)
}

func TestIndexStatus(t *testing.T) {
	t.Parallel()
	f := newSearchFixture(t)
	model := f.embedder.Model()
	empty := service.IndexStatusView{Mode: "vector", Model: model, Failed: []service.IndexFailureView{}}
	if got := f.indexStatus(); !reflect.DeepEqual(got, empty) {
		t.Errorf("an empty project: %+v, want %+v", got, empty)
	}

	shop := f.initiative("alpha", "Shop").ID
	doc := f.newDocument("", "Notes", domain.DocNote).ID
	f.initiative("beta", "Elsewhere")
	got := f.indexStatus()
	if got.Queued != 2 || got.Pending < 2 || len(got.Failed) != 0 {
		t.Errorf("before indexing: %+v", got)
	}

	f.embedder.FailWith(errors.New("no route to the model"))
	f.processQueue(f.alpha, processor.PassOptions{})
	f.processQueue(f.beta, processor.PassOptions{})
	got = f.indexStatus()
	if got.Queued != 2 || got.Pending < 2 || len(got.Failed) != 2 {
		t.Fatalf("after a failed pass: %+v", got)
	}
	for i, want := range []struct{ id, kind string }{{doc, "document"}, {shop, "initiative"}} {
		it := got.Failed[i]
		if it.ID != want.id || it.Kind != want.kind || it.Attempts != 1 || it.LastError != "no route to the model" ||
			it.QueuedAt == "" || it.NextAttemptAt == "" {
			t.Errorf("failure %d = %+v, want %s", i, it, want.id)
		}
	}

	f.embedder.FailWith(nil)
	f.processQueue(f.alpha, processor.PassOptions{RetryNow: true})
	if got := f.indexStatus(); !reflect.DeepEqual(got, empty) {
		t.Errorf("after indexing: %+v, want %+v", got, empty)
	}
}

func TestIndexStatusListsTheNewestFailures(t *testing.T) {
	t.Parallel()
	f := newSearchFixture(t)
	const made = 101
	var newest string
	for i := range made {
		newest = f.document("", "Note "+strconv.Itoa(i), domain.DocNote).ID
	}
	f.embedder.FailWith(embed.ErrUnavailable)
	f.processQueue(f.alpha, processor.PassOptions{})

	got := f.indexStatus()
	if got.Queued != made || len(got.Failed) != 100 || got.Failed[0].ID != newest {
		t.Errorf("queued %d, %d failures, newest %s; want %d, 100, %s",
			got.Queued, len(got.Failed), got.Failed[0].ID, made, newest)
	}
}
