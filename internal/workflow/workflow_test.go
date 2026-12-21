package workflow

import (
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

var update = flag.Bool("update", false, "rewrite testdata goldens")

func writeOrRead(t *testing.T, path, got string) (want string, ok bool) {
	t.Helper()
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return got, true
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test ./internal/workflow -update)", err)
	}
	return string(b), true
}

func TestRenderCommandMatchesGoldens(t *testing.T) {
	t.Parallel()
	ws := List()
	if len(ws) == 0 {
		t.Fatal("no workflows")
	}
	for _, w := range ws {
		got, err := RenderCommand(w.Name)
		if err != nil {
			t.Fatalf("%s: %v", w.Name, err)
		}
		path := filepath.Join("testdata", w.Name+".md")
		want, _ := writeOrRead(t, path, string(got))
		if string(got) != want {
			t.Errorf("%s: rendered command differs from %s (run go test ./internal/workflow -update)", w.Name, path)
		}
	}
	goldens, _ := filepath.Glob("testdata/*.md")
	goldens = slices.DeleteFunc(goldens, func(f string) bool { return strings.HasSuffix(f, ".neutral.md") })
	if len(goldens) != len(ws) {
		t.Errorf("%d goldens for %d workflows", len(goldens), len(ws))
	}
}

func TestNeutralSnapshots(t *testing.T) {
	t.Parallel()
	ws := List()
	for _, w := range ws {
		got, err := Render(w.Name, Data{Target: Neutral})
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join("testdata", w.Name+".neutral.md")
		want, _ := writeOrRead(t, path, got)
		if got != want {
			t.Errorf("%s: neutral rendering differs from %s (run go test ./internal/workflow -update)", w.Name, path)
		}
	}
	goldens, _ := filepath.Glob("testdata/*.neutral.md")
	if len(goldens) != len(ws) {
		t.Errorf("%d neutral goldens for %d workflows", len(goldens), len(ws))
	}
}

func TestListSortedWithMetadata(t *testing.T) {
	t.Parallel()
	var names []string
	for _, w := range List() {
		names = append(names, w.Name)
		if w.Description == "" || w.Argument == "" || w.ArgumentHint == "" || w.ArgumentDescription == "" {
			t.Errorf("%s: incomplete metadata %+v", w.Name, w)
		}
	}
	if want := []string{"articulate", "import", "receive", "reconcile", "search", "status"}; !slices.Equal(names, want) {
		t.Errorf("names = %v, want %v", names, want)
	}
}

func fixture(files map[string]string) fstest.MapFS {
	m := fstest.MapFS{}
	for name, content := range files {
		m["workflows/"+name+".md.tmpl"] = &fstest.MapFile{Data: []byte(content)}
	}
	return m
}

const validHeader = "---\ndescription: d\nargument: a\nargument-hint: \"<h>\"\nargument-description: ad\n---\n\n"

func TestLoadValidation(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		files map[string]string
		want  string
	}{
		"ok":              {map[string]string{"one": validHeader + "x {{args}} {{cmd \"one\"}} {{server}} {{binary}}"}, ""},
		"missing key":     {map[string]string{"one": "---\ndescription: d\nargument: a\nargument-hint: h\n---\nx"}, "missing key \"argument-description\""},
		"unknown key":     {map[string]string{"one": strings.Replace(validHeader, "---\n\n", "extra: 1\n---\n\n", 1)}, "unknown key \"extra\""},
		"duplicate key":   {map[string]string{"one": strings.Replace(validHeader, "---\n\n", "argument: b\n---\n\n", 1)}, "duplicate key"},
		"empty value":     {map[string]string{"one": strings.Replace(validHeader, "description: d", "description: ", 1)}, "empty value for \"description\""},
		"no header":       {map[string]string{"one": "body"}, "must start with"},
		"unclosed":        {map[string]string{"one": "---\ndescription: d"}, "not closed"},
		"missing cmd":     {map[string]string{"one": validHeader + "{{cmd \"nope\"}}"}, "unknown workflow \"nope\""},
		"bad template":    {map[string]string{"one": validHeader + "{{if}}"}, "workflow one"},
		"cmd to partial":  {map[string]string{"one": validHeader + "{{cmd \"_p\"}}", "_p": "{{define \"p\"}}x{{end}}"}, "unknown workflow \"_p\""},
		"partial allowed": {map[string]string{"one": validHeader + "{{template \"p\"}}", "_p": "{{define \"p\"}}x{{end}}"}, ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := load(fixture(c.files))
			switch {
			case c.want == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
				t.Fatalf("error = %v, want containing %q", err, c.want)
			}
		})
	}
}

func TestRenderErrors(t *testing.T) {
	t.Parallel()
	if _, err := Render("nope", Data{Target: Neutral}); err == nil {
		t.Error("unknown workflow: want error")
	}
	if _, err := Render("receive", Data{Target: "other"}); err == nil {
		t.Error("unknown target: want error")
	}
	if _, err := RenderCommand("nope"); err == nil {
		t.Error("unknown command: want error")
	}
}

func bothTargets(t *testing.T, name string) map[string]string {
	t.Helper()
	cmd, err := RenderCommand(name)
	if err != nil {
		t.Fatal(err)
	}
	neutral, err := Render(name, Data{Target: Neutral})
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{"claude_code": string(cmd), "neutral": neutral}
}

func TestNeutralRendering(t *testing.T) {
	t.Parallel()
	for _, w := range List() {
		out, err := Render(w.Name, Data{Target: Neutral})
		if err != nil {
			t.Fatalf("%s: %v", w.Name, err)
		}
		for _, bad := range []string{"EnterPlanMode", "ExitPlanMode", "$ARGUMENTS", "/ralph:", "slash command"} {
			if strings.Contains(out, bad) {
				t.Errorf("%s: neutral rendering contains %q", w.Name, bad)
			}
		}
		if !strings.Contains(out, noArgument) {
			t.Errorf("%s: empty argument not rendered as %q", w.Name, noArgument)
		}
		given, err := Render(w.Name, Data{Target: Neutral, Args: "UNIQUE-ARG-VALUE"})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(given, "UNIQUE-ARG-VALUE") {
			t.Errorf("%s: argument not substituted", w.Name)
		}
		cmd, err := RenderCommand(w.Name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(cmd), "MCP prompt") {
			t.Errorf("%s: Claude Code rendering contains %q", w.Name, "MCP prompt")
		}
	}
	for target, out := range bothTargets(t, "receive") {
		for _, want := range []string{"plan or approval mode", "structured question tool", "explicitly confirm", "apply nothing"} {
			if !strings.Contains(out, want) {
				t.Errorf("receive %s: lacks %q", target, want)
			}
		}
	}
}

func TestNamesComeFromConstants(t *testing.T) {
	t.Parallel()
	forbidden := []string{
		"Jira",
	}
	for _, w := range List() {
		for target, out := range bothTargets(t, w.Name) {
			for _, bad := range forbidden {
				if strings.Contains(out, bad) {
					t.Errorf("%s %s: contains %q", w.Name, target, bad)
				}
			}
		}
	}
	for target, out := range bothTargets(t, "search") {
		if !strings.Contains(out, "`ralph index`") {
			t.Errorf("search %s: lacks the binary name", target)
		}
	}
	for target, out := range bothTargets(t, "status") {
		if !strings.Contains(out, "`ralph` MCP tools") || !strings.Contains(out, "ralph loop --milestone") {
			t.Errorf("status %s: lacks the server or binary name", target)
		}
	}
	if out := bothTargets(t, "status")["claude_code"]; !strings.Contains(out, "`/ralph:articulate`") {
		t.Error("status claude_code: lacks the command namespace")
	}
}

func TestSearchWorkflowHasNoFallback(t *testing.T) {
	t.Parallel()
	for target, out := range bothTargets(t, "search") {
		flat := strings.Join(strings.Fields(out), " ")
		for _, want := range []string{"search fails with a clear error", "ralph index", "embeddings.provider", "keyword-only"} {
			if !strings.Contains(flat, want) {
				t.Errorf("%s: lacks %q", target, want)
			}
		}
		if strings.Contains(flat, "falls back") || strings.Contains(flat, "semantic search was unavailable") {
			t.Errorf("%s: describes a keyword fallback", target)
		}
	}
}

func TestArticulateNarrowCheckGuidance(t *testing.T) {
	t.Parallel()
	for target, out := range bothTargets(t, "articulate") {
		flat := strings.Join(strings.Fields(out), " ")
		for _, want := range []string{"names the narrowest command that proves the task", "not the whole suite", "only on the last task of a milestone", "milestone's final check"} {
			if !strings.Contains(flat, want) {
				t.Errorf("%s: lacks %q", target, want)
			}
		}
	}
}

func TestImportWorkflowContent(t *testing.T) {
	t.Parallel()
	w := slices.IndexFunc(List(), func(w Workflow) bool { return w.Name == "import" })
	if w < 0 {
		t.Fatal("import workflow missing")
	}
	got := List()[w]
	if got.Description != "RALPH import — integrate queued files into ralph's documents, resolving contradictions with you" ||
		got.Argument != "paths" ||
		got.ArgumentHint != `"[files or directories to queue first; empty works the existing queue]"` ||
		got.ArgumentDescription != "Optional files or directories to queue before working the queue." {
		t.Errorf("header = %+v", got)
	}
	for name, out := range bothTargets(t, "import") {
		for _, want := range []string{"import_queue", "import_list", "import_get", "import_resolve", "deferred", "preserve", "decision", "KICKBACK", "no deletes"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s rendering lacks %q", name, want)
			}
		}
	}
}

func TestImportWorkflowTrackerSection(t *testing.T) {
	t.Parallel()
	forbidden := []string{
		"TRACKER.md", "ralph-loop", "TODO.md", "TASKS.md", "PLAN.md", "Jira", "GitHub", "GitLab", "Linear",
		"Trello", "Asana", "Notion", "Azure DevOps", "Backlog", "Taskwarrior",
	}
	for name, out := range bothTargets(t, "import") {
		for _, want := range []string{
			"task_import", "initiative_create", "milestone_create", "confirm_outline", "PROPOSED",
			"never `IN_PROGRESS`", "Imported from <path>.", "imported as I-n", "use `PROPOSED` and say so",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("%s rendering lacks %q", name, want)
			}
		}
		for _, bad := range forbidden {
			if strings.Contains(strings.ToLower(out), strings.ToLower(bad)) {
				t.Errorf("%s rendering names the tool or file %q", name, bad)
			}
		}
	}
}

func TestImportWorkflowUsesNames(t *testing.T) {
	t.Parallel()
	for name, out := range bothTargets(t, "import") {
		if !strings.Contains(out, "ralph") {
			t.Errorf("%s: lacks the server or binary name", name)
		}
		for _, bad := range []string{"mcp__ralph__", "/ralph:", "parent_card"} {
			if strings.Contains(out, bad) {
				t.Errorf("%s: contains %q", name, bad)
			}
		}
		for _, mode := range []string{"EnterPlanMode", "ExitPlanMode"} {
			if has := strings.Contains(out, mode); has != (name == "claude_code") {
				t.Errorf("%s: contains %s = %v", name, mode, has)
			}
		}
	}
	if strings.Contains(bothTargets(t, "import")["neutral"], "$ARGUMENTS") {
		t.Error("neutral rendering contains $ARGUMENTS")
	}
}

func TestReconcileWorkflowContent(t *testing.T) {
	t.Parallel()
	w := slices.IndexFunc(List(), func(w Workflow) bool { return w.Name == "reconcile" })
	if w < 0 {
		t.Fatal("reconcile workflow missing")
	}
	got := List()[w]
	if got.Description != "RALPH reconcile — explain a milestone's branch drift and resolve it with your approval" ||
		got.Argument != "milestone" ||
		got.ArgumentHint != `"<milestone ID such as M-1>"` ||
		got.ArgumentDescription != "The milestone ID to reconcile, such as M-1" {
		t.Errorf("header = %+v", got)
	}
	for name, out := range bothTargets(t, "reconcile") {
		for _, want := range []string{
			"milestone_drift", "milestone_reconcile", "milestone_get", "task_get", "accept", "reopen", "approval",
			"branch_missing", "unrecorded", "diverged", "ahead", "ralph milestone reconcile",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("%s rendering lacks %q", name, want)
			}
		}
		for _, bad := range []string{"mcp__ralph__", "/ralph:", "parent_card", "Jira"} {
			if strings.Contains(out, bad) {
				t.Errorf("%s rendering contains %q", name, bad)
			}
		}
	}
}

func TestReconcileWorkflowApprovalPaths(t *testing.T) {
	t.Parallel()
	for name, out := range bothTargets(t, "reconcile") {
		for _, mode := range []string{"EnterPlanMode", "ExitPlanMode"} {
			if has := strings.Contains(out, mode); has != (name == "claude_code") {
				t.Errorf("%s: contains %s = %v", name, mode, has)
			}
		}
		if !strings.Contains(out, "Nothing is applied without the user's approval") {
			t.Errorf("%s: lacks the nothing-without-approval statement", name)
		}
	}
	if strings.Contains(bothTargets(t, "reconcile")["neutral"], "$ARGUMENTS") {
		t.Error("neutral rendering contains $ARGUMENTS")
	}
}

func TestReceiveTextMentionsParentCardAndSprint(t *testing.T) {
	t.Parallel()
	for target, out := range bothTargets(t, "receive") {
		flat := strings.Join(strings.Fields(out), " ")
		lower := strings.ToLower(flat)
		create, revise, ok := strings.Cut(lower, "## revising an initiative")
		if !ok {
			t.Fatalf("%s: no revising section", target)
		}
		for name, section := range map[string]string{"receive": create, "revise": revise} {
			for _, want := range []string{"`parent_card`", "`sprint`", "never guess"} {
				if !strings.Contains(section, want) {
					t.Errorf("%s: %s text lacks %q", target, name, want)
				}
			}
		}
		for _, want := range []string{"under PROJ-123", "in Sprint 42", "leave the parameter out", "`initiative_update`", "an empty string removes it"} {
			if !strings.Contains(flat, want) {
				t.Errorf("%s: lacks %q", target, want)
			}
		}
	}
}

func TestReceiveTextHasContinueMode(t *testing.T) {
	t.Parallel()
	for target, out := range bothTargets(t, "receive") {
		flat := strings.Join(strings.Fields(out), " ")
		for _, want := range []string{
			"call `initiative_get` and `milestone_list`",
			"An initiative that has no milestones already has its brief and no plan: **continue** it",
			"One that has milestones is revised",
			"## Continuing an initiative",
			"Do not call `initiative_create`, and do not change the brief",
		} {
			if !strings.Contains(flat, want) {
				t.Errorf("%s: lacks %q", target, want)
			}
		}
	}
}

func TestReceiveMetadataMentionsContinuing(t *testing.T) {
	t.Parallel()
	for _, w := range List() {
		if w.Name != "receive" {
			continue
		}
		for name, got := range map[string]string{"argument hint": w.ArgumentHint, "argument description": w.ArgumentDescription} {
			if !strings.Contains(got, "continue a received one") {
				t.Errorf("%s lacks the continue mention: %q", name, got)
			}
		}
	}
}

func TestReceiveContinueKeepsApprovalRule(t *testing.T) {
	t.Parallel()
	for target, out := range bothTargets(t, "receive") {
		flat := strings.Join(strings.Fields(out), " ")
		_, cont, ok := strings.Cut(flat, "## Continuing an initiative")
		if !ok {
			t.Fatalf("%s: no continuing section", target)
		}
		cont, _, _ = strings.Cut(cont, "## Revising an initiative")
		for _, want := range []string{"Follow steps 4 to 9", "approval rule of step 8", "`confirm_outline`", "approve changes before they are made"} {
			if !strings.Contains(cont, want) {
				t.Errorf("%s: continue section lacks %q", target, want)
			}
		}
		if !strings.Contains(flat, "Approval is needed if `confirm_outline` from step 3") {
			t.Errorf("%s: step 8 approval wording missing", target)
		}
	}
}

func TestReceiveTextSuggestsRefreshOnDrift(t *testing.T) {
	t.Parallel()
	for target, out := range bothTargets(t, "receive") {
		flat := strings.Join(strings.Fields(out), " ")
		_, revise, ok := strings.Cut(flat, "## Revising an initiative")
		if !ok {
			t.Fatalf("%s: no revising section", target)
		}
		for _, want := range []string{"`source refresh <ID>`", "`source accept <ID>`", "Never run either without the user's agreement"} {
			if !strings.Contains(revise, want) {
				t.Errorf("%s: revising section lacks %q", target, want)
			}
		}
	}
}

func TestReceiveOffersOneOff(t *testing.T) {
	t.Parallel()
	for target, out := range bothTargets(t, "receive") {
		flat := strings.Join(strings.Fields(out), " ")
		for _, want := range []string{
			"`task_quick`",
			"one-off",
			"quick bugfix",
			"loop --task <ID>",
			"create no initiative, milestone or document",
		} {
			if !strings.Contains(flat, want) {
				t.Errorf("%s: lacks %q", target, want)
			}
		}
	}
}
