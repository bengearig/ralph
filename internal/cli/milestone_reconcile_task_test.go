package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

// aheadOfRecord adds a commit to the one-off's branch, leaving main checked out.
func aheadOfRecord(e *mergeEnv) {
	e.t.Helper()
	e.git("switch", "--quiet", e.branch)
	if err := os.WriteFile(filepath.Join(e.rt.WorkDir, "extra.txt"), []byte("x\n"), 0o644); err != nil {
		e.t.Fatal(err)
	}
	e.git("add", "extra.txt")
	e.git("commit", "--quiet", "-m", "extra")
	e.git("switch", "--quiet", "main")
}

func TestReconcileTaskIDClean(t *testing.T) {
	t.Parallel()
	e := newMergeTaskEnv(t)
	out, err := e.run("milestone", "reconcile", "T-1")
	if err != nil {
		t.Fatalf("reconcile: %v\n%s", err, e.errOut)
	}
	mustContain(t, out, "T-1 branch "+e.branch+" is at its recorded head", "T-1")
	e.noHiddenIDs("output", out)
}

func TestReconcileTaskIDBranchMissingHint(t *testing.T) {
	t.Parallel()
	e := newMergeTaskEnv(t)
	e.git("branch", "-m", e.branch, "renamed")
	out, err := e.run("milestone", "reconcile", "T-1")
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v, want ErrNeedsHuman\n%s", err, out)
	}
	want := "run: " + names.Binary + " milestone reconcile T-1 --branch <name>"
	if !strings.Contains(err.Error(), want) {
		t.Errorf("err = %q, want it to contain %q", err, want)
	}
	e.noHiddenIDs("output", out)
	e.noHiddenIDs("error", err.Error())

	out = e.mustRun("milestone", "reconcile", "T-1", "--branch", "renamed")
	mustContain(t, out, "recorded branch renamed")
	e.noHiddenIDs("output", out)
}

func TestReconcileTaskIDAccept(t *testing.T) {
	t.Parallel()
	e := newMergeTaskEnv(t)
	aheadOfRecord(e)
	tip := e.git("rev-parse", e.branch)
	out, err := e.run("milestone", "reconcile", "T-1")
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v, want ErrNeedsHuman\n%s", err, out)
	}
	if want := "run: " + names.Binary + " milestone reconcile T-1 --accept"; !strings.Contains(err.Error(), want) {
		t.Errorf("err = %q, want it to contain %q", err, want)
	}
	e.noHiddenIDs("error", err.Error())

	out = e.mustRun("milestone", "reconcile", "T-1", "--accept")
	var task service.TaskView
	e.mustJSON(&task, "task", "show", "T-1")
	mustContain(t, out, "  accepted "+e.branch+" at "+tip[:12], "  T-1 commit "+task.Commit[:12])
	e.noHiddenIDs("output", out)
	e.mustRun("milestone", "reconcile", "T-1")
}

func TestReconcileTaskIDReopen(t *testing.T) {
	t.Parallel()
	e := newMergeTaskEnv(t)
	aheadOfRecord(e)
	out := e.mustRun("milestone", "reconcile", "T-1", "--reopen", "T-1", "--reason", "redo it", "--accept")
	mustContain(t, out, "  reopened T-1 (now TODO)\n")
	e.noHiddenIDs("output", out)
	var task service.TaskView
	e.mustJSON(&task, "task", "show", "T-1")
	if task.Status != "TODO" {
		t.Errorf("status = %s", task.Status)
	}
}

func TestReconcileTaskIDJSON(t *testing.T) {
	t.Parallel()
	e := newMergeTaskEnv(t)
	aheadOfRecord(e)
	out, err := e.run("--json", "milestone", "reconcile", "T-1", "--accept")
	if err != nil {
		t.Fatalf("reconcile: %v\n%s", err, e.errOut)
	}
	var res struct {
		Before struct {
			Milestone string `json:"milestone"`
		} `json:"before"`
		After *struct {
			Milestone string `json:"milestone"`
		} `json:"after"`
	}
	e.mustJSON(&res, "milestone", "reconcile", "T-1")
	if res.Before.Milestone != "T-1" || res.After != nil {
		t.Errorf("JSON = %+v", res)
	}
	e.noHiddenIDs("output", out)
	e.noHiddenIDs("second output", e.out.String())
}

func TestReconcileNoHiddenIDs(t *testing.T) {
	t.Parallel()
	e := newMergeTaskEnv(t)
	aheadOfRecord(e)
	for _, args := range [][]string{
		{"milestone", "reconcile", "T-1"},
		{"--json", "milestone", "reconcile", "T-1"},
		{"milestone", "reconcile", "T-1", "--reopen", "T-1", "--reason", "redo"},
		{"milestone", "reconcile", "T-1", "--branch", "missing"},
		{"milestone", "reconcile", "T-1", "--accept"},
	} {
		out, err := e.run(args...)
		e.noHiddenIDs(strings.Join(args, " ")+" output", out)
		if err != nil {
			e.noHiddenIDs(strings.Join(args, " ")+" error", err.Error())
		}
	}
	e.noHiddenIDs("error stream", e.errOut.String())
}

func TestReconcileTaskOfRealMilestoneRefused(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	_, err := e.run("milestone", "reconcile", "T-1")
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "M-1") {
		t.Errorf("err = %v, want ErrInvalid naming M-1", err)
	}
}

func TestReconcileHiddenMilestoneIDIsNotFound(t *testing.T) {
	t.Parallel()
	e := newMergeTaskEnv(t)
	for _, id := range []string{"M-2", "M-9"} {
		_, err := e.run("milestone", "reconcile", id)
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("reconcile %s: err = %v, want not found", id, err)
		}
	}
}
