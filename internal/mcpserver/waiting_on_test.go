package mcpserver

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/service"
)

func setDependsOn(t *testing.T, e *driftEnv, id int64, deps ...int64) {
	t.Helper()
	if _, err := e.svc.UpdateMilestone(t.Context(), id, service.MilestonePatch{DependsOn: &deps}); err != nil {
		t.Fatal(err)
	}
}

func milestoneGetRaw(t *testing.T, cs *mcp.ClientSession, id string) map[string]any {
	t.Helper()
	return decodeTool[map[string]any](t, callTool(t, cs, "milestone_get", map[string]any{"id": id}))
}

func TestMilestoneGetWaitingOn(t *testing.T) {
	t.Parallel()
	e := newDriftEnv(t)
	setDependsOn(t, e, 2, 1)
	cs := e.connect()

	got := milestoneGetRaw(t, cs, "M-2")
	raw, ok := got["waiting_on"].([]any)
	if !ok || len(raw) != 1 {
		t.Fatalf("waiting_on = %v, want one finding", got["waiting_on"])
	}
	f := raw[0].(map[string]any)
	if f["id"] != "M-1" || f["satisfied"] != false || f["reason"] == "" || f["fix"] == "" {
		t.Errorf("finding = %v", f)
	}

	e.git("switch", "--quiet", "main")
	e.git("merge", "--quiet", "--ff-only", driftBranch)
	if got := milestoneGetRaw(t, cs, "M-2"); got["waiting_on"] != nil {
		t.Errorf("waiting_on = %v after merge, want absent", got["waiting_on"])
	}
}

func TestMilestoneGetWaitingOnSkipped(t *testing.T) {
	t.Parallel()
	e := newDriftEnv(t)
	setDependsOn(t, e, 2, 1)
	if _, err := e.svc.CreateMilestone(t.Context(), service.MilestoneInput{InitiativeID: 1, Title: "Third"}); err != nil {
		t.Fatal(err)
	}
	setDependsOn(t, e, 1, 3)

	failing := Options{DriftInput: func(context.Context, int64) (drift.Input, error) {
		return drift.Input{}, errors.New("git unavailable")
	}}
	for name, c := range map[string]struct {
		cs *mcp.ClientSession
		id string
	}{
		"done milestone with a dependency": {e.connect(), "M-1"},
		"no dependencies":                  {e.connect(), "M-3"},
		"no drift input":                   {connect(t, e.svc, "dev", Options{}), "M-2"},
		"drift input fails":                {connect(t, e.svc, "dev", failing), "M-2"},
	} {
		t.Run(name, func(t *testing.T) {
			got := milestoneGetRaw(t, c.cs, c.id)
			if _, present := got["waiting_on"]; present {
				t.Errorf("waiting_on = %v, want absent", got["waiting_on"])
			}
		})
	}
}

// schemaTypes reads a JSON Schema type, which is a string or a list of strings.
func schemaTypes(v any) []any {
	if l, ok := v.([]any); ok {
		return l
	}
	return []any{v}
}

func TestMilestoneGetSchemaHasWaitingOn(t *testing.T) {
	t.Parallel()
	e := newDriftEnv(t)
	tl, err := e.connect().ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tl.Tools {
		if tool.Name != "milestone_get" {
			continue
		}
		schema, ok := tool.OutputSchema.(map[string]any)
		if !ok {
			t.Fatalf("output schema is %T", tool.OutputSchema)
		}
		prop, _ := schema["properties"].(map[string]any)["waiting_on"].(map[string]any)
		items, _ := prop["items"].(map[string]any)
		if !slices.Contains(schemaTypes(prop["type"]), "array") || items["type"] != "object" {
			t.Errorf("waiting_on schema = %v, want an array of objects", prop)
		}
		return
	}
	t.Fatal("milestone_get not listed")
}

func TestMilestoneGetWaitingOnAcrossInitiatives(t *testing.T) {
	t.Parallel()
	e := newDriftEnv(t)
	ctx := t.Context()
	const branch = "ralph/initiative/sso"
	e.git("branch", branch, driftBranch)
	if err := e.svc.RecordInitiativeGit(ctx, 1, domain.InitiativeGit{Branch: branch, BaseCommit: e.base}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateInitiative(ctx, service.InitiativeInput{Title: "Billing"}); err != nil {
		t.Fatal(err)
	}
	setDependsOn(t, e, 2, 1)
	if _, err := e.svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: 2, Title: "Invoices", DependsOn: []int64{1}}); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load(config.Sources{})
	if err != nil {
		t.Fatal(err)
	}
	cs := connect(t, e.svc, "dev", Options{DriftInput: func(ctx context.Context, id int64) (drift.Input, error) {
		return drift.NewInput(ctx, e.svc, loaded.Config, e.root, id)
	}})

	if got := milestoneGetRaw(t, cs, "M-2"); got["waiting_on"] != nil {
		t.Errorf("same initiative waiting_on = %v, want absent", got["waiting_on"])
	}
	got := milestoneGetRaw(t, cs, "M-3")
	raw, ok := got["waiting_on"].([]any)
	if !ok || len(raw) != 1 {
		t.Fatalf("waiting_on = %v, want one finding", got["waiting_on"])
	}
	f := raw[0].(map[string]any)
	if f["id"] != "M-1" || f["reason"] != "is on branch "+branch+" and not yet in main" ||
		f["fix"] != "ralph pr create --initiative I-1, then merge its pull request into main" {
		t.Errorf("finding = %v", f)
	}

	e.git("switch", "--quiet", "main")
	e.git("merge", "--quiet", "--ff-only", branch)
	if got := milestoneGetRaw(t, cs, "M-3"); got["waiting_on"] != nil {
		t.Errorf("waiting_on = %v after reaching main, want absent", got["waiting_on"])
	}
}
