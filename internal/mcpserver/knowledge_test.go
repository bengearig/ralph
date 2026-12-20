package mcpserver

import (
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/embed/fake"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

type docsOut struct {
	Documents []service.DocumentView `json:"documents"`
}

func docIDs(v docsOut) []string {
	return ids(v.Documents, func(d service.DocumentView) string { return d.ID })
}

func newSearchService(t *testing.T, ix *search.Index) *service.Service {
	t.Helper()
	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "ralph.db"), sqlite.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	p, err := store.EnsureImplicitProject(t.Context(), st, "Project")
	if err != nil {
		t.Fatal(err)
	}
	svc, err := service.New(st, service.Options{ProjectID: p.Project.ID, Index: ix})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func newFakeIndex(f *fake.Embedder) *search.Index {
	return &search.Index{Embedder: f, Chunker: search.Chunker{MaxChars: 200, OverlapChars: 20}}
}

func createDoc(t *testing.T, cs *mcp.ClientSession, args map[string]any) service.DocumentView {
	t.Helper()
	return decodeTool[service.DocumentView](t, callTool(t, cs, "doc_create", args))
}

func TestKnowledgeToolsListed(t *testing.T) {
	t.Parallel()
	cs := connect(t, newTestService(t), "dev", Options{})
	tl, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]*mcp.Tool{}
	for _, tool := range tl.Tools {
		byName[tool.Name] = tool
	}
	readOnlyTools := []string{"doc_list", "doc_get", "search", "project_get"}
	writeTools := []string{"doc_create", "doc_update", "doc_archive", "doc_unarchive", "doc_promote", "doc_return"}
	destructiveTools := []string{"doc_delete"}
	banned := []*regexp.Regexp{regexp.MustCompile(`\bcards?\b`), regexp.MustCompile(`\bimport\b`)}

	for _, name := range slices.Concat(readOnlyTools, writeTools, destructiveTools) {
		tool, ok := byName[name]
		if !ok {
			t.Errorf("tools/list lacks %s", name)
			continue
		}
		if tool.Description == "" {
			t.Errorf("%s has no description", name)
		}
		for _, re := range banned {
			if re.MatchString(tool.Description) {
				t.Errorf("%s description matches %s: %q", name, re, tool.Description)
			}
		}
		a := tool.Annotations
		if a == nil {
			t.Errorf("%s has no annotations", name)
			continue
		}
		switch {
		case slices.Contains(readOnlyTools, name):
			if !a.ReadOnlyHint {
				t.Errorf("%s is not read-only", name)
			}
		case slices.Contains(destructiveTools, name):
			if a.ReadOnlyHint || a.DestructiveHint == nil || !*a.DestructiveHint {
				t.Errorf("%s is not destructive", name)
			}
		default:
			if a.ReadOnlyHint || (a.DestructiveHint != nil && *a.DestructiveHint) {
				t.Errorf("%s should be a non-destructive write", name)
			}
		}
	}
	if tool := byName["search"]; tool != nil {
		for _, w := range []string{"unavailable", "keyword"} {
			if !strings.Contains(tool.Description, w) {
				t.Errorf("search description lacks %q: %q", w, tool.Description)
			}
		}
	}
	if tool := byName["project_get"]; tool != nil && !strings.Contains(tool.Description, "CLI") {
		t.Errorf("project_get description does not say repositories change through the CLI: %q", tool.Description)
	}
}

func TestDocumentToolsLifecycle(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	if _, err := svc.CreateInitiative(t.Context(), service.InitiativeInput{Title: "Alpha"}); err != nil {
		t.Fatal(err)
	}
	cs := connect(t, svc, "dev", Options{})

	proj := createDoc(t, cs, map[string]any{"kind": "architecture", "title": "Overall", "body": "project body"})
	if proj.ID != "D-1" || proj.InitiativeID != "" || proj.Kind != "architecture" || proj.Slug == "" {
		t.Fatalf("project doc = %+v", proj)
	}
	scoped := createDoc(t, cs, map[string]any{"kind": "design", "title": "Scoped", "body": "scoped body", "initiative_id": "I-1", "slug": "shared"})
	if scoped.ID != "D-2" || scoped.InitiativeID != "I-1" || scoped.Slug != "shared" {
		t.Fatalf("scoped doc = %+v", scoped)
	}
	clash := createDoc(t, cs, map[string]any{"kind": "note", "title": "Clash", "slug": "shared"})

	list := func(args map[string]any) []string {
		return docIDs(decodeTool[docsOut](t, callTool(t, cs, "doc_list", args)))
	}
	if got := list(nil); !slices.Equal(got, []string{"D-1", "D-2", "D-3"}) {
		t.Errorf("list = %v", got)
	}
	if got := list(map[string]any{"initiative_id": "I-1"}); !slices.Equal(got, []string{"D-2"}) {
		t.Errorf("list initiative = %v", got)
	}
	if got := list(map[string]any{"project_only": true}); !slices.Equal(got, []string{"D-1", "D-3"}) {
		t.Errorf("list project_only = %v", got)
	}
	if got := list(map[string]any{"kind": "design"}); !slices.Equal(got, []string{"D-2"}) {
		t.Errorf("list kind = %v", got)
	}
	for _, d := range decodeTool[docsOut](t, callTool(t, cs, "doc_list", nil)).Documents {
		if d.Body != "" {
			t.Errorf("list returned a body for %s", d.ID)
		}
	}
	if got := decodeTool[service.DocumentView](t, callTool(t, cs, "doc_get", map[string]any{"id": "D-1"})); got.Body != "project body" {
		t.Errorf("get body = %q", got.Body)
	}

	upd := func(args map[string]any) service.DocumentView {
		args["id"] = "D-1"
		return decodeTool[service.DocumentView](t, callTool(t, cs, "doc_update", args))
	}
	if v := upd(map[string]any{"title": "Renamed"}); v.Title != "Renamed" || v.Kind != "architecture" || v.Body != "project body" {
		t.Errorf("title update = %+v", v)
	}
	if v := upd(map[string]any{"body": "new body"}); v.Body != "new body" || v.Title != "Renamed" {
		t.Errorf("body update = %+v", v)
	}
	if v := upd(map[string]any{"kind": "reference"}); v.Kind != "reference" || v.Body != "new body" {
		t.Errorf("kind update = %+v", v)
	}

	if v := decodeTool[service.DocumentView](t, callTool(t, cs, "doc_archive", map[string]any{"id": "D-3"})); !v.Archived {
		t.Errorf("archive = %+v", v)
	}
	if got := list(nil); !slices.Equal(got, []string{"D-1", "D-2"}) {
		t.Errorf("list after archive = %v", got)
	}
	if got := list(map[string]any{"include_archived": true}); !slices.Equal(got, []string{"D-1", "D-2", "D-3"}) {
		t.Errorf("list include_archived = %v", got)
	}
	if v := decodeTool[service.DocumentView](t, callTool(t, cs, "doc_unarchive", map[string]any{"id": "D-3"})); v.Archived {
		t.Errorf("unarchive = %+v", v)
	}

	text := wantToolError(t, cs, "doc_promote", map[string]any{"id": "D-2"}, "D-"+"3", "retry with a new slug")
	if !strings.Contains(text, clash.ID) {
		t.Errorf("clash error %q does not name %s", text, clash.ID)
	}
	promoted := decodeTool[service.DocumentView](t, callTool(t, cs, "doc_promote", map[string]any{"id": "D-2", "slug": "scoped-wide"}))
	if promoted.InitiativeID != "" || promoted.OriginInitiativeID != "I-1" || promoted.Slug != "scoped-wide" {
		t.Errorf("promote = %+v", promoted)
	}
	if got := list(map[string]any{"project_only": true}); !slices.Contains(got, "D-2") {
		t.Errorf("promoted doc not project-wide: %v", got)
	}

	createDoc(t, cs, map[string]any{"kind": "note", "title": "Occupant", "initiative_id": "I-1", "slug": "scoped-wide"})
	wantToolError(t, cs, "doc_return", map[string]any{"id": "D-2"}, "D-4", "retry with a new slug")
	returned := decodeTool[service.DocumentView](t, callTool(t, cs, "doc_return", map[string]any{"id": "D-2", "slug": "back-home"}))
	if returned.InitiativeID != "I-1" || returned.OriginInitiativeID != "" || returned.Slug != "back-home" {
		t.Errorf("return = %+v", returned)
	}

	del := decodeTool[service.DeleteView](t, callTool(t, cs, "doc_delete", map[string]any{"id": "D-3"}))
	if !strings.Contains(del.ID, "D-3") {
		t.Errorf("delete = %+v", del)
	}
	if got := list(map[string]any{"include_archived": true}); slices.Contains(got, "D-3") {
		t.Errorf("deleted doc still listed: %v", got)
	}
	wantToolError(t, cs, "doc_get", map[string]any{"id": "D-3"}, "find valid IDs")
}

func TestDocumentToolErrors(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	if _, err := svc.CreateInitiative(t.Context(), service.InitiativeInput{Title: "Alpha"}); err != nil {
		t.Fatal(err)
	}
	cs := connect(t, svc, "dev", Options{})
	createDoc(t, cs, map[string]any{"kind": "note", "title": "One"})

	wantToolError(t, cs, "doc_create", map[string]any{"kind": "bogus", "title": "x"}, "bogus")
	wantToolError(t, cs, "doc_create", map[string]any{"kind": "note", "title": "  "}, "title")
	wantToolError(t, cs, "doc_create", map[string]any{"kind": "note", "title": "x", "initiative_id": "I-99"}, "find valid IDs")
	wantToolError(t, cs, "doc_create", map[string]any{"kind": "note", "title": "x", "initiative_id": "M-1"}, `"M-1" is not a initiative ID`)
	wantToolError(t, cs, "doc_update", map[string]any{"id": "D-1", "kind": "bogus"}, "bogus")
	wantToolError(t, cs, "doc_list", map[string]any{"kind": "bogus"}, "bogus")
	wantToolError(t, cs, "doc_list", map[string]any{"initiative_id": "I-99"}, "find valid IDs")

	callTool(t, cs, "doc_archive", map[string]any{"id": "D-1"})
	wantToolError(t, cs, "doc_update", map[string]any{"id": "D-1", "title": "y"}, "archived", "unarchive it first")

	wantToolError(t, cs, "doc_get", map[string]any{"id": "T-1"}, `"T-1" is not a document ID`)
	wantToolError(t, cs, "doc_update", map[string]any{"id": "I-1", "title": "y"}, `"I-1" is not a document ID`)
	wantToolError(t, cs, "doc_archive", map[string]any{"id": "M-1"}, `"M-1" is not a document ID`)
	wantToolError(t, cs, "doc_unarchive", map[string]any{"id": "N-1"}, `"N-1" is not a document ID`)
	wantToolError(t, cs, "doc_promote", map[string]any{"id": "T-1"}, `"T-1" is not a document ID`)
	wantToolError(t, cs, "doc_return", map[string]any{"id": "I-1"}, `"I-1" is not a document ID`)
	wantToolError(t, cs, "doc_delete", map[string]any{"id": "M-1"}, `"M-1" is not a document ID`)
	wantToolError(t, cs, "doc_get", map[string]any{"id": "D-99"}, "find valid IDs")
}

func TestSearchTool(t *testing.T) {
	t.Parallel()
	svc := newSearchService(t, newFakeIndex(fake.New()))
	if _, err := svc.CreateInitiative(t.Context(), service.InitiativeInput{Title: "Alpha"}); err != nil {
		t.Fatal(err)
	}
	cs := connect(t, svc, "dev", Options{})
	createDoc(t, cs, map[string]any{"kind": "reference", "title": "Zebra migration", "body": "zebra stripes migrate south"})
	createDoc(t, cs, map[string]any{"kind": "design", "title": "Quasar engine", "body": "quasar photon engine", "initiative_id": "I-1"})
	createDoc(t, cs, map[string]any{"kind": "note", "title": "Archived walrus", "body": "walrus tusks arctic"})
	callTool(t, cs, "doc_archive", map[string]any{"id": "D-3"})
	if _, err := svc.Reindex(t.Context(), false, nil); err != nil {
		t.Fatal(err)
	}

	run := func(args map[string]any) service.SearchView {
		return decodeTool[service.SearchView](t, callTool(t, cs, "search", args))
	}
	got := run(map[string]any{"query": "zebra stripes migrate"})
	if got.Mode != "vector" || got.Pending != 0 || len(got.Hits) == 0 || got.Hits[0].ID != "D-1" || got.Hits[0].Kind != "document" {
		t.Fatalf("search = %+v", got)
	}

	scoped := run(map[string]any{"query": "engine", "initiative_id": "I-1", "kinds": []string{"document"}})
	if len(scoped.Hits) != 1 || scoped.Hits[0].ID != "D-2" {
		t.Errorf("initiative filter hits = %+v", scoped.Hits)
	}
	if k := run(map[string]any{"query": "zebra", "kinds": []string{"task"}}); len(k.Hits) != 0 {
		t.Errorf("kinds=task hits = %+v", k.Hits)
	}
	if k := run(map[string]any{"query": "zebra", "kinds": []string{"document"}}); len(k.Hits) == 0 || k.Hits[0].ID != "D-1" {
		t.Errorf("kinds=document hits = %+v", k.Hits)
	}
	if l := run(map[string]any{"query": "zebra quasar", "limit": 1}); len(l.Hits) != 1 {
		t.Errorf("limit hits = %+v", l.Hits)
	}
	hasWalrus := func(v service.SearchView) bool {
		return slices.ContainsFunc(v.Hits, func(h service.HitView) bool { return h.ID == "D-3" })
	}
	if hasWalrus(run(map[string]any{"query": "walrus tusks"})) {
		t.Error("archived document found without include_archived")
	}
	if !hasWalrus(run(map[string]any{"query": "walrus tusks", "include_archived": true})) {
		t.Error("archived document missing with include_archived")
	}

	wantToolError(t, cs, "search", map[string]any{"query": "   "}, "query")
	wantToolError(t, cs, "search", map[string]any{"query": "x", "kinds": []string{"bogus"}}, "bogus")
	wantToolError(t, cs, "search", map[string]any{"query": "x", "initiative_id": "I-99"}, "find valid IDs")
}

func TestSearchToolFailures(t *testing.T) {
	t.Parallel()
	guidance := "tell the user; they can start the embedding provider or run the " + names.Binary + " index command"

	t.Run("unavailable", func(t *testing.T) {
		t.Parallel()
		f := fake.New()
		svc := newSearchService(t, newFakeIndex(f))
		cs := connect(t, svc, "dev", Options{})
		createDoc(t, cs, map[string]any{"kind": "note", "title": "Zebra", "body": "zebra stripes"})
		if _, err := svc.Reindex(t.Context(), false, nil); err != nil {
			t.Fatal(err)
		}
		f.FailWith(embed.ErrUnavailable)
		wantToolError(t, cs, "search", map[string]any{"query": "zebra"}, embed.ErrUnavailable.Error(), guidance)
	})

	t.Run("not indexed", func(t *testing.T) {
		t.Parallel()
		f := fake.New()
		f.FailWith(errors.New("boom"))
		cs := connect(t, newSearchService(t, newFakeIndex(f)), "dev", Options{})
		createDoc(t, cs, map[string]any{"kind": "note", "title": "Zebra", "body": "zebra stripes"})
		f.FailWith(nil)
		wantToolError(t, cs, "search", map[string]any{"query": "zebra"}, search.ErrNotIndexed.Error(), guidance)
	})

	t.Run("keyword", func(t *testing.T) {
		t.Parallel()
		ix := &search.Index{Chunker: search.Chunker{MaxChars: 200, OverlapChars: 20}}
		cs := connect(t, newSearchService(t, ix), "dev", Options{})
		createDoc(t, cs, map[string]any{"kind": "note", "title": "Zebra", "body": "zebra stripes"})
		got := decodeTool[service.SearchView](t, callTool(t, cs, "search", map[string]any{"query": "zebra"}))
		if got.Mode != "keyword" || len(got.Hits) == 0 || got.Hits[0].ID != "D-1" {
			t.Errorf("search = %+v", got)
		}
	})

	t.Run("no index", func(t *testing.T) {
		t.Parallel()
		cs := connect(t, newTestService(t), "dev", Options{})
		wantToolError(t, cs, "search", map[string]any{"query": "zebra"}, "search index is not configured")
	})
}

func TestProjectGet(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	cs := connect(t, svc, "dev", Options{})

	got := decodeTool[service.ProjectView](t, callTool(t, cs, "project_get", nil))
	if got.Name != "Project" || got.Slug == "" || len(got.Repositories) != 1 {
		t.Fatalf("project = %+v", got)
	}
	if r := got.Repositories[0]; !r.Primary || r.BaseBranch != "main" {
		t.Errorf("repository = %+v", r)
	}

	if _, err := svc.AddRepository(t.Context(), service.RepositoryInput{Name: "second", RemoteURL: "https://example.com/second.git", BaseBranch: "develop"}); err != nil {
		t.Fatal(err)
	}
	got = decodeTool[service.ProjectView](t, callTool(t, cs, "project_get", map[string]any{}))
	if len(got.Repositories) != 2 || !got.Repositories[0].Primary || got.Repositories[1].Primary || got.Repositories[1].Name != "second" {
		t.Errorf("repositories = %+v", got.Repositories)
	}
}
