package loop

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

func promptData(task service.TaskView) PromptData {
	return PromptData{
		Project:        "Demo",
		Server:         "ralph",
		Initiative:     Ref{ID: "I-1", Slug: "sso", Title: "Single sign-on"},
		Milestone:      Ref{ID: "M-1", Slug: "oidc-login", Title: "OIDC login"},
		Branch:         "ralph/oidc-login",
		Iteration:      2,
		MaxIterations:  50,
		StallThreshold: 3,
		CommitPerTask:  true,
		Task:           task,
	}
}

func baseTask() service.TaskView {
	return service.TaskView{ID: "T-7", Title: "Add login", Description: "Build the login page.", AcceptanceCriteria: "Users can sign in."}
}

func render(t *testing.T, e *env, data PromptData) string {
	t.Helper()
	out, err := RenderPrompt(e.cfg, e.dir, data)
	if err != nil {
		t.Fatalf("RenderPrompt: %v", err)
	}
	return out
}

func TestDefaultPromptRendersWithoutNotes(t *testing.T) {
	t.Parallel()
	out := render(t, newEnv(t), promptData(baseTask()))
	for _, want := range []string{"T-7 — Add login", "Build the login page.", "Users can sign in.", "Iteration 2 of at most 50.", "ralph/oidc-login", "After 3 consecutive"} {
		if !strings.Contains(out, want) {
			t.Errorf("prompt lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Notes from earlier work") {
		t.Errorf("prompt has a notes section:\n%s", out)
	}
}

func TestDefaultPromptRendersNotes(t *testing.T) {
	t.Parallel()
	task := baseTask()
	task.Notes = []service.NoteView{{Kind: "ITERATION", Body: "Wrote the handler."}}
	out := render(t, newEnv(t), promptData(task))
	for _, want := range []string{"### Notes from earlier work on this task", "- ITERATION: Wrote the handler."} {
		if !strings.Contains(out, want) {
			t.Errorf("prompt lacks %q:\n%s", want, out)
		}
	}
}

func TestDefaultPromptHasFastCheckGuidance(t *testing.T) {
	t.Parallel()
	out := render(t, newEnv(t), promptData(baseTask()))
	for _, want := range []string{"Keep the checks fast", "narrowest command", "Never mark", "`task_set_status` exactly once", "`ITERATION` note", "`task_create`"} {
		if !strings.Contains(out, want) {
			t.Errorf("prompt lacks %q:\n%s", want, out)
		}
	}
}

func TestDefaultPromptOtherWork(t *testing.T) {
	t.Parallel()
	shared := []string{
		"Take on other work only as",
		"A requirement or a genuine bug that needs no discussion or approval, and fits in this iteration",
		"fix it now, verify it, and say so with `task_add_note` (kind NOTE) on T-7.",
		"Something that needs discussion or approval, without which this task cannot be finished",
		"with a reason that states what has to be decided. Blocking is available to you for exactly this, and is better than deciding it yourself or working around it.",
		"add a note of kind SUGGESTION to T-7 with `task_add_note`, saying what, where and why. Create no task for it.",
		"a decision that blocks nothing",
	}
	milestone := []string{
		"Work M-1 requires that needs no discussion, but does not fit in this iteration",
		"create it with `task_create` in M-1 (it starts PROPOSED)",
		"This is the only case in which you create a task.",
		"a bug too big to fix now that the milestone does not require",
		"Never create one-off tasks, milestones or initiatives, or tasks in another milestone.",
	}
	oneOff := []string{
		"Work this task requires that needs no discussion, but does not fit in this iteration:** mark this task BLOCKED",
		"a bug too big to fix now that this task does not require",
		"Create no tasks, milestones or initiatives.",
	}
	for _, c := range []struct {
		name      string
		oneOff    bool
		want, bad []string
	}{
		{"milestone", false, milestone, []string{"Create no tasks,"}},
		{"one-off", true, oneOff, []string{"task_create", "another milestone", "M-1 requires"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			data := promptData(baseTask())
			data.OneOff = c.oneOff
			out := render(t, newEnv(t), data)
			flat := strings.Join(strings.Fields(out), " ")
			for _, want := range append(slices.Clone(shared), c.want...) {
				if !strings.Contains(flat, want) {
					t.Errorf("prompt lacks %q:\n%s", want, out)
				}
			}
			bads := []string{"If you discover additional work", "Implement only this task", "whether or not it is related to this task, and do not"}
			for _, bad := range append(bads, c.bad...) {
				if strings.Contains(flat, bad) {
					t.Errorf("prompt has %q:\n%s", bad, out)
				}
			}
		})
	}
}

func TestDefaultPromptNamesServer(t *testing.T) {
	t.Parallel()
	out := render(t, newEnv(t), promptData(baseTask()))
	if !strings.Contains(out, "the `ralph` MCP tools") {
		t.Errorf("prompt does not name the server:\n%s", out)
	}
}

func TestPlanCustomPromptTemplate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.task(t, "first", 0, domain.StatusTodo)
	if err := os.WriteFile(filepath.Join(e.dir, "mine.tmpl"), []byte("{{.Server}}|{{.Project}}|{{.Task.Title}}|{{.Iteration}}|{{.Branch}}"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.cfg.Loop.PromptTemplate = "mine.tmpl"

	plan, err := e.planner().Plan(t.Context(), e.mID)
	if err != nil {
		t.Fatal(err)
	}
	if want := "ralph|Demo|first|1|ralph/oidc-login"; plan.FirstPrompt != want {
		t.Errorf("FirstPrompt = %q", plan.FirstPrompt)
	}
}

func TestPromptTemplateErrors(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.cfg.Loop.PromptTemplate = "missing.tmpl"
	_, err := RenderPrompt(e.cfg, e.dir, promptData(baseTask()))
	if err == nil || !strings.Contains(err.Error(), "loop.prompt_template") || !strings.Contains(err.Error(), filepath.Join(e.dir, "missing.tmpl")) {
		t.Errorf("missing file: %v", err)
	}

	if err := os.WriteFile(filepath.Join(e.dir, "bad.tmpl"), []byte("{{.NoSuchField}}"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.cfg.Loop.PromptTemplate = "bad.tmpl"
	_, err = RenderPrompt(e.cfg, e.dir, promptData(baseTask()))
	if err == nil || !strings.Contains(err.Error(), "loop.prompt_template") || !strings.Contains(err.Error(), "NoSuchField") {
		t.Errorf("unknown field: %v", err)
	}

	if err := os.WriteFile(filepath.Join(e.dir, "broken.tmpl"), []byte("{{.Task"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.cfg.Loop.PromptTemplate = "broken.tmpl"
	_, err = RenderPrompt(e.cfg, e.dir, promptData(baseTask()))
	if err == nil || !strings.Contains(err.Error(), "loop.prompt_template") {
		t.Errorf("unparsable: %v", err)
	}
}
