package mcpserver

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/service"
)

func callTool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

func decodeTool[T any](t *testing.T, res *mcp.CallToolResult) T {
	t.Helper()
	if res.IsError {
		t.Fatalf("tool error: %s", errText(res))
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func errText(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func wantToolError(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any, substrs ...string) string {
	t.Helper()
	res := callTool(t, cs, name, args)
	if !res.IsError {
		t.Fatalf("%s %v: want a tool error, got %+v", name, args, res.StructuredContent)
	}
	text := errText(res)
	for _, s := range substrs {
		if !strings.Contains(text, s) {
			t.Errorf("%s %v: error %q lacks %q", name, args, text, s)
		}
	}
	return text
}

type idList struct {
	Initiatives []service.InitiativeView `json:"initiatives"`
	Milestones  []service.MilestoneView  `json:"milestones"`
}

type createdInitiative struct {
	service.InitiativeView
	ConfirmOutline bool `json:"confirm_outline"`
}

type milestoneWithTasks struct {
	service.MilestoneView
	Tasks []service.TaskView `json:"tasks"`
}

func ids[T any](items []T, id func(T) string) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = id(it)
	}
	return out
}

func TestToolListAndAnnotations(t *testing.T) {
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
	readOnlyTools := []string{"initiative_list", "initiative_get", "milestone_list", "milestone_get"}
	writeTools := []string{"initiative_create", "initiative_update", "initiative_archive", "initiative_unarchive", "milestone_create", "milestone_update"}
	destructiveTools := []string{"initiative_delete", "milestone_delete"}
	banned := []*regexp.Regexp{regexp.MustCompile(`\bcards?\b`), regexp.MustCompile(`(?i)\bsprint\b`), regexp.MustCompile(`(?i)\bjira\b`), regexp.MustCompile(`(?i)\bdrift\b`)}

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
				t.Errorf("%s should be read-only", name)
			}
		case slices.Contains(writeTools, name):
			if a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint {
				t.Errorf("%s should be a non-destructive write: %+v", name, a)
			}
		default:
			if a.ReadOnlyHint || a.DestructiveHint == nil || !*a.DestructiveHint {
				t.Errorf("%s should be destructive: %+v", name, a)
			}
		}
	}
}

func TestInitiativeToolsParentCardAndSprint(t *testing.T) {
	t.Parallel()
	cs := connect(t, newTestService(t), "dev", Options{})
	c := decodeTool[createdInitiative](t, callTool(t, cs, "initiative_create", map[string]any{"title": "Alpha", "parent_card": "PROJ-123", "sprint": "Sprint 42"}))
	if c.ParentCard != "PROJ-123" || c.Sprint != "Sprint 42" {
		t.Fatalf("created = %+v", c)
	}

	u := decodeTool[service.InitiativeView](t, callTool(t, cs, "initiative_update", map[string]any{"id": "I-1", "sprint": "Sprint 43"}))
	if u.ParentCard != "PROJ-123" || u.Sprint != "Sprint 43" {
		t.Errorf("update with only the sprint = %+v", u)
	}
	u = decodeTool[service.InitiativeView](t, callTool(t, cs, "initiative_update", map[string]any{"id": "I-1", "title": "Beta"}))
	if u.ParentCard != "PROJ-123" || u.Sprint != "Sprint 43" {
		t.Errorf("update leaving both out = %+v", u)
	}
	u = decodeTool[service.InitiativeView](t, callTool(t, cs, "initiative_update", map[string]any{"id": "I-1", "parent_card": "", "sprint": ""}))
	if u.ParentCard != "" || u.Sprint != "" {
		t.Errorf("update with empty strings = %+v", u)
	}
	if g := decodeTool[service.InitiativeView](t, callTool(t, cs, "initiative_get", map[string]any{"id": "I-1"})); g.ParentCard != "" || g.Sprint != "" {
		t.Errorf("get after clearing = %+v", g)
	}
}

func TestInitiativeToolsLifecycle(t *testing.T) {
	t.Parallel()
	for _, confirm := range []bool{true, false} {
		cs := connect(t, newTestService(t), "dev", Options{ConfirmOutline: confirm})
		c := decodeTool[createdInitiative](t, callTool(t, cs, "initiative_create", map[string]any{"title": "Alpha", "brief": "the brief"}))
		if c.ID != "I-1" || c.Title != "Alpha" || c.Brief != "the brief" || c.Slug == "" || c.ConfirmOutline != confirm {
			t.Fatalf("confirm=%v: created %+v", confirm, c)
		}
	}

	cs := connect(t, newTestService(t), "dev", Options{})
	decodeTool[createdInitiative](t, callTool(t, cs, "initiative_create", map[string]any{"title": "Alpha", "brief": "the brief", "slug": "custom"}))
	if got := decodeTool[service.InitiativeView](t, callTool(t, cs, "initiative_get", map[string]any{"id": "I-1"})); got.Slug != "custom" || got.Title != "Alpha" {
		t.Errorf("get = %+v", got)
	}
	if l := decodeTool[idList](t, callTool(t, cs, "initiative_list", nil)); len(l.Initiatives) != 1 || l.Initiatives[0].ID != "I-1" {
		t.Errorf("list = %+v", l)
	}

	u := decodeTool[service.InitiativeView](t, callTool(t, cs, "initiative_update", map[string]any{"id": "I-1", "title": "Beta"}))
	if u.Title != "Beta" || u.Brief != "the brief" {
		t.Errorf("title-only update = %+v", u)
	}
	u = decodeTool[service.InitiativeView](t, callTool(t, cs, "initiative_update", map[string]any{"id": "I-1", "brief": "new brief"}))
	if u.Title != "Beta" || u.Brief != "new brief" {
		t.Errorf("brief-only update = %+v", u)
	}

	a := decodeTool[service.InitiativeView](t, callTool(t, cs, "initiative_archive", map[string]any{"id": "I-1"}))
	if a.ArchivedAt == "" {
		t.Errorf("archive = %+v", a)
	}
	if l := decodeTool[idList](t, callTool(t, cs, "initiative_list", nil)); len(l.Initiatives) != 0 {
		t.Errorf("archived initiative listed: %+v", l)
	}
	if l := decodeTool[idList](t, callTool(t, cs, "initiative_list", map[string]any{"include_archived": true})); len(l.Initiatives) != 1 {
		t.Errorf("include_archived list = %+v", l)
	}
	if un := decodeTool[service.InitiativeView](t, callTool(t, cs, "initiative_unarchive", map[string]any{"id": "I-1"})); un.ArchivedAt != "" {
		t.Errorf("unarchive = %+v", un)
	}
	d := decodeTool[service.DeleteView](t, callTool(t, cs, "initiative_delete", map[string]any{"id": "I-1"}))
	if d.ID != "I-1" || d.Kind != "initiative" {
		t.Errorf("delete = %+v", d)
	}
	if l := decodeTool[idList](t, callTool(t, cs, "initiative_list", map[string]any{"include_archived": true})); len(l.Initiatives) != 0 {
		t.Errorf("deleted initiative listed: %+v", l)
	}
}

func TestInitiativeArchivePromote(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc := newTestService(t)
	cs := connect(t, svc, "dev", Options{})
	for _, title := range []string{"One", "Two", "Three", "Four", "Five"} {
		if _, err := svc.CreateInitiative(ctx, service.InitiativeInput{Title: title}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.CreateDocument(ctx, service.DocumentInput{InitiativeID: 1, Kind: domain.DocDesign, Title: "Design doc", Body: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateDocument(ctx, service.DocumentInput{InitiativeID: 1, Kind: domain.DocBrief, Title: "Brief doc", Body: "x"}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int64{2, 3} {
		if _, err := svc.CreateDocument(ctx, service.DocumentInput{InitiativeID: n, Kind: domain.DocDesign, Title: "Design", Body: "x"}); err != nil {
			t.Fatal(err)
		}
	}

	wantToolError(t, cs, "initiative_archive", map[string]any{"id": "I-1"},
		"D-1", "D-2", "Design doc", "Brief doc", `promote: ["D-1"]`, `promote: "all"`, `promote: "none"`, "Ask the user")
	if v := decodeTool[service.InitiativeView](t, callTool(t, cs, "initiative_get", map[string]any{"id": "I-1"})); v.ArchivedAt != "" {
		t.Errorf("refused archive changed the initiative: %+v", v)
	}

	wantToolError(t, cs, "initiative_archive", map[string]any{"id": "I-2", "promote": []string{"all", "D-3"}}, "cannot be combined")
	wantToolError(t, cs, "initiative_archive", map[string]any{"id": "I-1", "promote": []string{"D-9"}}, "D-9")

	a := decodeTool[service.InitiativeView](t, callTool(t, cs, "initiative_archive", map[string]any{"id": "I-1", "promote": []string{"D-1"}}))
	if !slices.Equal(a.PromotedDocuments, []string{"D-1"}) {
		t.Errorf("promoted_documents = %v", a.PromotedDocuments)
	}
	if a := decodeTool[service.InitiativeView](t, callTool(t, cs, "initiative_archive", map[string]any{"id": "I-2", "promote": "all"})); !slices.Equal(a.PromotedDocuments, []string{"D-3"}) {
		t.Errorf("all: promoted_documents = %v", a.PromotedDocuments)
	}
	if a := decodeTool[service.InitiativeView](t, callTool(t, cs, "initiative_archive", map[string]any{"id": "I-3", "promote": "none"})); a.ArchivedAt == "" || len(a.PromotedDocuments) != 0 {
		t.Errorf("none: %+v", a)
	}

	for name, bad := range map[string]any{"number": 5, "object": map[string]any{"a": 1}} {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "initiative_archive", Arguments: map[string]any{"id": "I-4", "promote": bad}})
		var msg string
		switch {
		case err != nil:
			msg = err.Error()
		case res.IsError:
			msg = errText(res)
		default:
			t.Errorf("%s: promote accepted: %+v", name, res.StructuredContent)
			continue
		}
		if !strings.Contains(msg, "promote") {
			t.Errorf("%s: message %q does not mention promote", name, msg)
		}
	}
	if v := decodeTool[service.InitiativeView](t, callTool(t, cs, "initiative_get", map[string]any{"id": "I-4"})); v.ArchivedAt != "" {
		t.Errorf("rejected promote archived the initiative: %+v", v)
	}
}

func TestMilestoneToolsLifecycle(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc := newTestService(t)
	cs := connect(t, svc, "dev", Options{})
	for _, title := range []string{"Alpha", "Beta"} {
		callTool(t, cs, "initiative_create", map[string]any{"title": title})
	}

	m1 := decodeTool[service.MilestoneView](t, callTool(t, cs, "milestone_create", map[string]any{"initiative_id": "I-1", "title": "First", "description": "d1"}))
	if m1.ID != "M-1" || m1.InitiativeID != "I-1" || m1.Description != "d1" || m1.Position != 1 || len(m1.DependsOn) != 0 {
		t.Errorf("first = %+v", m1)
	}
	m2 := decodeTool[service.MilestoneView](t, callTool(t, cs, "milestone_create", map[string]any{"initiative_id": "I-1", "title": "Second", "depends_on": []string{"M-1"}}))
	if !slices.Equal(m2.DependsOn, []string{"M-1"}) {
		t.Errorf("second = %+v", m2)
	}
	m3 := decodeTool[service.MilestoneView](t, callTool(t, cs, "milestone_create", map[string]any{"initiative_id": "I-2", "title": "Third", "depends_on": []string{"M-1", "M-2"}, "slug": "third-slug"}))
	if m3.InitiativeID != "I-2" || m3.Slug != "third-slug" || !slices.Equal(m3.DependsOn, []string{"M-1", "M-2"}) {
		t.Errorf("third = %+v", m3)
	}

	for _, in := range []service.TaskInput{{MilestoneID: 1, Title: "B"}, {MilestoneID: 1, Title: "A"}, {MilestoneID: 1, Title: "First task", Position: 1}} {
		if _, err := svc.CreateTask(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.AddTaskNote(ctx, 1, domain.NoteGeneral, "a note"); err != nil {
		t.Fatal(err)
	}
	want, err := svc.ListTasks(ctx, service.TaskFilter{MilestoneID: 1})
	if err != nil {
		t.Fatal(err)
	}
	got := decodeTool[milestoneWithTasks](t, callTool(t, cs, "milestone_get", map[string]any{"id": "M-1"}))
	taskID := func(v service.TaskView) string { return v.ID }
	if len(got.Tasks) != 3 || !slices.Equal(ids(got.Tasks, taskID), ids(want, taskID)) {
		t.Errorf("tasks = %v, want loop order %v", ids(got.Tasks, taskID), ids(want, taskID))
	}
	for _, tk := range got.Tasks {
		if len(tk.Notes) != 0 {
			t.Errorf("task %s carries notes", tk.ID)
		}
	}
	if got.TaskCounts["PROPOSED"] != 3 {
		t.Errorf("task counts = %v", got.TaskCounts)
	}

	mid := func(v service.MilestoneView) string { return v.ID }
	if l := decodeTool[idList](t, callTool(t, cs, "milestone_list", nil)); len(l.Milestones) != 3 {
		t.Errorf("list = %v", ids(l.Milestones, mid))
	}
	if l := decodeTool[idList](t, callTool(t, cs, "milestone_list", map[string]any{"initiative_id": "I-2"})); !slices.Equal(ids(l.Milestones, mid), []string{"M-3"}) {
		t.Errorf("filtered list = %v", ids(l.Milestones, mid))
	}
	callTool(t, cs, "initiative_archive", map[string]any{"id": "I-2", "promote": "none"})
	if l := decodeTool[idList](t, callTool(t, cs, "milestone_list", nil)); len(l.Milestones) != 2 {
		t.Errorf("archived milestone listed: %v", ids(l.Milestones, mid))
	}
	if l := decodeTool[idList](t, callTool(t, cs, "milestone_list", map[string]any{"include_archived": true})); len(l.Milestones) != 3 {
		t.Errorf("include_archived list = %v", ids(l.Milestones, mid))
	}

	u := decodeTool[service.MilestoneView](t, callTool(t, cs, "milestone_update", map[string]any{"id": "M-2", "title": "Second!"}))
	if u.Title != "Second!" || !slices.Equal(u.DependsOn, []string{"M-1"}) {
		t.Errorf("title update = %+v", u)
	}
	u = decodeTool[service.MilestoneView](t, callTool(t, cs, "milestone_update", map[string]any{"id": "M-2", "description": "new desc"}))
	if u.Title != "Second!" || u.Description != "new desc" || !slices.Equal(u.DependsOn, []string{"M-1"}) {
		t.Errorf("description update = %+v", u)
	}
	u = decodeTool[service.MilestoneView](t, callTool(t, cs, "milestone_update", map[string]any{"id": "M-2", "position": 1}))
	if u.Position != 1 || u.Description != "new desc" {
		t.Errorf("position update = %+v", u)
	}
	u = decodeTool[service.MilestoneView](t, callTool(t, cs, "milestone_update", map[string]any{"id": "M-2", "depends_on": []string{}}))
	if len(u.DependsOn) != 0 {
		t.Errorf("empty depends_on did not clear: %+v", u)
	}
	u = decodeTool[service.MilestoneView](t, callTool(t, cs, "milestone_update", map[string]any{"id": "M-2", "depends_on": []string{"M-1"}}))
	if !slices.Equal(u.DependsOn, []string{"M-1"}) {
		t.Errorf("depends_on replace = %+v", u)
	}

	wantToolError(t, cs, "milestone_update", map[string]any{"id": "M-1", "depends_on": []string{"M-1"}}, "cannot depend on itself")
	wantToolError(t, cs, "milestone_update", map[string]any{"id": "M-1", "depends_on": []string{"M-99"}}, "M-99 does not exist")
	wantToolError(t, cs, "milestone_update", map[string]any{"id": "M-1", "depends_on": []string{"M-2"}}, "dependency cycle")
	wantToolError(t, cs, "milestone_create", map[string]any{"initiative_id": "I-1", "title": "X", "depends_on": []string{"nope"}}, "depends_on", "milestone ID")

	callTool(t, cs, "milestone_create", map[string]any{"initiative_id": "I-1", "title": "Fourth"})
	d := decodeTool[service.DeleteView](t, callTool(t, cs, "milestone_delete", map[string]any{"id": "M-4"}))
	if d.ID != "M-4" || d.Kind != "milestone" {
		t.Errorf("delete = %+v", d)
	}
	wantToolError(t, cs, "milestone_get", map[string]any{"id": "M-4"}, "not found")
}

func TestDeleteTools(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc := newTestService(t)
	cs := connect(t, svc, "dev", Options{})
	if _, err := svc.CreateInitiative(ctx, service.InitiativeInput{Title: "Alpha"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: 1, Title: "First"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateTask(ctx, service.TaskInput{MilestoneID: 1, Title: "Task"}); err != nil {
		t.Fatal(err)
	}

	const guidance = "ask the user before retrying with force"
	wantToolError(t, cs, "milestone_delete", map[string]any{"id": "M-1"}, guidance)
	wantToolError(t, cs, "initiative_delete", map[string]any{"id": "I-1"}, guidance)

	d := decodeTool[service.DeleteView](t, callTool(t, cs, "milestone_delete", map[string]any{"id": "M-1", "force": true}))
	if d.Deleted["tasks"] != 1 {
		t.Errorf("milestone delete counts = %v", d.Deleted)
	}
	if _, err := svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: 1, Title: "Second"}); err != nil {
		t.Fatal(err)
	}
	d = decodeTool[service.DeleteView](t, callTool(t, cs, "initiative_delete", map[string]any{"id": "I-1", "force": true}))
	if d.Deleted["milestones"] != 1 {
		t.Errorf("initiative delete counts = %v", d.Deleted)
	}
}

func TestToolErrors(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc := newTestService(t)
	cs := connect(t, svc, "dev", Options{})
	if _, err := svc.CreateInitiative(ctx, service.InitiativeInput{Title: "Alpha"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: 1, Title: "First"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateTask(ctx, service.TaskInput{MilestoneID: 1, Title: "Task"}); err != nil {
		t.Fatal(err)
	}

	const findIDs = "find valid IDs with initiative_list"
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"initiative_get", map[string]any{"id": "I-99"}},
		{"initiative_update", map[string]any{"id": "I-99", "title": "x"}},
		{"initiative_archive", map[string]any{"id": "I-99", "promote": "none"}},
		{"initiative_unarchive", map[string]any{"id": "I-99"}},
		{"initiative_delete", map[string]any{"id": "I-99"}},
		{"milestone_get", map[string]any{"id": "M-99"}},
		{"milestone_update", map[string]any{"id": "M-99", "title": "x"}},
		{"milestone_delete", map[string]any{"id": "M-99"}},
		{"milestone_create", map[string]any{"initiative_id": "I-99", "title": "x"}},
		{"milestone_list", map[string]any{"initiative_id": "I-99"}},
	} {
		wantToolError(t, cs, c.tool, c.args, findIDs)
	}

	wantToolError(t, cs, "milestone_get", map[string]any{"id": "T-1"}, `"T-1" is not a milestone ID`)
	wantToolError(t, cs, "milestone_delete", map[string]any{"id": "T-1"}, `"T-1" is not a milestone ID`)
	wantToolError(t, cs, "initiative_get", map[string]any{"id": "M-1"}, `"M-1" is not a initiative ID`)

	callTool(t, cs, "initiative_archive", map[string]any{"id": "I-1"})
	const unarchive = "unarchive it first"
	wantToolError(t, cs, "initiative_update", map[string]any{"id": "I-1", "title": "x"}, unarchive)
	wantToolError(t, cs, "milestone_create", map[string]any{"initiative_id": "I-1", "title": "x"}, unarchive)
	wantToolError(t, cs, "milestone_update", map[string]any{"id": "M-1", "title": "x"}, unarchive)
}

func TestInitiativeToolsCarrySource(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	issue := issuetracker.Issue{
		Ref:   issuetracker.Ref{Provider: "github", Namespace: "acme", Repository: "widgets", Number: 12},
		Title: "Add widgets", Body: "Make them.", State: issuetracker.StateOpen,
		URL: "https://github.com/acme/widgets/issues/12", Revision: "rev-1",
	}
	if _, err := svc.CreateInitiativeFromIssue(t.Context(), issue); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateInitiative(t.Context(), service.InitiativeInput{Title: "Plain"}); err != nil {
		t.Fatal(err)
	}
	cs := connect(t, svc, "dev", Options{})

	got := decodeTool[service.InitiativeView](t, callTool(t, cs, "initiative_get", map[string]any{"id": "I-1"}))
	if got.Source == nil || got.Source.Namespace != "acme" || got.Source.Repository != "widgets" || got.Source.Number != 12 ||
		got.Source.URL != issue.URL || got.Source.Drift {
		t.Errorf("get source = %+v", got.Source)
	}
	if plain := decodeTool[service.InitiativeView](t, callTool(t, cs, "initiative_get", map[string]any{"id": "I-2"})); plain.Source != nil {
		t.Errorf("plain get source = %+v, want none", plain.Source)
	}
	list := decodeTool[struct {
		Initiatives []service.InitiativeView `json:"initiatives"`
	}](t, callTool(t, cs, "initiative_list", map[string]any{}))
	if len(list.Initiatives) != 2 || list.Initiatives[0].Source == nil || list.Initiatives[0].Source.Number != 12 || list.Initiatives[1].Source != nil {
		t.Errorf("list = %+v", list.Initiatives)
	}
}
