package mcpserver

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/importer"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

type importQueueResult struct {
	Queued   []service.ImportOutcome `json:"queued"`
	Imported []service.AsNewOutcome  `json:"imported"`
	Skipped  []importer.Skipped      `json:"skipped"`
	Warnings []string                `json:"warnings"`
}

type importListResult struct {
	Imports []service.ImportView `json:"imports"`
}

// dirLister lists every file under the directory, so no test depends on git.
type dirLister struct{}

func (dirLister) List(ctx context.Context, root, dir string) ([]string, error) {
	return importer.WalkLister{}.List(ctx, root, dir)
}

func writeFixture(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// newImportClient starts a server over a project directory holding docs/a.md, docs/b.txt and docs/bin.db.
func newImportClient(t *testing.T) (*mcp.ClientSession, *service.Service, string) {
	t.Helper()
	root := t.TempDir()
	writeFixture(t, root, "docs/a.md", "# Alpha\n\nalpha text\n")
	writeFixture(t, root, "docs/b.txt", "bravo text\n")
	writeFixture(t, root, "docs/bin.db", "bin\x00ary")
	svc := newTestService(t)
	cs := connect(t, svc, "dev", Options{ProjectRoot: root, ImportMaxFileBytes: 1024, Lister: dirLister{}})
	return cs, svc, root
}

func queuePaths(t *testing.T, cs *mcp.ClientSession, paths ...string) importQueueResult {
	t.Helper()
	return decodeTool[importQueueResult](t, callTool(t, cs, "import_queue", map[string]any{"paths": paths}))
}

func outcomes(o []service.ImportOutcome) []string {
	return ids(o, func(o service.ImportOutcome) string { return o.Path + ":" + o.Outcome })
}

func TestImportToolsListed(t *testing.T) {
	t.Parallel()
	cs := connect(t, newTestService(t), "dev", Options{})
	tl, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]*mcp.Tool{}
	cards := regexp.MustCompile(`\bcards?\b`)
	for _, tool := range tl.Tools {
		byName[tool.Name] = tool
		if cards.MatchString(tool.Description) {
			t.Errorf("%s description matches %s: %q", tool.Name, cards, tool.Description)
		}
	}
	readOnlyTools := []string{"import_list", "import_get"}
	writeTools := []string{"import_queue", "import_resolve", "task_import"}
	importTools := []string{"import_queue", "import_list", "import_get", "import_resolve"}

	for _, name := range slices.Concat(readOnlyTools, writeTools) {
		tool, ok := byName[name]
		if !ok {
			t.Errorf("tools/list lacks %s", name)
			continue
		}
		a := tool.Annotations
		if a == nil {
			t.Errorf("%s has no annotations", name)
			continue
		}
		if slices.Contains(readOnlyTools, name) {
			if !a.ReadOnlyHint {
				t.Errorf("%s is not read-only", name)
			}
		} else if a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint {
			t.Errorf("%s should be a non-destructive write", name)
		}
	}
	for _, name := range importTools {
		tool := byName[name]
		if tool == nil {
			continue
		}
		for _, want := range append([]string{"doc_create"}, importTools...) {
			if !strings.Contains(tool.Description, want) {
				t.Errorf("%s description lacks %q: %q", name, want, tool.Description)
			}
		}
	}
	if tool := byName["task_import"]; tool != nil {
		for _, want := range []string{"PROPOSED", "TODO", "BLOCKED", "DONE", "CANCELLED", "IN_PROGRESS", "acceptance criteria"} {
			if !strings.Contains(tool.Description, want) {
				t.Errorf("task_import description lacks %q: %q", want, tool.Description)
			}
		}
	}
}

func TestImportQueueListGet(t *testing.T) {
	t.Parallel()
	cs, _, root := newImportClient(t)

	q := queuePaths(t, cs, "docs")
	if got, want := outcomes(q.Queued), []string{"docs/a.md:new", "docs/b.txt:new"}; !slices.Equal(got, want) {
		t.Errorf("queued = %v, want %v", got, want)
	}
	if len(q.Skipped) != 1 || q.Skipped[0].Path != "docs/bin.db" || !strings.Contains(q.Skipped[0].Reason, "not text") {
		t.Errorf("skipped = %+v, want docs/bin.db as not text", q.Skipped)
	}
	if len(q.Imported) != 0 {
		t.Errorf("imported = %+v, want none", q.Imported)
	}

	l := decodeTool[importListResult](t, callTool(t, cs, "import_list", map[string]any{"statuses": []string{"pending"}}))
	if len(l.Imports) != 2 || l.Imports[0].Path != "docs/a.md" || l.Imports[1].Path != "docs/b.txt" {
		t.Fatalf("import_list = %+v, want the two text files", l.Imports)
	}
	for _, im := range l.Imports {
		if im.Content != "" || im.Status != "pending" {
			t.Errorf("listed %+v, want pending without content", im)
		}
	}

	got := decodeTool[service.ImportView](t, callTool(t, cs, "import_get", map[string]any{"path": "docs/a.md"}))
	if got.Content != "# Alpha\n\nalpha text\n" || got.Links == nil || len(got.Links) != 0 {
		t.Errorf("import_get = %+v, want content and empty links", got)
	}
	raw := callTool(t, cs, "import_get", map[string]any{"path": "docs/a.md"})
	if m, ok := raw.StructuredContent.(map[string]any); !ok || m["links"] == nil {
		t.Errorf("links = %v, want an empty array, not null", raw.StructuredContent)
	}

	if got := outcomes(queuePaths(t, cs, "docs").Queued); !slices.Equal(got, []string{"docs/a.md:queued", "docs/b.txt:queued"}) {
		t.Errorf("requeued = %v, want queued", got)
	}

	callTool(t, cs, "import_resolve", map[string]any{"path": "docs/a.md", "status": "done"})
	if got := outcomes(queuePaths(t, cs, "docs/a.md").Queued); !slices.Equal(got, []string{"docs/a.md:unchanged"}) {
		t.Errorf("after done = %v, want unchanged", got)
	}
	writeFixture(t, root, "docs/a.md", "# Alpha\n\nedited\n")
	if got := outcomes(queuePaths(t, cs, "docs/a.md").Queued); !slices.Equal(got, []string{"docs/a.md:changed"}) {
		t.Errorf("after edit = %v, want changed", got)
	}

	abs := filepath.Join(root, "docs", "b.txt")
	if got := outcomes(queuePaths(t, cs, abs).Queued); !slices.Equal(got, []string{"docs/b.txt:queued"}) {
		t.Errorf("absolute path = %v, want queued", got)
	}
	wantToolError(t, cs, "import_list", map[string]any{"statuses": []string{"bogus"}})
	wantToolError(t, cs, "import_get", map[string]any{"path": "docs/none.md"})
}

func TestImportResolve(t *testing.T) {
	t.Parallel()
	cs, _, _ := newImportClient(t)
	queuePaths(t, cs, "docs")
	doc := createDoc(t, cs, map[string]any{"title": "Alpha", "kind": "reference", "body": "alpha"})

	got := decodeTool[service.ImportView](t, callTool(t, cs, "import_resolve", map[string]any{
		"path": "docs/a.md", "status": "done",
		"links": []map[string]any{{"document_id": doc.ID, "relation": "created"}},
	}))
	if got.Status != "done" || len(got.Links) != 1 || got.Links[0].Document != doc.ID || got.Links[0].Relation != "created" {
		t.Errorf("resolved = %+v, want done with a created link to %s", got, doc.ID)
	}

	wantToolError(t, cs, "import_resolve", map[string]any{"path": "docs/b.txt", "status": "skipped"}, "note")
	wantToolError(t, cs, "import_resolve", map[string]any{"path": "docs/b.txt", "status": "bogus"})
	wantToolError(t, cs, "import_resolve", map[string]any{"path": "docs/b.txt", "status": "done",
		"links": []map[string]any{{"document_id": doc.ID, "relation": "bogus"}}}, "relation")
	wantToolError(t, cs, "import_resolve", map[string]any{"path": "docs/b.txt", "status": "done",
		"links": []map[string]any{{"document_id": "nope", "relation": "created"}}})
	wantToolError(t, cs, "import_resolve", map[string]any{"path": "docs/a.md", "status": "done"}, "pending or deferred")

	def := decodeTool[service.ImportView](t, callTool(t, cs, "import_resolve", map[string]any{"path": "docs/b.txt", "status": "deferred", "note": "contradicts D-1"}))
	if def.Status != "deferred" || def.Note != "contradicts D-1" {
		t.Errorf("deferred = %+v", def)
	}
	again := decodeTool[service.ImportView](t, callTool(t, cs, "import_resolve", map[string]any{"path": "docs/b.txt", "status": "done"}))
	if again.Status != "done" {
		t.Errorf("re-resolved = %+v, want done", again)
	}
}

func TestImportQueueAsNew(t *testing.T) {
	t.Parallel()
	cs, svc, _ := newImportClient(t)
	if _, err := svc.CreateInitiative(t.Context(), service.InitiativeInput{Title: "Alpha"}); err != nil {
		t.Fatal(err)
	}

	res := decodeTool[importQueueResult](t, callTool(t, cs, "import_queue", map[string]any{"paths": []string{"docs/a.md"}, "as_new": true}))
	if len(res.Imported) != 1 || res.Imported[0].Outcome != service.AsNewCreated || res.Imported[0].Document == "" || len(res.Queued) != 0 {
		t.Fatalf("as_new = %+v, want one created document and no queued", res)
	}
	raw := callTool(t, cs, "import_queue", map[string]any{"paths": []string{"docs/b.txt"}, "as_new": true, "kind": "design", "initiative_id": "I-1"})
	scoped := decodeTool[importQueueResult](t, raw)
	if m := raw.StructuredContent.(map[string]any); m["queued"] != nil {
		t.Errorf("queued = %v, want it absent", m["queued"])
	}
	if len(scoped.Imported) != 1 || scoped.Imported[0].Document == "" {
		t.Fatalf("scoped = %+v", scoped)
	}

	d1 := decodeTool[service.DocumentView](t, callTool(t, cs, "doc_get", map[string]any{"id": res.Imported[0].Document}))
	if d1.Kind != "reference" || d1.InitiativeID != "" {
		t.Errorf("default document = %+v, want a project-wide reference", d1)
	}
	d2 := decodeTool[service.DocumentView](t, callTool(t, cs, "doc_get", map[string]any{"id": scoped.Imported[0].Document}))
	if d2.Kind != "design" || d2.InitiativeID != "I-1" {
		t.Errorf("scoped document = %+v, want a design of I-1", d2)
	}

	l := decodeTool[importListResult](t, callTool(t, cs, "import_list", nil))
	for _, im := range l.Imports {
		if im.Status != "done" {
			t.Errorf("%s is %s, want done", im.Path, im.Status)
		}
	}

	again := decodeTool[importQueueResult](t, callTool(t, cs, "import_queue", map[string]any{"paths": []string{"docs/a.md"}, "as_new": true}))
	if len(again.Imported) != 1 || again.Imported[0].Outcome != service.AsNewSkipped {
		t.Errorf("second run = %+v, want skipped", again.Imported)
	}

	wantToolError(t, cs, "import_queue", map[string]any{"paths": []string{"docs/a.md"}, "kind": "design"}, "as_new")
	wantToolError(t, cs, "import_queue", map[string]any{"paths": []string{"docs/a.md"}, "initiative_id": "I-1"}, "as_new")
	wantToolError(t, cs, "import_queue", map[string]any{"paths": []string{"docs/a.md"}, "again": true}, "as_new")
}

func TestImportQueueSkipsBadPaths(t *testing.T) {
	t.Parallel()
	cs, _, root := newImportClient(t)
	writeFixture(t, root, "only/bin.db", "x\x00y")

	res := queuePaths(t, cs, "missing.md", "../x", "only")
	reasons := map[string]string{}
	for _, s := range res.Skipped {
		reasons[s.Path] = s.Reason
	}
	for _, p := range []string{"missing.md", "../x"} {
		if reasons[p] == "" {
			t.Errorf("skipped = %+v, lacks %q as given", res.Skipped, p)
		}
	}
	if !strings.Contains(reasons["only/bin.db"], "not text") {
		t.Errorf("skipped = %+v, lacks only/bin.db as not text", res.Skipped)
	}

	raw := callTool(t, cs, "import_queue", map[string]any{"paths": []string{"docs/a.md"}})
	m := raw.StructuredContent.(map[string]any)
	for _, k := range []string{"skipped", "warnings"} {
		if arr, ok := m[k].([]any); !ok || len(arr) != 0 {
			t.Errorf("%s = %#v, want an empty array", k, m[k])
		}
	}
}

func TestTaskImportTool(t *testing.T) {
	t.Parallel()
	cs := seedMilestone(t, newTestService(t))
	for _, status := range []string{"PROPOSED", "TODO", "BLOCKED", "DONE", "CANCELLED"} {
		args := map[string]any{"milestone_id": "M-1", "title": "Task " + status, "status": status, "reason": "tracker says so"}
		if status == "TODO" {
			args["description"], args["acceptance_criteria"] = "d", "c"
		}
		v := decodeTool[service.TaskView](t, callTool(t, cs, "task_import", args))
		if v.Status != status {
			t.Errorf("%s imported as %s", status, v.Status)
		}
		want := "Imported as " + status + ": tracker says so"
		if !slices.ContainsFunc(v.Notes, func(n service.NoteView) bool { return n.Kind == "NOTE" && n.Body == want }) {
			t.Errorf("%s notes = %+v, want %q", status, v.Notes, want)
		}
	}
	base := func(extra map[string]any) map[string]any {
		args := map[string]any{"milestone_id": "M-1", "title": "T", "status": "PROPOSED", "reason": "r"}
		for k, v := range extra {
			args[k] = v
		}
		return args
	}
	wantToolError(t, cs, "task_import", base(map[string]any{"status": "IN_PROGRESS"}))
	wantToolError(t, cs, "task_import", base(map[string]any{"status": "TODO", "description": "d"}))
	wantToolError(t, cs, "task_import", base(map[string]any{"milestone_id": "M-99"}))
	wantToolError(t, cs, "task_import", base(map[string]any{"status": "bogus"}))
}

func TestImportToolsPromptName(t *testing.T) {
	t.Parallel()
	if want := "/" + names.CommandNamespace + ":import"; !strings.Contains(importWorkflow, want) {
		t.Errorf("importWorkflow lacks %q", want)
	}
	if !strings.Contains(importWorkflow, "/ralph-next:import") || strings.Contains(importWorkflow, "/ralph:") {
		t.Errorf("importWorkflow names the wrong prompt: %q", importWorkflow)
	}
}
