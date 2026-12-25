package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

var (
	readTools = []string{
		"doc_get", "doc_list", "initiative_get", "initiative_list", "milestone_get", "milestone_list",
		"project_get", "search", "status", "task_get", "task_list", "task_next",
	}
	writeTools = []string{
		"doc_archive", "doc_create", "doc_delete", "doc_promote", "doc_return", "doc_unarchive", "doc_update",
		"initiative_archive", "initiative_create", "initiative_delete", "initiative_unarchive", "initiative_update",
		"milestone_create", "milestone_delete", "milestone_update", "note_delete",
		"task_add_note", "task_convert", "task_create", "task_delete", "task_import", "task_quick", "task_set_status", "task_update",
	}
	checkoutTools = []string{
		"import_get", "import_list", "import_queue", "import_resolve", "milestone_drift", "milestone_reconcile",
	}
)

var capabilityCombinations = []struct {
	name   string
	opts   Options
	listed [][]string
}{
	{"read", Options{NoWrite: true, NoCheckout: true}, [][]string{readTools}},
	{"read and write", Options{NoCheckout: true}, [][]string{readTools, writeTools}},
	{"read and checkout", Options{NoWrite: true}, [][]string{readTools, checkoutTools}},
	{"every capability", Options{}, [][]string{readTools, writeTools, checkoutTools}},
}

func listTools(t *testing.T, cs *mcp.ClientSession) map[string]*mcp.Tool {
	t.Helper()
	tl, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if tl.NextCursor != "" {
		t.Fatal("tools/list is paginated")
	}
	byName := map[string]*mcp.Tool{}
	for _, tool := range tl.Tools {
		byName[tool.Name] = tool
	}
	return byName
}

func toolJSON(t *testing.T, tool *mcp.Tool) string {
	t.Helper()
	raw, err := json.Marshal(tool)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestCapabilityToolLists(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	full := listTools(t, connect(t, svc, "dev", Options{}))
	for _, c := range capabilityCombinations {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := listTools(t, connect(t, svc, "dev", c.opts))
			want := slices.Sorted(slices.Values(slices.Concat(c.listed...)))
			if names := slices.Sorted(maps.Keys(got)); !slices.Equal(names, want) {
				t.Errorf("tools = %v, want %v", names, want)
			}
			for name, tool := range got {
				if g, w := toolJSON(t, tool), toolJSON(t, full[name]); g != w {
					t.Errorf("%s differs from the full server's:\n%s\n%s", name, g, w)
				}
			}
		})
	}
}

func TestCapabilityAnnotations(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	read := listTools(t, connect(t, svc, "dev", Options{NoWrite: true, NoCheckout: true}))
	for name, tool := range read {
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("read tool %s is not annotated read-only", name)
		}
	}
	for name, tool := range listTools(t, connect(t, svc, "dev", Options{NoCheckout: true})) {
		if read[name] == nil && (tool.Annotations == nil || tool.Annotations.ReadOnlyHint) {
			t.Errorf("write tool %s must be annotated, and not read-only", name)
		}
	}
}

// storedState is everything a tool of these tests could change.
func storedState(t *testing.T, svc *service.Service) string {
	t.Helper()
	ctx := t.Context()
	status, err := svc.Status(ctx, 0, service.ListOptions{IncludeArchived: true})
	if err != nil {
		t.Fatal(err)
	}
	docs, err := svc.ListDocuments(ctx, service.DocumentFilter{IncludeArchived: true})
	if err != nil {
		t.Fatal(err)
	}
	task, err := svc.GetTask(ctx, 1)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	imports, err := svc.ListImports(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal([]any{status, docs, task, imports})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestCapabilityUnregisteredToolChangesNothing(t *testing.T) {
	t.Parallel()
	// Valid arguments, so that only the missing registration keeps a call from changing the store.
	calls := map[string]map[string]any{
		"initiative_create": {"title": "Beta"},
		"task_add_note":     {"id": "T-1", "body": "note"},
		"task_delete":       {"id": "T-1"},
		"doc_delete":        {"id": "D-1"},
		"import_queue":      {"paths": []string{"notes.md"}},
	}
	for _, c := range capabilityCombinations {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			svc := newTestService(t)
			if _, err := svc.CreateInitiative(ctx, service.InitiativeInput{Title: "Alpha"}); err != nil {
				t.Fatal(err)
			}
			if _, err := svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: 1, Title: "First"}); err != nil {
				t.Fatal(err)
			}
			if _, err := svc.CreateTask(ctx, service.TaskInput{MilestoneID: 1, Title: "Task"}); err != nil {
				t.Fatal(err)
			}
			if _, err := svc.CreateDocument(ctx, service.DocumentInput{Kind: "note", Title: "Doc"}); err != nil {
				t.Fatal(err)
			}
			opts := c.opts
			opts.ProjectRoot, opts.ImportMaxFileBytes = t.TempDir(), 1<<20
			if err := os.WriteFile(filepath.Join(opts.ProjectRoot, "notes.md"), []byte("# Notes\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			cs := connect(t, svc, "dev", opts)
			listed := slices.Concat(c.listed...)
			before := storedState(t, svc)
			for _, name := range slices.Concat(writeTools, checkoutTools) {
				if slices.Contains(listed, name) {
					continue
				}
				res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: calls[name]})
				if err == nil || !strings.Contains(err.Error(), "unknown tool") {
					t.Errorf("%s: result %+v, error %v, want unknown tool", name, res, err)
				}
			}
			if after := storedState(t, svc); after != before {
				t.Errorf("unregistered calls changed the store:\n%s\n%s", before, after)
			}
			// In this order task_delete comes after the note it would take with it.
			for _, name := range slices.Sorted(maps.Keys(calls)) {
				if !slices.Contains(listed, name) {
					continue
				}
				before := storedState(t, svc)
				if res := callTool(t, cs, name, calls[name]); res.IsError {
					t.Fatalf("%s: %s", name, errText(res))
				}
				if storedState(t, svc) == before {
					t.Errorf("%s: the control call changed nothing", name)
				}
			}
		})
	}
}

func TestMilestoneGetWithoutCheckout(t *testing.T) {
	t.Parallel()
	e := newDriftEnv(t)
	setDependsOn(t, e, 2, 1)
	opts := e.options()
	opts.NoCheckout = true
	opts.DriftInput = func(context.Context, int64) (drift.Input, error) {
		t.Error("milestone_get built a drift input without a checkout")
		return drift.Input{}, errors.New("no checkout")
	}
	got := milestoneGetRaw(t, connect(t, e.svc, "dev", opts), "M-2")
	if _, present := got["waiting_on"]; present {
		t.Errorf("waiting_on = %v, want absent", got["waiting_on"])
	}
	if deps, _ := got["depends_on"].([]any); len(deps) != 1 {
		t.Errorf("depends_on = %v", got["depends_on"])
	}
}

func TestSchemaCache(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	cache := mcp.NewSchemaCache()
	want := listTools(t, connect(t, svc, "dev", Options{}))
	for range 2 {
		got := listTools(t, connect(t, svc, "dev", Options{SchemaCache: cache}))
		for name, tool := range want {
			if g, w := toolJSON(t, got[name]), toolJSON(t, tool); g != w {
				t.Errorf("%s with a schema cache:\n%s\nwithout:\n%s", name, g, w)
			}
		}
	}
	if reflect.ValueOf(cache).Elem().IsZero() {
		t.Error("the schema cache was not used")
	}
	first, err := initiativeArchiveSchema()
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := initiativeArchiveSchema(); again != first {
		t.Error("initiative_archive's schema is rebuilt, which would grow the cache with every server")
	}
}

func TestPromptsNameOnlyRegisteredTools(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	every := slices.Concat(readTools, writeTools, checkoutTools)
	// A one-word tool name is also an ordinary word, so it counts only as code.
	mention := regexp.MustCompile("`[a-z]+`|\\b[a-z]+(?:_[a-z]+)+\\b")

	kinds := map[string]Options{
		"stdio, connected": {Connected: true},
		"hosted write":     hostedWrite,
		"hosted read":      hostedRead,
	}
	for _, c := range capabilityCombinations {
		kinds[c.name] = c.opts
	}
	for name, opts := range kinds {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cs := connect(t, svc, "dev", opts)
			registered := listTools(t, cs)
			prompts := promptNames(t, cs)
			if len(prompts) == 0 {
				t.Fatal("no prompts served")
			}
			for _, prompt := range prompts {
				named := 0
				for _, m := range mention.FindAllString(getPrompt(t, cs, prompt), -1) {
					tool := strings.Trim(m, "`")
					if !slices.Contains(every, tool) {
						continue
					}
					named++
					if registered[tool] == nil {
						t.Errorf("prompt %s names %s, which this server does not register", prompt, tool)
					}
				}
				if named == 0 {
					t.Errorf("prompt %s names no tool, so the check saw nothing", prompt)
				}
			}
		})
	}
}
