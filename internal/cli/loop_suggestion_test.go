package cli

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/loop"
)

const suggestionHeader = "Suggestions from this run. Nothing was created from them; go through them with the person:\n"

// suggest makes each session add a suggestion naming its task, then finish it.
func (e *loopEnv) suggest() {
	e.fake.behave = func(ctx context.Context, id string) (harness.Result, error) {
		if err := e.addSuggestion(ctx, id); err != nil {
			return harness.Result{}, err
		}
		return harness.Result{Completed: true, Subtype: "success"}, e.fake.finish(ctx, id)
	}
}

func (e *loopEnv) addSuggestion(ctx context.Context, id string) error {
	return e.fake.exec(ctx, nil, "task", "note", id, "idea from "+id, "--kind", "suggestion")
}

func suggestionTasks(s []loop.Suggestion) []string {
	ids := []string{}
	for _, v := range s {
		ids = append(ids, v.Task+" "+v.Body)
	}
	return ids
}

func TestLoopListsSuggestions(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 2)
	e.fake.milestone = ""
	e.suggest()

	out, err := e.loop("--milestone", "M-1")
	if err != nil {
		t.Fatalf("loop: %v\n%s", err, e.errOut)
	}
	mustContain(t, out, "2 done", suggestionHeader+"  T-1: idea from T-1\n  T-2: idea from T-2\n")
	mustContain(t, e.errOut.String(), "◇ T-1 SUGGESTION: idea from T-1", "◇ T-2 SUGGESTION: idea from T-2")
	if n := len(e.tasks()); n != 2 {
		t.Errorf("%d tasks, want 2", n)
	}
	mustContain(t, e.mustRun("task", "show", "T-1"), "SUGGESTION", "idea from T-1")

	// A later run lists only its own.
	e.addTask("M-1", "task 3")
	out, err = e.loop("--milestone", "M-1", "--json")
	if err != nil {
		t.Fatalf("second loop: %v\n%s", err, e.errOut)
	}
	var o loop.Outcome
	if err := json.Unmarshal([]byte(out), &o); err != nil {
		t.Fatalf("JSON %q: %v", out, err)
	}
	if got, want := suggestionTasks(o.Suggestions), []string{"T-3 idea from T-3"}; !slices.Equal(got, want) {
		t.Errorf("suggestions = %q, want %q", got, want)
	}
}

func TestLoopBlockedRunListsSuggestions(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 1)
	e.fake.behave = func(ctx context.Context, id string) (harness.Result, error) {
		if err := e.addSuggestion(ctx, id); err != nil {
			return harness.Result{}, err
		}
		return harness.Result{Completed: true, Subtype: "success"}, e.fake.exec(ctx, nil, "task", "status", id, "BLOCKED", "--reason", "stuck")
	}

	out, err := e.loop("--milestone", "M-1")
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v", err)
	}
	mustContain(t, out, suggestionHeader, "  T-1: idea from T-1\n")
}

func TestLoopInterruptedRunListsSuggestions(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.fake.behave = func(ctx context.Context, id string) (harness.Result, error) {
		if err := e.addSuggestion(ctx, id); err != nil {
			return harness.Result{}, err
		}
		cancel()
		return harness.Result{}, ctx.Err()
	}
	e.out.Reset()
	err := Execute(ctx, e.rt, []string{"loop", "--milestone", "M-1"})
	if !errors.Is(err, errs.ErrInterrupted) {
		t.Fatalf("err = %v", err)
	}
	mustContain(t, e.out.String(), suggestionHeader, "  T-1: idea from T-1\n")
}

func TestLoopTaskListsSuggestions(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 0)
	id := e.oneOff("Fix login")
	e.fake.milestone = ""
	e.suggest()

	out, err := e.loop("--task", id)
	if err != nil {
		t.Fatalf("loop: %v\n%s", err, e.errOut)
	}
	mustContain(t, out, suggestionHeader, "  "+id+": idea from "+id+"\n")
	e.noHiddenIDs("output", out)
}

func TestLoopInitiativeListsSuggestions(t *testing.T) {
	t.Parallel()
	e := newChainEnv(t, 1)
	e.addMilestone("Second", "M-1")
	e.suggest()

	out, err := e.loop("--initiative", "I-1")
	if err != nil {
		t.Fatalf("loop: %v\n%s", err, e.errOut)
	}
	mustContain(t, out, suggestionHeader+"  T-1: idea from T-1\n")
	if strings.Contains(out, "idea from T-2") {
		t.Errorf("a milestone that did not run has a suggestion:\n%s", out)
	}
}

func TestLoopMergeListsSuggestionsOfEveryMilestone(t *testing.T) {
	t.Parallel()
	for _, asJSON := range []bool{false, true} {
		name := "text"
		if asJSON {
			name = "json"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newChainEnv(t, 1)
			e.addMilestone("Second", "M-1")
			e.suggest()

			if !asJSON {
				out, err := e.chain()
				if err != nil {
					t.Fatalf("chain: %v\n%s", err, e.errOut)
				}
				mustContain(t, out, "is complete", suggestionHeader+"  T-1: idea from T-1\n  T-2: idea from T-2\n")
				if n := strings.Count(out, suggestionHeader); n != 1 {
					t.Errorf("%d lists, want 1:\n%s", n, out)
				}
				return
			}
			doc, err := e.chainJSON()
			if err != nil {
				t.Fatalf("chain: %v\n%s", err, e.errOut)
			}
			if got, want := suggestionTasks(doc.Suggestions), []string{"T-1 idea from T-1", "T-2 idea from T-2"}; !slices.Equal(got, want) {
				t.Errorf("suggestions = %q, want %q", got, want)
			}
			if strings.Contains(e.errOut.String(), suggestionHeader) {
				t.Errorf("--json also wrote the text list:\n%s", e.errOut)
			}
		})
	}
}

func TestLoopMergeStoppedRunListsSuggestions(t *testing.T) {
	t.Parallel()
	e := newChainEnv(t, 1)
	e.addMilestone("Second", "M-1")
	e.fake.behave = func(ctx context.Context, id string) (harness.Result, error) {
		if err := e.addSuggestion(ctx, id); err != nil {
			return harness.Result{}, err
		}
		if id == "T-2" {
			return harness.Result{Completed: true, Subtype: "success"}, e.fake.exec(ctx, nil, "task", "status", id, "BLOCKED", "--reason", "stuck")
		}
		return harness.Result{Completed: true, Subtype: "success"}, e.fake.finish(ctx, id)
	}

	out, err := e.chain()
	assertStopped(t, err, "M-2 stopped", "stuck")
	mustContain(t, out, suggestionHeader+"  T-1: idea from T-1\n  T-2: idea from T-2\n")
}
