package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

func newTestService(t *testing.T) *service.Service {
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
	svc, err := service.New(st, service.Options{ProjectID: p.Project.ID})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func connect(t *testing.T, svc *service.Service, version string, opts Options) *mcp.ClientSession {
	t.Helper()
	ctx := t.Context()
	srvT, cliT := mcp.NewInMemoryTransports()
	ss, err := New(svc, version, nil, opts).Connect(ctx, srvT, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, cliT, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func callStatus(t *testing.T, cs *mcp.ClientSession, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "status", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func decodeStatus(t *testing.T, res *mcp.CallToolResult) service.StatusView {
	t.Helper()
	if res.IsError {
		t.Fatalf("tool error: %+v", res.Content)
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var v service.StatusView
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestServerInfoAndInstructions(t *testing.T) {
	t.Parallel()
	cs := connect(t, newTestService(t), "1.2.3", Options{})
	init := cs.InitializeResult()
	if init.ServerInfo.Name != "ralph" || init.ServerInfo.Version != "1.2.3" {
		t.Errorf("server info = %+v", init.ServerInfo)
	}
	for _, want := range []string{"ralph", "workflows"} {
		if !strings.Contains(init.Instructions, want) {
			t.Errorf("instructions lack %q: %s", want, init.Instructions)
		}
	}
	if strings.Contains(init.Instructions, "\n\nNOTICE") {
		t.Error("instructions carry a notice that was not set")
	}

	cs = connect(t, newTestService(t), "1.2.3", Options{Notice: "NOTICE: update the integration files"})
	if got := cs.InitializeResult().Instructions; !strings.HasSuffix(got, "\n\nNOTICE: update the integration files") {
		t.Errorf("instructions do not end with the notice after a blank line: %q", got)
	}
}

func TestStatusTool(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc := newTestService(t)
	cs := connect(t, svc, "dev", Options{})

	tl, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(tl.Tools, func(tool *mcp.Tool) bool { return tool.Name == "status" })
	if i < 0 {
		t.Fatal("tools/list lacks status")
	}
	if a := tl.Tools[i].Annotations; a == nil || !a.ReadOnlyHint {
		t.Errorf("status annotations = %+v, want read-only", a)
	}

	empty := decodeStatus(t, callStatus(t, cs, nil))
	if empty.Initiatives == nil || len(empty.Initiatives) != 0 {
		t.Errorf("empty project initiatives = %#v, want an empty array", empty.Initiatives)
	}

	ini, err := svc.CreateInitiative(ctx, service.InitiativeInput{Title: "Alpha", Brief: "b"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := svc.CreateInitiative(ctx, service.InitiativeInput{Title: "Beta", Brief: "b"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: 1, Title: "First"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateTask(ctx, service.TaskInput{MilestoneID: 1, Title: "Task"}); err != nil {
		t.Fatal(err)
	}

	got := decodeStatus(t, callStatus(t, cs, nil))
	want, err := svc.Status(ctx, 0, service.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Initiatives) != 2 || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("status = %+v, want %+v", got, want)
	}
	if c := got.Initiatives[0].TaskCounts["PROPOSED"]; got.Initiatives[0].ID != ini.ID || c != 1 || len(got.Initiatives[0].Milestones) != 1 || got.Initiatives[0].Milestones[0].ID != m.ID {
		t.Errorf("first initiative = %+v", got.Initiatives[0])
	}

	one := decodeStatus(t, callStatus(t, cs, map[string]any{"initiative_id": other.ID}))
	if len(one.Initiatives) != 1 || one.Initiatives[0].ID != other.ID {
		t.Errorf("initiative_id filter = %+v", one)
	}

	if _, err := svc.ArchiveInitiative(ctx, 2, service.DocumentChoice{None: true}); err != nil {
		t.Fatal(err)
	}
	if v := decodeStatus(t, callStatus(t, cs, nil)); len(v.Initiatives) != 1 {
		t.Errorf("archived initiative shown by default: %+v", v)
	}
	if v := decodeStatus(t, callStatus(t, cs, map[string]any{"include_archived": true})); len(v.Initiatives) != 2 {
		t.Errorf("include_archived: %+v", v)
	}

	res := callStatus(t, cs, map[string]any{"initiative_id": "I-99"})
	if !res.IsError {
		t.Fatalf("unknown initiative: want a tool error, got %+v", res)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(text, "find valid IDs with initiative_list") {
		t.Errorf("error text lacks guidance: %q", text)
	}
}

func TestToolError(t *testing.T) {
	t.Parallel()
	other := errors.New("boom")
	tests := []struct {
		name     string
		err      error
		sentinel error
		suffix   string
	}{
		{"not found", store.ErrNotFound, store.ErrNotFound, " (find valid IDs with initiative_list, milestone_list, task_list, or doc_list)"},
		{"conflict", store.ErrConflict, store.ErrConflict, " (choose a different slug or omit it to derive one)"},
		{"needs force", service.ErrNeedsForce, service.ErrNeedsForce, " (ask the user before retrying with force: true)"},
		{"archived", service.ErrArchived, service.ErrArchived, " (unarchive it first if the user wants to change it)"},
		{"loop running", looplock.ErrLoopRunning, looplock.ErrLoopRunning, " (wait for the loop to finish or stop it)"},
		{"unrelated", other, nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in := fmt.Errorf("task T-1: %w", tt.err)
			got := toolError(in)
			if want := in.Error() + tt.suffix; got.Error() != want {
				t.Errorf("toolError = %q, want %q", got, want)
			}
			if tt.sentinel != nil && !errors.Is(got, tt.sentinel) {
				t.Errorf("errors.Is(%v, %v) = false", got, tt.sentinel)
			}
		})
	}
	t.Run("nil", func(t *testing.T) {
		t.Parallel()
		if got := toolError(nil); got != nil {
			t.Errorf("toolError(nil) = %v", got)
		}
	})
}

func TestAnnotationsHelpers(t *testing.T) {
	t.Parallel()
	if a := readOnly("T"); a.Title != "T" || !a.ReadOnlyHint || a.OpenWorldHint == nil || *a.OpenWorldHint {
		t.Errorf("readOnly = %+v", a)
	}
	if a := write("T"); a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint || a.OpenWorldHint == nil || *a.OpenWorldHint {
		t.Errorf("write = %+v", a)
	}
	if a := destructive("T"); a.ReadOnlyHint || a.DestructiveHint == nil || !*a.DestructiveHint || a.OpenWorldHint == nil || *a.OpenWorldHint {
		t.Errorf("destructive = %+v", a)
	}
}

func TestPolicyTexts(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{"delete": deletePolicy, "archive": archivePolicy, "force": forcePolicy} {
		if !strings.HasSuffix(text, ". ") {
			t.Errorf("%s policy %q must end with a full stop and a space, to be concatenated into tool descriptions", name, text)
		}
	}
}
