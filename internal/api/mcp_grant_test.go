package api

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/domain"
)

var (
	mcpReadTools = []string{
		"doc_get", "doc_list", "initiative_get", "initiative_list", "milestone_get", "milestone_list",
		"project_get", "search", "status", "task_get", "task_list", "task_next",
	}
	mcpWriteTools = []string{
		"doc_archive", "doc_create", "doc_delete", "doc_promote", "doc_return", "doc_unarchive", "doc_update",
		"initiative_archive", "initiative_create", "initiative_delete", "initiative_unarchive", "initiative_update",
		"milestone_create", "milestone_delete", "milestone_update", "note_delete",
		"task_add_note", "task_convert", "task_create", "task_delete", "task_import", "task_quick", "task_set_status", "task_update",
	}
)

type mcpKind struct {
	tools, prompts []string
	readOnly       bool
}

var (
	mcpReadKind  = mcpKind{mcpReadTools, []string{"search", "status"}, true}
	mcpWriteKind = mcpKind{
		slices.Concat(mcpReadTools, mcpWriteTools), []string{"articulate", "receive", "search", "status"}, false,
	}
)

func wantKind(t *testing.T, cs *mcp.ClientSession, want mcpKind) {
	t.Helper()
	listedTools, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	listedPrompts, err := cs.ListPrompts(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var tools, prompts []string
	for _, tool := range listedTools.Tools {
		tools = append(tools, tool.Name)
	}
	for _, prompt := range listedPrompts.Prompts {
		prompts = append(prompts, prompt.Name)
	}
	slices.Sort(tools)
	slices.Sort(prompts)
	if wanted := slices.Sorted(slices.Values(want.tools)); !slices.Equal(tools, wanted) {
		t.Errorf("tools = %v, want %v", tools, wanted)
	}
	if !slices.Equal(prompts, want.prompts) {
		t.Errorf("prompts = %v, want %v", prompts, want.prompts)
	}
}

func TestMCPToolsFollowTheGrant(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		role domain.Role
		want mcpKind
	}{
		"a read key":  {domain.RoleRead, mcpReadKind},
		"a write key": {domain.RoleWrite, mcpWriteKind},
	} {
		for protocolName, protocol := range mcpProtocols {
			t.Run(name+"/"+protocolName, func(t *testing.T) {
				t.Parallel()
				f := newMCPFixture(t)
				_, key := f.member("alice", tt.role, f.alpha)
				cs := f.connect("alpha", key, protocol)

				wantKind(t, cs, tt.want)
				readOnly := strings.Contains(cs.InitializeResult().Instructions, "read-only for this project")
				if readOnly != tt.want.readOnly {
					t.Errorf("instructions say read-only: %v", readOnly)
				}
				mustCallTool(t, cs, "status", nil)
			})
		}
	}
}

func TestMCPReadKeyWritesNothing(t *testing.T) {
	t.Parallel()
	for name, protocol := range mcpProtocols {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newMCPFixture(t)
			_, writer := f.member("alice", domain.RoleWrite, f.alpha)
			_, reader := f.member("carol", domain.RoleRead, f.alpha)
			mustCallTool(t, f.connect("alpha", writer, protocol), "task_quick", map[string]any{"title": "Fix"})
			cs := f.connect("alpha", reader, protocol)
			before := f.written()

			for tool, args := range map[string]map[string]any{
				"task_quick":        {"title": "Other"},
				"task_add_note":     {"id": "T-1", "body": "note"},
				"task_delete":       {"id": "T-1"},
				"initiative_create": {"title": "Shop", "brief": "Sell"},
				"doc_create":        {"title": "Design", "kind": "design", "body": "Words"},
			} {
				text, failed, err := callTool(t.Context(), cs, tool, args)
				if err == nil || !strings.Contains(err.Error(), `unknown tool "`+tool+`"`) {
					t.Errorf("%s = %q, %v, %v, want unknown tool", tool, text, failed, err)
				}
			}
			if after := f.written(); !reflect.DeepEqual(after, before) {
				t.Errorf("written by a read key: %+v, want %+v", after, before)
			}
		})
	}
}

func TestMCPToolsChangeWithTheNextRequest(t *testing.T) {
	t.Parallel()
	for name, protocol := range mcpProtocols {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newMCPFixture(t)
			p, key := f.member("alice", domain.RoleWrite, f.alpha)
			cs := f.connect("alpha", key, protocol)
			archive := func(at time.Time) {
				t.Helper()
				if err := f.store.SetProjectArchived(t.Context(), f.alpha.ID, at); err != nil {
					t.Fatal(err)
				}
			}

			wantKind(t, cs, mcpWriteKind)
			f.grant(p, f.alpha, domain.RoleRead)
			wantKind(t, cs, mcpReadKind)
			f.grant(p, f.alpha, domain.RoleWrite)
			wantKind(t, cs, mcpWriteKind)
			archive(f.clock.Now())
			wantKind(t, cs, mcpReadKind)
			archive(time.Time{})
			wantKind(t, cs, mcpWriteKind)
			mustCallTool(t, cs, "task_quick", map[string]any{"title": "Fix"})
		})
	}
}
