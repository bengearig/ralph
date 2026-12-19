package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

// newTaskEnv is a project with initiative I-1 and milestone M-1.
func newTaskEnv(t *testing.T) *planEnv {
	t.Helper()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Plan")
	e.mustRun("milestone", "create", "I-1", "Work")
	return e
}

func TestTaskLifecycle(t *testing.T) {
	t.Parallel()
	e := newTaskEnv(t)

	var v service.TaskView
	e.mustJSON(&v, "task", "create", "M-1", "First")
	if v.ID != "T-1" || v.Status != "PROPOSED" || v.MilestoneID != "M-1" || v.Title != "First" {
		t.Errorf("created = %+v", v)
	}
	out := e.mustRun("task", "create", "1", "Second", "--description", "d2", "--criteria", "c2")
	if !strings.Contains(out, "T-2") || !strings.Contains(out, "PROPOSED") {
		t.Errorf("create output = %q", out)
	}

	out = e.mustRun("task", "show", "T-1")
	for _, want := range []string{"T-1", "First", "PROPOSED", "TODO, CANCELLED"} {
		if !strings.Contains(out, want) {
			t.Errorf("show output %q lacks %q", out, want)
		}
	}
	e.mustJSON(&v, "task", "show", "T-1")
	if v.ID != "T-1" || len(v.AllowedNext) != 2 {
		t.Errorf("shown = %+v", v)
	}

	e.mustJSON(&v, "task", "update", "T-1", "--title", "First!", "--description", "do it")
	if v.Title != "First!" || v.Description != "do it" || v.AcceptanceCriteria != "" {
		t.Errorf("updated = %+v", v)
	}
	if out := e.mustRun("task", "update", "T-1", "--criteria", "works"); !strings.Contains(out, "works") {
		t.Errorf("update output = %q", out)
	}
	e.mustJSON(&v, "task", "update", "T-1", "--position", "3")
	if v.Position != 3 {
		t.Errorf("updated = %+v", v)
	}
	if _, err := e.run("task", "update", "T-1"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("update without flags: err = %v, want ErrInvalid", err)
	}

	var list []service.TaskView
	e.mustJSON(&list, "task", "list", "--milestone", "M-1")
	if len(list) != 2 || list[0].ID != "T-2" || list[1].ID != "T-1" {
		t.Errorf("list = %+v", list)
	}
	if out := e.mustRun("task", "list", "--initiative", "I-1"); !strings.Contains(out, "First!") || !strings.Contains(out, "Second") {
		t.Errorf("list output = %q", out)
	}
	e.mustJSON(&list, "task", "list", "--status", "todo,done")
	if len(list) != 0 {
		t.Errorf("list = %+v, want none", list)
	}
	e.mustJSON(&list, "task", "list", "--milestone", "1", "--status", "proposed")
	if len(list) != 2 {
		t.Errorf("list = %+v", list)
	}

	e.mustRun("task", "update", "T-1", "--criteria", "")
	_, err := e.run("task", "status", "T-1", "TODO", "--reason", "ready")
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "acceptance criteria") {
		t.Fatalf("err = %v, want the missing criteria", err)
	}
	e.mustRun("task", "update", "T-1", "--criteria", "works")
	e.mustJSON(&v, "task", "status", "T-1", "TODO", "--reason", "ready")
	if v.Status != "TODO" || len(v.Notes) != 1 || !strings.Contains(v.Notes[0].Body, "ready") {
		t.Errorf("todo = %+v", v)
	}
	if out := e.mustRun("task", "status", "T-1", "IN_PROGRESS"); !strings.Contains(out, "IN_PROGRESS") {
		t.Errorf("status output = %q", out)
	}
	e.mustJSON(&v, "task", "status", "T-1", "DONE", "--reason", "finished")
	if v.Status != "DONE" || len(v.AllowedNext) != 0 {
		t.Errorf("done = %+v", v)
	}
	e.mustJSON(&list, "task", "list", "--status", "DONE")
	if len(list) != 1 || list[0].ID != "T-1" {
		t.Errorf("list = %+v", list)
	}
	if _, err := e.run("task", "update", "T-1", "--title", "x"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("update of a DONE task: err = %v, want ErrInvalid", err)
	}
}

func TestTaskNext(t *testing.T) {
	t.Parallel()
	e := newTaskEnv(t)

	if out := e.mustRun("task", "next", "M-1"); strings.TrimSpace(out) != "nothing to do" {
		t.Errorf("output = %q", out)
	}
	if out := e.mustRun("task", "next", "M-1", "--json"); strings.TrimSpace(out) != "null" {
		t.Errorf("json output = %q", out)
	}

	for _, title := range []string{"A", "B", "C"} {
		e.mustRun("task", "create", "M-1", title, "--description", "d", "--criteria", "c")
	}
	e.mustRun("task", "status", "T-2", "TODO")
	e.mustRun("task", "status", "T-3", "TODO")
	var v service.TaskView
	e.mustJSON(&v, "task", "next", "M-1")
	if v.ID != "T-2" {
		t.Errorf("next = %+v, want T-2", v)
	}
	e.mustRun("task", "status", "T-3", "IN_PROGRESS")
	if out := e.mustRun("task", "next", "1"); !strings.Contains(out, "T-3") {
		t.Errorf("output = %q, want the IN_PROGRESS task first", out)
	}
}

func TestTaskStatusErrors(t *testing.T) {
	t.Parallel()
	e := newTaskEnv(t)
	e.mustRun("task", "create", "M-1", "A", "--description", "d", "--criteria", "c")

	tests := []struct {
		name string
		args []string
		want string
	}{
		{"bad status", []string{"task", "status", "T-1", "SOON"}, "unknown status"},
		{"disallowed transition", []string{"task", "status", "T-1", "DONE"}, "PROPOSED"},
	}
	for _, tc := range tests {
		_, err := e.run(tc.args...)
		if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want ErrInvalid mentioning %q", tc.name, err, tc.want)
		}
	}

	e.mustRun("task", "status", "T-1", "TODO")
	e.mustRun("task", "status", "T-1", "IN_PROGRESS")
	if _, err := e.run("task", "status", "T-1", "BLOCKED"); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "reason") {
		t.Errorf("blocked without reason: err = %v, want ErrInvalid mentioning a reason", err)
	}

	var v service.TaskView
	e.mustJSON(&v, "task", "status", "T-1", "tOdO")
	if v.Status != "TODO" {
		t.Errorf("status = %q, want TODO", v.Status)
	}
	e.mustJSON(&v, "task", "status", "1", "in_progress")
	if v.Status != "IN_PROGRESS" {
		t.Errorf("status = %q, want IN_PROGRESS", v.Status)
	}
	e.mustJSON(&v, "task", "status", "T-1", "Blocked", "--reason", "waiting")
	if v.Status != "BLOCKED" || v.BlockedReason != "waiting" {
		t.Errorf("blocked = %+v", v)
	}
}

func TestTaskStallStatute(t *testing.T) {
	t.Parallel()
	e := newTaskEnv(t)
	cfg := filepath.Join(e.rt.WorkDir, names.ProjectDir, "config.yaml")
	if err := os.WriteFile(cfg, []byte("loop:\n  stall_threshold: 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.mustRun("task", "create", "M-1", "A", "--description", "d", "--criteria", "c")
	e.mustRun("task", "status", "T-1", "TODO")

	e.mustRun("task", "status", "T-1", "IN_PROGRESS")
	e.mustRun("task", "status", "T-1", "TODO", "--reason", "first failure")
	if e.errOut.Len() != 0 {
		t.Errorf("stderr = %q, want empty before the threshold", e.errOut.String())
	}
	e.mustRun("task", "status", "T-1", "IN_PROGRESS")
	out := e.mustRun("task", "status", "T-1", "TODO", "--reason", "second failure")
	if !strings.Contains(out, "BLOCKED") || !strings.Contains(e.errOut.String(), "Stall Statute") {
		t.Errorf("stdout = %q, stderr = %q", out, e.errOut.String())
	}
	var v service.TaskView
	e.mustJSON(&v, "task", "show", "T-1")
	if v.Status != "BLOCKED" || !strings.Contains(v.BlockedReason, "Stall Statute") {
		t.Errorf("task = %+v", v)
	}
}

func TestTaskIDKinds(t *testing.T) {
	t.Parallel()
	e := newTaskEnv(t)
	e.mustRun("task", "create", "M-1", "A")

	_, err := e.run("task", "show", "M-1")
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "task ID") {
		t.Errorf("err = %v, want a task ID kind mismatch", err)
	}
	_, err = e.run("task", "create", "T-1", "X")
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "milestone ID") {
		t.Errorf("err = %v, want a milestone ID kind mismatch", err)
	}
	if _, err := e.run("task", "list", "--milestone", "I-1"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("err = %v, want ErrInvalid", err)
	}
	if _, err := e.run("task", "show", "9"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
	if out := e.mustRun("task", "show", "1"); !strings.Contains(out, "T-1") {
		t.Errorf("output = %q", out)
	}
	if out := e.mustRun("task", "next", "1"); !strings.Contains(out, "nothing to do") {
		t.Errorf("output = %q", out)
	}
}
