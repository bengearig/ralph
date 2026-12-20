package cli

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

func TestMilestoneLifecycle(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Plan")

	var m1, m2 service.MilestoneView
	e.mustJSON(&m1, "milestone", "create", "I-1", "Base", "--description", "the base")
	if m1.ID != "M-1" || m1.InitiativeID != "I-1" || m1.Status == "" || m1.Description != "the base" {
		t.Errorf("m1 = %+v", m1)
	}
	e.mustJSON(&m2, "milestone", "create", "I-1", "Next", "--depends-on", "M-1", "--slug", "next")
	if m2.ID != "M-2" || m2.Slug != "next" || len(m2.DependsOn) != 1 || m2.DependsOn[0] != "M-1" || m2.Position <= m1.Position {
		t.Errorf("m2 = %+v", m2)
	}
	out := e.mustRun("milestone", "create", "1", "Third")
	if !strings.Contains(out, "M-3") || !strings.Contains(out, "Third") {
		t.Errorf("create output = %q", out)
	}

	var list []service.MilestoneView
	e.mustJSON(&list, "milestone", "list", "--initiative", "I-1")
	if len(list) != 3 || list[1].ID != "M-2" || list[1].DependsOn[0] != "M-1" {
		t.Errorf("list = %+v", list)
	}
	if out := e.mustRun("milestone", "list"); !strings.Contains(out, "Next") || !strings.Contains(out, "M-1") {
		t.Errorf("list output = %q", out)
	}

	if _, err := e.service().CreateTask(context.Background(), service.TaskInput{MilestoneID: 2, Title: "A task"}); err != nil {
		t.Fatal(err)
	}
	out = e.mustRun("milestone", "show", "M-2")
	for _, want := range []string{"Next", "T-1", "A task", "M-1"} {
		if !strings.Contains(out, want) {
			t.Errorf("show output %q lacks %q", out, want)
		}
	}
	var detail struct {
		service.MilestoneView
		Tasks []service.TaskView `json:"tasks"`
	}
	e.mustJSON(&detail, "milestone", "show", "M-2")
	if detail.ID != "M-2" || len(detail.Tasks) != 1 || detail.Tasks[0].ID != "T-1" || detail.TaskCounts["PROPOSED"] != 1 {
		t.Errorf("detail = %+v", detail)
	}

	var updated service.MilestoneView
	e.mustJSON(&updated, "milestone", "update", "M-2", "--position", "7", "--depends-on", "")
	if updated.Position != 7 || len(updated.DependsOn) != 0 || updated.Title != "Next" {
		t.Errorf("updated = %+v", updated)
	}
	e.mustJSON(&updated, "milestone", "update", "M-3", "--depends-on", "M-1,M-2")
	if len(updated.DependsOn) != 2 {
		t.Errorf("updated = %+v", updated)
	}
	e.mustJSON(&updated, "milestone", "update", "M-3", "--title", "Third!", "--no-depends-on")
	if updated.Title != "Third!" || len(updated.DependsOn) != 0 {
		t.Errorf("updated = %+v", updated)
	}
	if _, err := e.run("milestone", "update", "M-3"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("update without flags: err = %v, want ErrInvalid", err)
	}

	var deleted service.DeleteView
	e.mustJSON(&deleted, "milestone", "delete", "M-1", "--yes")
	if deleted.ID != "M-1" || deleted.Kind != "milestone" {
		t.Errorf("deleted = %+v", deleted)
	}
	e.mustJSON(&list, "milestone", "list")
	if len(list) != 2 {
		t.Errorf("list after delete = %+v", list)
	}
}

func TestMilestoneErrors(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Plan")
	e.mustRun("milestone", "create", "I-1", "One")
	e.mustRun("milestone", "create", "I-1", "Two", "--depends-on", "M-1")

	tests := []struct {
		name string
		args []string
		is   error
		want string
	}{
		{"unknown initiative", []string{"milestone", "create", "I-9", "X"}, store.ErrNotFound, "initiative 9"},
		{"unknown milestone", []string{"milestone", "show", "M-9"}, store.ErrNotFound, "milestone 9"},
		{"missing dependency", []string{"milestone", "create", "I-1", "X", "--depends-on", "M-9"}, domain.ErrInvalid, "M-9"},
		{"self dependency", []string{"milestone", "update", "M-1", "--depends-on", "M-1"}, domain.ErrInvalid, "itself"},
		{"cycle", []string{"milestone", "update", "M-1", "--depends-on", "M-2"}, domain.ErrInvalid, "cycle"},
		{"task ID for a milestone", []string{"milestone", "show", "T-1"}, domain.ErrInvalid, "milestone ID"},
		{"milestone ID for an initiative", []string{"milestone", "list", "--initiative", "M-1"}, domain.ErrInvalid, "initiative ID"},
		{"task ID as dependency", []string{"milestone", "create", "I-1", "X", "--depends-on", "T-1"}, domain.ErrInvalid, "milestone ID"},
	}
	for _, tc := range tests {
		_, err := e.run(tc.args...)
		if !errors.Is(err, tc.is) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %v mentioning %q", tc.name, err, tc.is, tc.want)
		}
	}
}

func TestDeleteFlow(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Doomed")
	e.mustRun("milestone", "create", "I-1", "Child")

	_, err := e.run("initiative", "delete", "I-1", "--yes")
	if !errors.Is(err, service.ErrNeedsForce) || !strings.Contains(err.Error(), "pass --force") ||
		!strings.Contains(err.Error(), "1 milestone") {
		t.Fatalf("err = %v, want the needs-force message with the --force hint", err)
	}

	_, err = e.run("initiative", "delete", "I-1", "--force")
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("err = %v, want a refusal mentioning --yes", err)
	}
	assertInitiativeCount(t, e, 1)

	out := e.mustRun("initiative", "delete", "I-1", "--force", "--dry-run")
	if !strings.Contains(out, "Would delete I-1") || !strings.Contains(out, "1 milestones") {
		t.Errorf("dry-run output = %q", out)
	}
	assertInitiativeCount(t, e, 1)

	out = e.mustRun("initiative", "delete", "I-1", "--force", "--yes")
	if !strings.Contains(out, "Deleted I-1") || !strings.Contains(out, "1 milestones") {
		t.Errorf("delete output = %q", out)
	}
	assertInitiativeCount(t, e, 0)
	if _, err := e.run("initiative", "show", "I-1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("show after delete: err = %v, want ErrNotFound", err)
	}
}

func TestDeleteFlowDependents(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Plan")
	e.mustRun("milestone", "create", "I-1", "One")
	e.mustRun("milestone", "create", "I-1", "Two", "--depends-on", "M-1")

	_, err := e.run("milestone", "delete", "M-1", "--yes")
	if !errors.Is(err, service.ErrNeedsForce) || !strings.Contains(err.Error(), "M-2 depends on M-1") {
		t.Fatalf("err = %v, want the dependent named", err)
	}
	out := e.mustRun("milestone", "delete", "M-1", "--force", "--dry-run")
	if !strings.Contains(out, "M-2 depends on M-1") {
		t.Errorf("dry-run output = %q, want the dependent", out)
	}
	e.mustRun("milestone", "delete", "M-1", "--force", "--yes")
}

func assertInitiativeCount(t *testing.T, e *planEnv, want int) {
	t.Helper()
	var list []service.InitiativeView
	e.mustJSON(&list, "initiative", "list", "--archived")
	if len(list) != want {
		t.Errorf("initiatives = %+v, want %d", list, want)
	}
}

func TestMilestoneShowPrintsMerged(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Plan")
	e.mustRun("milestone", "create", "I-1", "Base")

	if out := e.mustRun("milestone", "show", "M-1"); strings.Contains(out, "Merged") {
		t.Errorf("unmerged show output %q has a merged line", out)
	}
	var unmerged map[string]any
	e.mustJSON(&unmerged, "milestone", "show", "M-1")
	if _, ok := unmerged["merged_at"]; ok {
		t.Error("unmerged JSON carries merged_at")
	}

	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	if ok, err := e.service().RecordMilestoneMerged(context.Background(), 1, at); err != nil || !ok {
		t.Fatalf("RecordMilestoneMerged = %v, %v", ok, err)
	}
	if out := e.mustRun("milestone", "show", "M-1"); !regexp.MustCompile(`Merged:\s+2026-12-20T10:00:00Z\n`).MatchString(out) {
		t.Errorf("show output %q lacks the merged line", out)
	}
	var merged service.MilestoneView
	e.mustJSON(&merged, "milestone", "show", "M-1")
	if merged.MergedAt != "2026-12-20T10:00:00Z" {
		t.Errorf("JSON merged_at = %q", merged.MergedAt)
	}
	if out := e.mustRun("milestone", "list"); strings.Contains(out, "2026-12-20T10:00:00Z") {
		t.Errorf("list output %q shows the merge time", out)
	}
}
