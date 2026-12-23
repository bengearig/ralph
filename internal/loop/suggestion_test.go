package loop

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/executor"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

func (e *runEnv) note(t *testing.T, kind domain.NoteKind, body string) {
	t.Helper()
	id, _ := e.current(t)
	if _, err := e.svc.AddTaskNote(t.Context(), id, kind, body); err != nil {
		t.Fatal(err)
	}
}

func suggested(s []Suggestion) []string {
	out := []string{}
	for _, v := range s {
		out = append(out, v.Task+" "+v.Body)
	}
	return out
}

func wantSuggested(t *testing.T, out Outcome, want ...string) {
	t.Helper()
	if got := suggested(out.Suggestions); !slices.Equal(got, want) {
		t.Errorf("suggestions = %q, want %q", got, want)
	}
}

func TestRunReportsSuggestionsAsTheyHappen(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, nil)
	a := e.task(t, "alpha", 1, domain.StatusTodo)
	b := e.task(t, "beta", 2, domain.StatusTodo)

	var duringSecond string
	out, err := e.run(t, t.Context(), func(_ context.Context, call int, _ executor.Session) (harness.Result, error) {
		if call == 1 {
			e.note(t, domain.NoteGeneral, "not a suggestion")
			e.note(t, domain.NoteSuggestion, "cache the list\nin list.go")
		} else {
			duringSecond = e.out.String()
			e.note(t, domain.NoteSuggestion, "rename beta")
		}
		e.finishWithFile(t, call)
		return okResult, nil
	})
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, e.out.String())
	}
	wantSuggested(t, out, taskName(a)+" cache the list\nin list.go", taskName(b)+" rename beta")
	line := "◇ " + taskName(a) + " SUGGESTION: cache the list in list.go\n"
	if !strings.Contains(duringSecond, line) {
		t.Errorf("feed before the second session lacks %q:\n%s", line, duringSecond)
	}
	if got := strings.Count(e.out.String(), "SUGGESTION:"); got != 2 {
		t.Errorf("%d suggestion lines, want 2:\n%s", got, e.out.String())
	}
	if strings.Contains(e.out.String(), "not a suggestion") {
		t.Errorf("feed reports a NOTE:\n%s", e.out.String())
	}
	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if want := `"suggestions":[{"task":"` + taskName(a) + `","note":"N-`; !strings.Contains(string(data), want) {
		t.Errorf("outcome JSON lacks %q: %s", want, data)
	}
}

func TestRunWithoutSuggestionsHasAnEmptyList(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, nil)
	e.task(t, "alpha", 1, domain.StatusTodo)

	out, err := e.run(t, t.Context(), doneSession(e, t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"suggestions":[]`) {
		t.Errorf("outcome JSON = %s", data)
	}
}

func TestRunDoesNotRepeatSuggestions(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, nil)
	a := e.task(t, "alpha", 1, domain.StatusTodo)

	out, err := e.run(t, t.Context(), func(context.Context, int, executor.Session) (harness.Result, error) {
		e.note(t, domain.NoteSuggestion, "first run")
		e.setCurrent(t, domain.StatusBlocked, "which format?")
		return okResult, nil
	})
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("Run: %v", err)
	}
	wantSuggested(t, out, taskName(a)+" first run")

	if _, err := e.svc.SetTaskStatus(t.Context(), a, domain.StatusTodo, "decided"); err != nil {
		t.Fatal(err)
	}
	e.out.Reset()
	out, err = e.run(t, t.Context(), func(_ context.Context, call int, _ executor.Session) (harness.Result, error) {
		// The workspace counts calls across runs.
		if call == 2 {
			e.note(t, domain.NoteSuggestion, "second run")
			e.setCurrent(t, domain.StatusTodo, "more to do")
			return okResult, nil
		}
		e.finishWithFile(t, call)
		return okResult, nil
	})
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, e.out.String())
	}
	wantSuggested(t, out, taskName(a)+" second run")
	if strings.Contains(e.out.String(), "first run") || strings.Count(e.out.String(), "SUGGESTION:") != 1 {
		t.Errorf("feed repeats a suggestion:\n%s", e.out.String())
	}
}

func TestInterruptedRunKeepsSuggestions(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, nil)
	a := e.task(t, "alpha", 1, domain.StatusTodo)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	out, err := e.run(t, ctx, func(ctx context.Context, _ int, _ executor.Session) (harness.Result, error) {
		e.note(t, domain.NoteSuggestion, "before the stop")
		cancel()
		return harness.Result{}, ctx.Err()
	})
	if !errors.Is(err, context.Canceled) || out.StopReason != StopInterrupted {
		t.Fatalf("Run = %q, %v", out.StopReason, err)
	}
	wantSuggested(t, out, taskName(a)+" before the stop")
}

func TestRunWithoutToolsKeepsSuggestions(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, nil)
	a := e.task(t, "alpha", 1, domain.StatusTodo)

	out, err := e.run(t, t.Context(), func(context.Context, int, executor.Session) (harness.Result, error) {
		e.note(t, domain.NoteSuggestion, "noted")
		return harness.Result{}, harness.ErrToolsUnavailable
	})
	if !errors.Is(err, harness.ErrToolsUnavailable) {
		t.Fatalf("Run: %v", err)
	}
	wantSuggested(t, out, taskName(a)+" noted")
}

// noteFailer fails the next read of a task's notes after it is armed.
type noteFailer struct {
	store.Store
	armed bool
}

func (s *noteFailer) ListTaskNotes(ctx context.Context, taskID int64) ([]domain.TaskNote, error) {
	if s.armed {
		s.armed = false
		return nil, errors.New("disk on fire")
	}
	return s.Store.ListTaskNotes(ctx, taskID)
}

func TestRunWarnsWhenNotesCannotBeRead(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, nil)
	a := e.task(t, "alpha", 1, domain.StatusTodo)
	p, err := store.EnsureImplicitProject(t.Context(), e.st, "Demo")
	if err != nil {
		t.Fatal(err)
	}
	failer := &noteFailer{Store: e.st}
	e.svc, err = service.New(failer, service.Options{ProjectID: p.Project.ID, StallThreshold: e.cfg.Loop.StallThreshold})
	if err != nil {
		t.Fatal(err)
	}

	out, err := e.run(t, t.Context(), func(_ context.Context, call int, _ executor.Session) (harness.Result, error) {
		e.note(t, domain.NoteSuggestion, "unread")
		e.finishWithFile(t, call)
		failer.armed = true
		return okResult, nil
	})
	if err != nil || out.StopReason != StopCompleted {
		t.Fatalf("Run = %q, %v\n%s", out.StopReason, err, e.out.String())
	}
	wantSuggested(t, out)
	want := "! could not read the notes of " + taskName(a)
	if !strings.Contains(e.out.String(), want) || !strings.Contains(e.out.String(), "disk on fire") {
		t.Errorf("feed lacks the warning:\n%s", e.out.String())
	}
}

func TestWriteSuggestions(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	if err := WriteSuggestions(&b, nil); err != nil || b.Len() != 0 {
		t.Errorf("no suggestions wrote %q, %v", b.String(), err)
	}
	err := WriteSuggestions(&b, []Suggestion{{Task: "T-1", Body: "one\r\ntwo"}, {Task: "T-2", Body: "three"}})
	want := "Suggestions from this run. Nothing was created from them; go through them with the person:\n" +
		"  T-1: one\n    two\n  T-2: three\n"
	if err != nil || b.String() != want {
		t.Errorf("wrote %q, %v; want %q", b.String(), err, want)
	}
}
