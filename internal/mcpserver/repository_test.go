package mcpserver

import (
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/service"
)

func TestRepositoryFields(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	if _, err := svc.AddRepository(t.Context(), service.RepositoryInput{Name: "api"}); err != nil {
		t.Fatal(err)
	}
	cs := connect(t, svc, "test", Options{})
	decodeTool[service.InitiativeView](t, callTool(t, cs, "initiative_create", map[string]any{"title": "Shop", "brief": "b"}))

	res := callTool(t, cs, "milestone_create", map[string]any{"initiative_id": "I-1", "title": "Here"})
	decodeTool[service.MilestoneView](t, res)
	if strings.Contains(errText(res), `"repository"`) {
		t.Errorf("unset repository is sent: %s", errText(res))
	}
	there := decodeTool[service.MilestoneView](t,
		callTool(t, cs, "milestone_create", map[string]any{"initiative_id": "I-1", "title": "There", "repository": "api"}))
	if there.Repository != "api" {
		t.Errorf("milestone_create repository = %q", there.Repository)
	}
	update := func(args map[string]any) string {
		t.Helper()
		args["id"] = "M-1"
		return decodeTool[service.MilestoneView](t, callTool(t, cs, "milestone_update", args)).Repository
	}
	if got := update(map[string]any{"repository": "api"}); got != "api" {
		t.Errorf("after set = %q", got)
	}
	if got := update(map[string]any{"title": "Still"}); got != "api" {
		t.Errorf("after an unrelated update = %q", got)
	}
	if got := update(map[string]any{"repository": ""}); got != "" {
		t.Errorf("after clear = %q", got)
	}
	wantToolError(t, cs, "milestone_update", map[string]any{"id": "M-1", "repository": "nope"}, `"nope"`)

	quick := func(args map[string]any) service.TaskView {
		t.Helper()
		return decodeTool[service.TaskView](t, callTool(t, cs, "task_quick", args))
	}
	kept := quick(map[string]any{"title": "Kept", "repository": "api"})
	moved := quick(map[string]any{"title": "Moved"})
	if kept.Repository != "api" || moved.Repository != "" {
		t.Errorf("task_quick repositories = %q, %q", kept.Repository, moved.Repository)
	}
	wantToolError(t, cs, "task_quick", map[string]any{"title": "Bad", "repository": "nope"}, `"nope"`)
	for _, c := range []struct{ args map[string]any }{
		{map[string]any{"id": kept.ID}},
		{map[string]any{"id": moved.ID, "repository": "api"}},
	} {
		got := decodeTool[service.ConvertedOneOff](t, callTool(t, cs, "task_convert", c.args))
		if got.Milestone.Repository != "api" {
			t.Errorf("task_convert %v repository = %q", c.args, got.Milestone.Repository)
		}
	}
}
