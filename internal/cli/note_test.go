package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

func TestTaskNote(t *testing.T) {
	t.Parallel()
	e := newTaskEnv(t)
	e.mustRun("task", "create", "M-1", "A")

	var v service.TaskView
	e.mustJSON(&v, "task", "note", "T-1", "plain note")
	if len(v.Notes) != 1 || v.Notes[0].ID != "N-1" || v.Notes[0].Kind != "NOTE" || v.Notes[0].Body != "plain note" {
		t.Errorf("notes = %+v", v.Notes)
	}
	e.mustJSON(&v, "task", "note", "1", "careful", "--kind", "kickback")
	if len(v.Notes) != 2 || v.Notes[1].ID != "N-2" || v.Notes[1].Kind != "KICKBACK" {
		t.Errorf("notes = %+v", v.Notes)
	}
	out := e.mustRun("task", "note", "T-1", "third", "--kind", "ITERATION")
	if !strings.Contains(out, "N-3") || !strings.Contains(out, "ITERATION") {
		t.Errorf("note output = %q", out)
	}

	out = e.mustRun("task", "show", "T-1")
	last := -1
	for _, want := range []string{"N-1", "plain note", "N-2", "careful", "N-3", "third"} {
		i := strings.Index(out, want)
		if i <= last {
			t.Fatalf("show output %q: %q missing or out of order", out, want)
		}
		last = i
	}

	for name, args := range map[string][]string{
		"blank text":   {"task", "note", "T-1", "   "},
		"unknown kind": {"task", "note", "T-1", "text", "--kind", "SHOUT"},
		"note ID":      {"task", "note", "N-1", "text"},
	} {
		if _, err := e.run(args...); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	e.mustJSON(&v, "task", "show", "T-1")
	if len(v.Notes) != 3 {
		t.Errorf("notes = %+v, want the failed notes not added", v.Notes)
	}
}

func TestTaskAndNoteDelete(t *testing.T) {
	t.Parallel()
	e := newTaskEnv(t)
	e.mustRun("task", "create", "M-1", "A", "--description", "d", "--criteria", "c")
	e.mustRun("task", "status", "T-1", "TODO")
	e.mustRun("task", "status", "T-1", "IN_PROGRESS")
	e.mustRun("task", "status", "T-1", "DONE", "--reason", "finished")
	e.mustRun("task", "note", "T-1", "keep me")
	e.mustRun("task", "note", "T-1", "drop me")

	_, err := e.run("task", "delete", "T-1", "--yes")
	if !errors.Is(err, service.ErrNeedsForce) || !strings.Contains(err.Error(), "pass --force") {
		t.Fatalf("err = %v, want the needs-force message with the hint", err)
	}

	out := e.mustRun("task", "delete", "T-1", "--force", "--dry-run")
	if !strings.Contains(out, "Would delete T-1") {
		t.Errorf("dry-run output = %q", out)
	}
	var list []service.TaskView
	e.mustJSON(&list, "task", "list")
	if len(list) != 1 {
		t.Errorf("tasks = %+v, want the dry run to delete nothing", list)
	}

	var notes service.TaskView
	e.mustJSON(&notes, "task", "show", "T-1")
	drop := notes.Notes[len(notes.Notes)-1]
	if drop.Body != "drop me" {
		t.Fatalf("last note = %+v", drop)
	}
	out = e.mustRun("note", "delete", drop.ID, "--dry-run")
	if !strings.Contains(out, "Would delete "+drop.ID) {
		t.Errorf("dry-run output = %q", out)
	}
	e.mustJSON(&notes, "task", "show", "T-1")
	if len(notes.Notes) != 3 {
		t.Errorf("notes = %+v, want the dry run to delete nothing", notes.Notes)
	}

	var deleted service.DeleteView
	e.mustJSON(&deleted, "note", "delete", drop.ID, "--yes")
	if deleted.ID != drop.ID || deleted.Kind != "note" {
		t.Errorf("deleted = %+v", deleted)
	}
	e.mustJSON(&notes, "task", "show", "T-1")
	if len(notes.Notes) != 2 || notes.Notes[1].Body != "keep me" {
		t.Errorf("notes = %+v, want the other notes kept", notes.Notes)
	}
	if _, err := e.run("note", "delete", drop.ID, "--yes"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("second delete: err = %v, want ErrNotFound", err)
	}
	if _, err := e.run("note", "delete", "T-1", "--yes"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("task ID: err = %v, want ErrInvalid", err)
	}

	out = e.mustRun("task", "delete", "T-1", "--force", "--yes")
	if !strings.Contains(out, "Deleted T-1") {
		t.Errorf("delete output = %q", out)
	}
	e.mustJSON(&list, "task", "list")
	if len(list) != 0 {
		t.Errorf("tasks = %+v", list)
	}
}
