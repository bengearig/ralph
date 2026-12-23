package mcpserver

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

type taskListOut struct {
	Tasks []service.TaskView `json:"tasks"`
}

type taskNextOut struct {
	Task    *service.TaskView `json:"task"`
	Message string            `json:"message"`
}

func newStallService(t *testing.T, threshold int) *service.Service {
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
	svc, err := service.New(st, service.Options{ProjectID: p.Project.ID, StallThreshold: threshold})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

// seedMilestone creates I-1 with milestone M-1 and returns a connected client.
func seedMilestone(t *testing.T, svc *service.Service) *mcp.ClientSession {
	t.Helper()
	ctx := t.Context()
	if _, err := svc.CreateInitiative(ctx, service.InitiativeInput{Title: "Alpha"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: 1, Title: "First"}); err != nil {
		t.Fatal(err)
	}
	return connect(t, svc, "dev", Options{})
}

func createTask(t *testing.T, cs *mcp.ClientSession, title string, extra map[string]any) service.TaskView {
	t.Helper()
	args := map[string]any{"milestone_id": "M-1", "title": title}
	for k, v := range extra {
		args[k] = v
	}
	return decodeTool[service.TaskView](t, callTool(t, cs, "task_create", args))
}

func promote(t *testing.T, cs *mcp.ClientSession, id string) {
	t.Helper()
	callTool(t, cs, "task_update", map[string]any{"id": id, "description": "d", "acceptance_criteria": "c"})
	decodeTool[service.TaskView](t, callTool(t, cs, "task_set_status", map[string]any{"id": id, "status": "TODO"}))
}

func setStatus(t *testing.T, cs *mcp.ClientSession, id, status, reason string) service.TaskView {
	t.Helper()
	args := map[string]any{"id": id, "status": status}
	if reason != "" {
		args["reason"] = reason
	}
	return decodeTool[service.TaskView](t, callTool(t, cs, "task_set_status", args))
}

func taskIDs(ts []service.TaskView) []string {
	return ids(ts, func(v service.TaskView) string { return v.ID })
}

func TestTaskToolsInALoopSession(t *testing.T) {
	t.Parallel()
	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "ralph.db"), sqlite.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	p, err := store.EnsureImplicitProject(t.Context(), st, "Project")
	if err != nil {
		t.Fatal(err)
	}
	svc, err := service.New(st, service.Options{ProjectID: p.Project.ID, LoopScope: &service.LoopScope{MilestoneID: 2}})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := service.New(st, service.Options{ProjectID: p.Project.ID})
	if err != nil {
		t.Fatal(err)
	}
	seedMilestone(t, plain)
	if _, err := plain.CreateMilestone(t.Context(), service.MilestoneInput{InitiativeID: 1, Title: "Looped"}); err != nil {
		t.Fatal(err)
	}
	cs := connect(t, svc, "dev", Options{})

	for name, args := range map[string]map[string]any{
		"task_quick":        {"title": "New"},
		"task_create":       {"milestone_id": "M-1", "title": "New"},
		"task_import":       {"milestone_id": "M-1", "title": "New", "status": "PROPOSED", "reason": "found"},
		"milestone_create":  {"initiative_id": "I-1", "title": "New"},
		"initiative_create": {"title": "New"},
		"task_convert":      {"id": "T-1"},
	} {
		res := callTool(t, cs, name, args)
		if !res.IsError {
			t.Errorf("%s succeeded, want a refusal", name)
			continue
		}
		if text := errText(res); !strings.Contains(text, "task_create") || !strings.Contains(text, "M-2") {
			t.Errorf("%s: %q does not say to use task_create in M-2", name, text)
		}
	}
	decodeTool[service.TaskView](t, callTool(t, cs, "task_create", map[string]any{"milestone_id": "M-2", "title": "Found"}))
}

func TestTaskToolsListed(t *testing.T) {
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
	readOnlyTools := []string{"task_list", "task_get", "task_next"}
	writeTools := []string{"task_create", "task_quick", "task_convert", "task_update", "task_set_status", "task_add_note"}
	destructiveTools := []string{"task_delete", "note_delete"}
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
}

func TestTaskLifecycleOverMCP(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	cs := seedMilestone(t, svc)

	v := createTask(t, cs, "First", nil)
	if v.ID != "T-1" || v.Status != "PROPOSED" || v.MilestoneID != "M-1" {
		t.Fatalf("created = %+v", v)
	}
	createTask(t, cs, "Second", map[string]any{"description": "d2", "acceptance_criteria": "c2"})

	wantToolError(t, cs, "task_set_status", map[string]any{"id": "T-1", "status": "TODO"}, "description")
	callTool(t, cs, "task_update", map[string]any{"id": "T-1", "description": "do it"})
	wantToolError(t, cs, "task_set_status", map[string]any{"id": "T-1", "status": "todo"}, "acceptance criteria")

	v = decodeTool[service.TaskView](t, callTool(t, cs, "task_update", map[string]any{"id": "T-1", "title": "Renamed"}))
	if v.Title != "Renamed" || v.Description != "do it" {
		t.Errorf("after title update = %+v", v)
	}
	v = decodeTool[service.TaskView](t, callTool(t, cs, "task_update", map[string]any{"id": "T-1", "acceptance_criteria": "tests pass"}))
	if v.AcceptanceCriteria != "tests pass" || v.Title != "Renamed" {
		t.Errorf("after criteria update = %+v", v)
	}
	v = decodeTool[service.TaskView](t, callTool(t, cs, "task_update", map[string]any{"id": "T-1", "position": 3}))
	if v.Position != 3 {
		t.Errorf("position = %d, want 3", v.Position)
	}

	v = setStatus(t, cs, "T-1", "todo", "ready")
	if v.Status != "TODO" {
		t.Fatalf("status = %s", v.Status)
	}
	setStatus(t, cs, "T-1", "IN_PROGRESS", "")
	v = setStatus(t, cs, "T-1", "DONE", "finished")
	if v.Status != "DONE" {
		t.Fatalf("status = %s", v.Status)
	}

	got := decodeTool[service.TaskView](t, callTool(t, cs, "task_get", map[string]any{"id": "T-1"}))
	if got.Status != "DONE" || len(got.Notes) < 2 {
		t.Fatalf("get = %+v", got)
	}
	if got.AllowedNext == nil {
		t.Error("allowed_next missing")
	}
	var bodies []string
	for _, n := range got.Notes {
		bodies = append(bodies, n.Body)
	}
	if joined := strings.Join(bodies, "\n"); !strings.Contains(joined, "IN_PROGRESS → DONE: finished") {
		t.Errorf("notes lack the DONE transition: %q", joined)
	}
	inProgress := decodeTool[service.TaskView](t, callTool(t, cs, "task_get", map[string]any{"id": "T-2"}))
	if inProgress.Status != "PROPOSED" || len(inProgress.AllowedNext) == 0 {
		t.Errorf("T-2 = %+v", inProgress)
	}

	all := decodeTool[taskListOut](t, callTool(t, cs, "task_list", nil))
	if g := taskIDs(all.Tasks); !slices.Equal(g, []string{"T-2", "T-1"}) {
		t.Errorf("list order = %v, want position order [T-2 T-1]", g)
	}
	byMilestone := decodeTool[taskListOut](t, callTool(t, cs, "task_list", map[string]any{"milestone_id": "M-1"}))
	byInitiative := decodeTool[taskListOut](t, callTool(t, cs, "task_list", map[string]any{"initiative_id": "I-1"}))
	if len(byMilestone.Tasks) != 2 || len(byInitiative.Tasks) != 2 {
		t.Errorf("milestone filter %d, initiative filter %d, want 2 each", len(byMilestone.Tasks), len(byInitiative.Tasks))
	}
	done := decodeTool[taskListOut](t, callTool(t, cs, "task_list", map[string]any{"statuses": []string{"done"}}))
	if g := taskIDs(done.Tasks); !slices.Equal(g, []string{"T-1"}) {
		t.Errorf("done filter = %v", g)
	}
	wantToolError(t, cs, "task_list", map[string]any{"statuses": []string{"bogus"}}, "unknown status")

	callTool(t, cs, "initiative_archive", map[string]any{"id": "I-1"})
	hidden := decodeTool[taskListOut](t, callTool(t, cs, "task_list", nil))
	if len(hidden.Tasks) != 0 {
		t.Errorf("archived tasks listed: %v", taskIDs(hidden.Tasks))
	}
	shown := decodeTool[taskListOut](t, callTool(t, cs, "task_list", map[string]any{"include_archived": true}))
	if len(shown.Tasks) != 2 {
		t.Errorf("include_archived listed %v", taskIDs(shown.Tasks))
	}
}

func TestTaskSetStatusReasonAndStall(t *testing.T) {
	t.Parallel()
	svc := newStallService(t, 2)
	cs := seedMilestone(t, svc)
	createTask(t, cs, "Flaky", map[string]any{"description": "d", "acceptance_criteria": "c"})
	setStatus(t, cs, "T-1", "TODO", "")
	setStatus(t, cs, "T-1", "IN_PROGRESS", "")

	wantToolError(t, cs, "task_set_status", map[string]any{"id": "T-1", "status": "BLOCKED"}, "reason")
	wantToolError(t, cs, "task_set_status", map[string]any{"id": "T-1", "status": "nonsense"}, "unknown status")

	v := setStatus(t, cs, "T-1", "TODO", "first failure")
	if v.Status != "TODO" {
		t.Fatalf("after one failure status = %s", v.Status)
	}
	setStatus(t, cs, "T-1", "IN_PROGRESS", "")
	v = setStatus(t, cs, "T-1", "TODO", "second failure")
	if v.Status != "BLOCKED" {
		t.Fatalf("after two failures status = %s, want BLOCKED", v.Status)
	}
	var stall string
	for _, n := range v.Notes {
		if strings.Contains(n.Body, "Stall Statute") {
			stall = n.Body
		}
	}
	if !strings.Contains(stall, "2 consecutive failed iterations") || !strings.Contains(stall, "second failure") {
		t.Errorf("stall note = %q; notes %+v", stall, v.Notes)
	}

	other := createTask(t, cs, "Other", map[string]any{"description": "d", "acceptance_criteria": "c"})
	setStatus(t, cs, other.ID, "TODO", "")
	setStatus(t, cs, other.ID, "IN_PROGRESS", "")
	v = setStatus(t, cs, other.ID, "BLOCKED", "needs access")
	if v.Status != "BLOCKED" || v.BlockedReason != "needs access" {
		t.Errorf("blocked view = %+v", v)
	}
	want := "IN_PROGRESS → BLOCKED: needs access"
	if len(v.Notes) == 0 || v.Notes[len(v.Notes)-1].Body != want {
		t.Errorf("notes = %+v, want last body %q", v.Notes, want)
	}
}

func TestTaskNotes(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	cs := seedMilestone(t, svc)
	createTask(t, cs, "Noted", nil)

	add := func(args map[string]any) service.TaskView {
		args["id"] = "T-1"
		return decodeTool[service.TaskView](t, callTool(t, cs, "task_add_note", args))
	}
	add(map[string]any{"body": "plain"})
	add(map[string]any{"body": "iter", "kind": "ITERATION"})
	add(map[string]any{"body": "back", "kind": "kickback"})
	v := add(map[string]any{"body": "maybe", "kind": "suggestion"})
	if len(v.Notes) != 4 {
		t.Fatalf("notes = %+v", v.Notes)
	}
	wantKinds := []string{"NOTE", "ITERATION", "KICKBACK", "SUGGESTION"}
	wantBodies := []string{"plain", "iter", "back", "maybe"}
	for i, n := range v.Notes {
		if n.Kind != wantKinds[i] || n.Body != wantBodies[i] {
			t.Errorf("note %d = %+v, want %s %q", i, n, wantKinds[i], wantBodies[i])
		}
	}

	wantToolError(t, cs, "task_add_note", map[string]any{"id": "T-1", "body": "x", "kind": "SHOUT"}, "SHOUT")
	wantToolError(t, cs, "task_add_note", map[string]any{"id": "T-1", "body": "  "}, "body")

	got := decodeTool[service.TaskView](t, callTool(t, cs, "task_get", map[string]any{"id": "T-1"}))
	if g := ids(got.Notes, func(n service.NoteView) string { return n.Body }); !slices.Equal(g, wantBodies) {
		t.Fatalf("get notes = %v, want oldest first %v", g, wantBodies)
	}

	callTool(t, cs, "note_delete", map[string]any{"id": got.Notes[1].ID})
	got = decodeTool[service.TaskView](t, callTool(t, cs, "task_get", map[string]any{"id": "T-1"}))
	if g := ids(got.Notes, func(n service.NoteView) string { return n.Body }); !slices.Equal(g, []string{"plain", "back", "maybe"}) {
		t.Errorf("after delete notes = %v", g)
	}
}

func TestTaskNext(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	cs := seedMilestone(t, svc)

	empty := decodeTool[taskNextOut](t, callTool(t, cs, "task_next", map[string]any{"milestone_id": "M-1"}))
	if empty.Task != nil || empty.Message == "" {
		t.Fatalf("empty next = %+v", empty)
	}

	createTask(t, cs, "A", nil)
	createTask(t, cs, "B", nil)
	createTask(t, cs, "C", nil)
	promote(t, cs, "T-2")
	promote(t, cs, "T-3")
	got := decodeTool[taskNextOut](t, callTool(t, cs, "task_next", map[string]any{"milestone_id": "M-1"}))
	if got.Task == nil || got.Task.ID != "T-2" {
		t.Fatalf("next = %+v, want T-2", got)
	}
	setStatus(t, cs, "T-3", "IN_PROGRESS", "")
	got = decodeTool[taskNextOut](t, callTool(t, cs, "task_next", map[string]any{"milestone_id": "M-1"}))
	if got.Task == nil || got.Task.ID != "T-3" {
		t.Fatalf("next = %+v, want in-progress T-3", got)
	}

	setStatus(t, cs, "T-3", "DONE", "")
	setStatus(t, cs, "T-2", "CANCELLED", "dropped")
	got = decodeTool[taskNextOut](t, callTool(t, cs, "task_next", map[string]any{"milestone_id": "M-1"}))
	if got.Task != nil {
		t.Fatalf("next = %+v, want none", got)
	}
	res := callTool(t, cs, "task_next", map[string]any{"milestone_id": "M-1"})
	if raw, ok := res.StructuredContent.(map[string]any); !ok || raw["task"] != nil {
		t.Errorf("structured content = %#v, want task null", res.StructuredContent)
	} else if _, present := raw["task"]; !present {
		t.Errorf("structured content lacks the task key: %#v", raw)
	}

	callTool(t, cs, "initiative_archive", map[string]any{"id": "I-1"})
	wantToolError(t, cs, "task_next", map[string]any{"milestone_id": "M-1"}, "unarchive it first")
	wantToolError(t, cs, "task_next", map[string]any{"milestone_id": "M-99"}, "find valid IDs")
}

func TestTaskDelete(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	cs := seedMilestone(t, svc)
	createTask(t, cs, "Mistake", nil)
	createTask(t, cs, "Finished", nil)
	promote(t, cs, "T-2")
	setStatus(t, cs, "T-2", "IN_PROGRESS", "")
	setStatus(t, cs, "T-2", "DONE", "")

	d := decodeTool[service.DeleteView](t, callTool(t, cs, "task_delete", map[string]any{"id": "T-1"}))
	if d.ID != "T-1" {
		t.Errorf("delete view = %+v", d)
	}

	wantToolError(t, cs, "task_delete", map[string]any{"id": "T-2"}, "ask the user before retrying with force")
	d = decodeTool[service.DeleteView](t, callTool(t, cs, "task_delete", map[string]any{"id": "T-2", "force": true}))
	if d.ID != "T-2" || d.Deleted["tasks"] != 1 {
		t.Errorf("forced delete view = %+v", d)
	}
	all := decodeTool[taskListOut](t, callTool(t, cs, "task_list", nil))
	if len(all.Tasks) != 0 {
		t.Errorf("tasks remain: %v", taskIDs(all.Tasks))
	}
}

func TestTaskIDErrors(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	cs := seedMilestone(t, svc)
	createTask(t, cs, "Task", nil)

	wantToolError(t, cs, "task_get", map[string]any{"id": "banana"}, "banana")
	wantToolError(t, cs, "task_get", map[string]any{"id": "T-"}, "T-")
	wantToolError(t, cs, "task_get", map[string]any{"id": "T-0"}, "T-0")
	wantToolError(t, cs, "task_get", map[string]any{"id": "M-1"}, `"M-1" is not a task ID`)
	wantToolError(t, cs, "task_update", map[string]any{"id": "I-1", "title": "x"}, `"I-1" is not a task ID`)
	wantToolError(t, cs, "task_set_status", map[string]any{"id": "M-1", "status": "TODO"}, `"M-1" is not a task ID`)
	wantToolError(t, cs, "task_add_note", map[string]any{"id": "N-1", "body": "x"}, `"N-1" is not a task ID`)
	wantToolError(t, cs, "task_delete", map[string]any{"id": "D-1"}, `"D-1" is not a task ID`)
	wantToolError(t, cs, "task_create", map[string]any{"milestone_id": "T-1", "title": "x"}, `"T-1" is not a milestone ID`)
	wantToolError(t, cs, "task_next", map[string]any{"milestone_id": "T-1"}, `"T-1" is not a milestone ID`)
	wantToolError(t, cs, "task_list", map[string]any{"initiative_id": "M-1"}, `"M-1" is not a initiative ID`)
	wantToolError(t, cs, "note_delete", map[string]any{"id": "T-1"}, `"T-1" is not a note ID`)
	wantToolError(t, cs, "note_delete", map[string]any{"id": "N-99"}, "find valid IDs")
	wantToolError(t, cs, "task_get", map[string]any{"id": "T-99"}, "find valid IDs")
}

func TestTaskQuickTool(t *testing.T) {
	t.Parallel()
	cs := connect(t, newTestService(t), "dev", Options{})

	todo := decodeTool[service.TaskView](t, callTool(t, cs, "task_quick", map[string]any{
		"title": "Fix it", "description": "d", "acceptance_criteria": "c",
	}))
	if todo.Status != "TODO" || !todo.OneOff || todo.MilestoneID != "" {
		t.Errorf("both given = %+v", todo)
	}
	proposed := decodeTool[service.TaskView](t, callTool(t, cs, "task_quick", map[string]any{"title": "Later"}))
	if proposed.Status != "PROPOSED" || !proposed.OneOff {
		t.Errorf("neither given = %+v", proposed)
	}
	wantToolError(t, cs, "task_quick", map[string]any{"title": "x", "description": "d"}, "both")
	wantToolError(t, cs, "task_quick", map[string]any{"title": "x", "acceptance_criteria": "c"}, "both")
}

func TestStatusToolListsOneOffTasks(t *testing.T) {
	t.Parallel()
	cs := connect(t, newTestService(t), "dev", Options{})
	callTool(t, cs, "task_quick", map[string]any{"title": "Fix it"})

	v := decodeTool[service.StatusView](t, callTool(t, cs, "status", map[string]any{}))
	if len(v.OneOffTasks) != 1 || !v.OneOffTasks[0].OneOff || v.OneOffTasks[0].Title != "Fix it" {
		t.Errorf("one_off_tasks = %+v", v.OneOffTasks)
	}
	tl, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tl.Tools {
		if (tool.Name == "status" || tool.Name == "task_list") && !strings.Contains(tool.Description, "one-off") {
			t.Errorf("%s description lacks one-off: %q", tool.Name, tool.Description)
		}
	}
}

func TestTaskConvertTool(t *testing.T) {
	t.Parallel()
	cs := connect(t, newTestService(t), "dev", Options{})
	one := decodeTool[service.TaskView](t, callTool(t, cs, "task_quick", map[string]any{"title": "Fix it"}))

	got := decodeTool[service.ConvertedOneOff](t, callTool(t, cs, "task_convert", map[string]any{"id": one.ID}))
	if got.Task.ID != one.ID || got.Task.OneOff || got.Task.MilestoneID != got.Milestone.ID {
		t.Errorf("task = %+v", got.Task)
	}
	if got.Initiative.ID == "" || got.Initiative.Title != "Fix it" || got.Milestone.InitiativeID != got.Initiative.ID {
		t.Errorf("initiative = %+v, milestone = %+v", got.Initiative, got.Milestone)
	}

	wantToolError(t, cs, "task_convert", map[string]any{"id": one.ID}, "not a one-off")
	wantToolError(t, cs, "task_convert", map[string]any{"id": "M-1"}, `"M-1" is not a task ID`)
}
