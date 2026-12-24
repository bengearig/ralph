package search

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/embed/fake"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

type searchEnv struct {
	t         *testing.T
	st        store.Store
	projectID int64
	fake      *fake.Embedder
	ix        *Index
	n         int
}

func newSearchEnv(t *testing.T, chunker Chunker) *searchEnv {
	t.Helper()
	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "ralph.db"), sqlite.WithoutSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	implicit, err := store.EnsureImplicitProject(t.Context(), st, "Project")
	if err != nil {
		t.Fatal(err)
	}
	e := fake.New()
	return &searchEnv{
		t: t, st: st, projectID: implicit.Project.ID, fake: e,
		ix: &Index{Embedder: e, Chunker: chunker, Timeout: time.Minute},
	}
}

func (e *searchEnv) initiative(title string) domain.Initiative {
	e.t.Helper()
	e.n++
	i := domain.Initiative{ProjectID: e.projectID, Slug: "init-" + string(rune('a'+e.n)), Title: title}
	if err := e.st.CreateInitiative(e.t.Context(), &i); err != nil {
		e.t.Fatal(err)
	}
	return i
}

// doc creates a document and chunks it; it embeds the chunks when embed is set.
func (e *searchEnv) doc(initiative *domain.Initiative, title, body string, embedIt bool) store.Owner {
	e.t.Helper()
	e.n++
	d := domain.Document{ProjectID: e.projectID, Kind: domain.DocNote, Slug: "doc-" + string(rune('a'+e.n)), Title: title, Body: body}
	var iid int64
	if initiative != nil {
		d.InitiativeID = &initiative.ID
		iid = initiative.ID
	}
	if err := e.st.CreateDocument(e.t.Context(), &d); err != nil {
		e.t.Fatal(err)
	}
	owner := store.Owner{Kind: domain.KindDocument, ID: d.ID}
	e.index(Item{Owner: owner, InitiativeID: iid, Title: title, Body: body}, embedIt)
	return owner
}

func (e *searchEnv) index(it Item, embedIt bool) {
	e.t.Helper()
	if _, err := e.ix.Chunk(e.t.Context(), e.st, it); err != nil {
		e.t.Fatal(err)
	}
	if embedIt {
		if _, err := e.ix.EmbedOwner(e.t.Context(), e.st, it.Owner); err != nil {
			e.t.Fatal(err)
		}
	}
}

func (e *searchEnv) search(q Query) (Result, error) {
	e.t.Helper()
	return e.ix.Search(e.t.Context(), e.st, e.projectID, q)
}

func (e *searchEnv) mustSearch(q Query) Result {
	e.t.Helper()
	res, err := e.search(q)
	if err != nil {
		e.t.Fatalf("Search(%q): %v", q.Text, err)
	}
	return res
}

func owners(res Result) []store.Owner {
	out := make([]store.Owner, len(res.Hits))
	for i, h := range res.Hits {
		out[i] = h.Owner
	}
	return out
}

func sameOwners(got, want []store.Owner) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestSearchVectorRanking(t *testing.T) {
	t.Parallel()
	e := newSearchEnv(t, Chunker{MaxChars: 600})
	sqlite := e.doc(nil, "Storage", "sqlite migrations run at startup", true)
	e.doc(nil, "Weather", "weather forecast for tomorrow", true)
	e.doc(nil, "Git", "git branches and merges", true)
	calls := e.fake.Calls()

	res := e.mustSearch(Query{Text: "migrations for sqlite"})
	if res.Mode != ModeVector {
		t.Errorf("Mode = %q, want %q", res.Mode, ModeVector)
	}
	if len(res.Hits) != 3 || res.Hits[0].Owner != sqlite {
		t.Fatalf("hits = %v, want the sqlite document first of 3", owners(res))
	}
	for i := 1; i < len(res.Hits); i++ {
		if res.Hits[i].Score > res.Hits[i-1].Score {
			t.Errorf("score %d = %v exceeds the previous %v", i, res.Hits[i].Score, res.Hits[i-1].Score)
		}
	}
	purposes := e.fake.Purposes()[calls:]
	if len(purposes) != 1 || purposes[0] != embed.Query {
		t.Errorf("embedder calls during search = %v, want one Query call", purposes)
	}
}

func TestSearchBestChunkPerOwner(t *testing.T) {
	t.Parallel()
	e := newSearchEnv(t, Chunker{MaxChars: 90, OverlapChars: 10})
	body := docSections("alpha", "zebra", "gamma")
	owner := e.doc(nil, "Doc", body, true)
	if cs, _ := e.st.OwnerChunks(t.Context(), owner); len(cs) < 3 {
		t.Fatalf("got %d chunks, want several", len(cs))
	}

	res := e.mustSearch(Query{Text: "zebra zebra zebra"})
	if len(res.Hits) != 1 || res.Hits[0].Owner != owner {
		t.Fatalf("hits = %v, want the document once", owners(res))
	}
	if !strings.Contains(res.Hits[0].Snippet, "zebra") || strings.Contains(res.Hits[0].Snippet, "gamma") {
		t.Errorf("snippet = %q, want the zebra chunk", res.Hits[0].Snippet)
	}

	long := newSearchEnv(t, Chunker{MaxChars: 1000})
	long.doc(nil, "Long", strings.Repeat("é", 500), true)
	res = long.mustSearch(Query{Text: "Long"})
	if len(res.Hits) != 1 {
		t.Fatalf("hits = %d, want 1", len(res.Hits))
	}
	s := res.Hits[0].Snippet
	if utf8.RuneCountInString(s) != 280 || !strings.HasSuffix(s, "…") {
		t.Errorf("snippet has %d runes, ends %q; want 280 ending in …", utf8.RuneCountInString(s), s[len(s)-3:])
	}
}

func TestSearchFilters(t *testing.T) {
	t.Parallel()
	e := newSearchEnv(t, Chunker{MaxChars: 600})
	a := e.initiative("Alpha")
	b := e.initiative("Beta")
	docA := e.doc(&a, "Same", "shared words here", true)
	docB := e.doc(&b, "Same", "shared words here", true)
	wide := e.doc(nil, "Same", "shared words here", true)
	initOwner := store.Owner{Kind: domain.KindInitiative, ID: a.ID}
	e.index(Item{Owner: initOwner, InitiativeID: a.ID, Title: "Same", Body: "shared words here"}, true)

	q := Query{Text: "shared words here", Limit: 10}
	res := e.mustSearch(q)
	want := []store.Owner{docA, docB, wide, initOwner}
	if got := owners(res); !sameOwners(got, want) {
		t.Errorf("tie order = %v, want %v (kind, then ID)", got, want)
	}

	q.Kinds = []domain.Kind{domain.KindInitiative}
	if got := owners(e.mustSearch(q)); !sameOwners(got, []store.Owner{initOwner}) {
		t.Errorf("Kinds filter = %v", got)
	}
	q.Kinds = nil
	q.InitiativeID = b.ID
	if got := owners(e.mustSearch(q)); !sameOwners(got, []store.Owner{docB}) {
		t.Errorf("InitiativeID filter = %v", got)
	}
	q.InitiativeID = 0
	q.Limit = 2
	if got := owners(e.mustSearch(q)); !sameOwners(got, want[:2]) {
		t.Errorf("Limit filter = %v", got)
	}

	if err := e.st.SetInitiativeArchived(t.Context(), a.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetDocumentArchived(t.Context(), wide.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	q.Limit = 10
	if got := owners(e.mustSearch(q)); !sameOwners(got, []store.Owner{docB}) {
		t.Errorf("archived content shown: %v, want only %v", got, docB)
	}
	q.IncludeArchived = true
	if got := owners(e.mustSearch(q)); !sameOwners(got, want) {
		t.Errorf("IncludeArchived = %v, want %v", got, want)
	}
}

func TestSearchFailsWhenEmbedderDown(t *testing.T) {
	t.Parallel()
	e := newSearchEnv(t, Chunker{MaxChars: 600})
	e.doc(nil, "Storage", "sqlite migrations", true)
	e.fake.FailWith(embed.ErrUnavailable)

	res, err := e.search(Query{Text: "sqlite migrations"})
	if !errors.Is(err, embed.ErrUnavailable) {
		t.Fatalf("err = %v, want embed.ErrUnavailable", err)
	}
	if len(res.Hits) != 0 {
		t.Errorf("hits = %v, want none: there is no keyword fallback", owners(res))
	}
}

func TestSearchWrapsEveryEmbedderFailure(t *testing.T) {
	t.Parallel()
	e := newSearchEnv(t, Chunker{MaxChars: 600})
	e.doc(nil, "Storage", "sqlite migrations", true)
	cause := errors.New("connection reset")
	e.fake.FailWith(cause)

	_, err := e.search(Query{Text: "sqlite"})
	if !errors.Is(err, embed.ErrUnavailable) || !errors.Is(err, cause) {
		t.Errorf("err = %v, want embed.ErrUnavailable and the cause", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	ix := &Index{Embedder: cancelingEmbedder{e.fake, cancel}, Chunker: e.ix.Chunker}
	_, err = ix.Search(ctx, e.st, e.projectID, Query{Text: "sqlite"})
	if !errors.Is(err, cause) || errors.Is(err, embed.ErrUnavailable) {
		t.Errorf("a canceled caller: err = %v, want only the cause", err)
	}
}

// cancelingEmbedder cancels the caller's context while it embeds.
type cancelingEmbedder struct {
	embed.Embedder
	cancel context.CancelFunc
}

func (c cancelingEmbedder) Embed(ctx context.Context, p embed.Purpose, texts []string) ([][]float32, error) {
	c.cancel()
	return c.Embedder.Embed(ctx, p, texts)
}

func TestSearchNotIndexed(t *testing.T) {
	t.Parallel()
	e := newSearchEnv(t, Chunker{MaxChars: 600})
	res, err := e.search(Query{Text: "anything"})
	if err != nil || res.Mode != ModeVector || len(res.Hits) != 0 {
		t.Errorf("empty project = %+v, %v; want an empty vector result", res, err)
	}
	if e.fake.Calls() != 0 {
		t.Errorf("embedder called %d times for an empty project", e.fake.Calls())
	}

	e.doc(nil, "Storage", "sqlite migrations", false)
	_, err = e.search(Query{Text: "sqlite"})
	if !errors.Is(err, ErrNotIndexed) {
		t.Fatalf("err = %v, want ErrNotIndexed", err)
	}
	if !strings.Contains(err.Error(), "index") {
		t.Errorf("err = %q, want it to say to run index", err)
	}
}

func TestSearchPendingAndWarning(t *testing.T) {
	t.Parallel()
	e := newSearchEnv(t, Chunker{MaxChars: 600})
	ready := e.doc(nil, "Storage", "sqlite migrations", true)

	res := e.mustSearch(Query{Text: "sqlite"})
	if res.Pending != 0 || len(res.Warnings) != 0 {
		t.Errorf("Pending = %d, Warnings = %v; want none", res.Pending, res.Warnings)
	}

	e.doc(nil, "Draft", "sqlite drafts", false)
	e.doc(nil, "Draft two", "sqlite more drafts", false)
	res = e.mustSearch(Query{Text: "sqlite"})
	if !sameOwners(owners(res), []store.Owner{ready}) {
		t.Errorf("hits = %v, want only the embedded document", owners(res))
	}
	if res.Pending != 2 {
		t.Errorf("Pending = %d, want 2", res.Pending)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "2 chunk(s) are not embedded yet") || !strings.Contains(res.Warnings[0], " index") {
		t.Errorf("Warnings = %q", res.Warnings)
	}
}

func TestModelSwitchNeedsReindexing(t *testing.T) {
	t.Parallel()
	for name, dims := range map[string]int{"same length": 64, "shorter vectors": 16, "longer vectors": 128} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newSearchEnv(t, Chunker{MaxChars: 600})
			best := e.doc(nil, "Storage", "sqlite migrations", true)
			other := e.doc(nil, "Weather", "weather forecast", true)
			third := e.doc(nil, "Git", "git branches", true)
			all := []store.Owner{best, other, third}
			q := Query{Text: "sqlite migrations"}

			next := fake.New()
			next.Name, next.Dims = "fake/next", dims
			e.ix.Embedder = next
			if _, err := e.search(q); !errors.Is(err, ErrNotIndexed) || !strings.Contains(err.Error(), `"fake/next"`) {
				t.Fatalf("after the switch: err = %v, want ErrNotIndexed naming the new model", err)
			}
			if next.Calls() != 0 {
				t.Errorf("embedder called %d times with nothing to compare", next.Calls())
			}

			if _, err := e.ix.EmbedOwner(t.Context(), e.st, other); err != nil {
				t.Fatal(err)
			}
			res := e.mustSearch(q)
			if got := owners(res); !sameOwners(got, []store.Owner{other}) {
				t.Errorf("partly re-indexed: hits = %v, want only %v of the new model", got, other)
			}
			if res.Pending != 2 || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "2 chunk(s) are not embedded yet") {
				t.Errorf("partly re-indexed: Pending = %d, Warnings = %q; want 2", res.Pending, res.Warnings)
			}

			if _, err := e.ix.Backfill(t.Context(), e.st, e.projectID, 0, nil); err != nil {
				t.Fatal(err)
			}
			res = e.mustSearch(q)
			if got := owners(res); len(got) != len(all) || got[0] != best {
				t.Errorf("after Backfill: hits = %v, want all of %v with %v first", got, all, best)
			}
			if res.Pending != 0 || len(res.Warnings) != 0 {
				t.Errorf("after Backfill: Pending = %d, Warnings = %q; want none", res.Pending, res.Warnings)
			}
			for _, o := range all {
				chunks, err := e.st.OwnerChunks(t.Context(), o)
				if err != nil {
					t.Fatal(err)
				}
				for _, c := range chunks {
					if c.Model != next.Name || len(c.Embedding) != dims {
						t.Errorf("%+v: model %q with %d dimensions, want %q with %d", o, c.Model, len(c.Embedding), next.Name, dims)
					}
				}
			}
		})
	}
}

func TestSearchKeywordWhenEmbeddingsOff(t *testing.T) {
	t.Parallel()
	e := newSearchEnv(t, Chunker{MaxChars: 600})
	e.ix.Embedder = nil
	one := e.doc(nil, "Runner", "the service is running", false)
	both := e.doc(nil, "Nightly", "running tests nightly", false)
	e.doc(nil, "Other", "nothing relevant", false)

	res := e.mustSearch(Query{Text: "run"})
	if res.Mode != ModeKeyword || res.Pending != 0 || len(res.Warnings) != 0 {
		t.Errorf("result = %+v, want keyword mode with nothing pending", res)
	}
	if got := owners(res); len(got) != 2 || !slices.Contains(got, one) || !slices.Contains(got, both) {
		t.Errorf("hits = %v, want %v and %v found by %q", got, one, both, "run")
	}

	res = e.mustSearch(Query{Text: "running nightly"})
	if got := owners(res); len(got) < 2 || got[0] != both {
		t.Errorf("hits = %v, want the two-word match %v first", got, both)
	}

	res = e.mustSearch(Query{Text: "?! ..."})
	if len(res.Hits) != 0 {
		t.Errorf("punctuation query hits = %v, want none", owners(res))
	}
	if e.fake.Calls() != 0 {
		t.Errorf("embedder called %d times, want 0", e.fake.Calls())
	}
}
