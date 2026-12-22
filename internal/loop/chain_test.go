package loop

import (
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

func (e *env) overview(t *testing.T, force bool) []ChainEntry {
	t.Helper()
	es, err := Overview(t.Context(), e.svc, e.cfg, e.dir, e.iID, force)
	if err != nil {
		t.Fatal(err)
	}
	return es
}

func TestOverviewDispositions(t *testing.T) {
	t.Parallel()
	e := newDepEnv(t)
	// M-1 has no tasks.
	cancelled := e.depMilestone(t, "cancelled", domain.StatusCancelled)
	merged := e.depMilestone(t, "merged", doneSteps...)
	e.depBranch(t, merged, "ralph/merged")
	gitCmd(t, e.dir, "merge", "--quiet", "--no-ff", "-m", "merge", "ralph/merged")
	unmerged := e.depMilestone(t, "unmerged", doneSteps...)
	e.depBranch(t, unmerged, "ralph/unmerged")
	ready := e.depMilestone(t, "ready", domain.StatusTodo)
	e.depMilestone(t, "in progress", domain.StatusTodo, domain.StatusInProgress)
	e.depMilestone(t, "blocked", domain.StatusTodo, domain.StatusInProgress, domain.StatusBlocked)
	e.depMilestone(t, "proposed")
	waiting := e.depMilestone(t, "waiting", domain.StatusTodo)
	if _, err := e.svc.UpdateMilestone(t.Context(), waiting, service.MilestonePatch{DependsOn: &[]int64{unmerged}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.UpdateMilestone(t.Context(), ready, service.MilestonePatch{DependsOn: &[]int64{merged, cancelled}}); err != nil {
		t.Fatal(err)
	}

	byID := func(es []ChainEntry) map[string]ChainEntry {
		m := map[string]ChainEntry{}
		for i, x := range es {
			if want := "M-" + string(rune('0'+i+1)); x.Milestone != want {
				t.Errorf("entry %d is %s, want %s (position order)", i, x.Milestone, want)
			}
			m[x.Milestone] = x
		}
		return m
	}
	got := byID(e.overview(t, false))
	want := map[string]string{
		"M-1": DispositionNotReady, "M-2": DispositionCancelled, "M-3": DispositionMerged,
		"M-4": DispositionDoneUnmerged, "M-5": DispositionReady, "M-6": DispositionReady,
		"M-7": DispositionBlocked, "M-8": DispositionNotReady, "M-9": DispositionWaiting,
	}
	for id, d := range want {
		if got[id].Disposition != d {
			t.Errorf("%s disposition = %s, want %s (%+v)", id, got[id].Disposition, d, got[id])
		}
	}
	articulate := "/" + names.CommandNamespace + ":articulate "
	if x := got["M-1"]; x.Reason != "has no TODO tasks" || x.Fix != articulate+"M-1" {
		t.Errorf("M-1 = %+v", x)
	}
	if x := got["M-8"]; x.Reason != "has PROPOSED tasks" || x.Fix != articulate+"M-8" {
		t.Errorf("M-8 = %+v", x)
	}
	mergeFix := names.Binary + " milestone merge M-4"
	if x := got["M-4"]; x.Fix != mergeFix || x.Reason == "" {
		t.Errorf("M-4 = %+v", x)
	}
	if x := got["M-7"]; x.Reason != "has BLOCKED tasks" || x.Fix != "unblock them, then rerun" {
		t.Errorf("M-7 = %+v", x)
	}
	if x := got["M-9"]; !strings.HasPrefix(x.Reason, "M-9 depends on M-4, which ") || x.Fix != mergeFix {
		t.Errorf("M-9 = %+v", x)
	}
	if got["M-5"].Reason != "" || got["M-3"].Status != domain.MilestoneDone {
		t.Errorf("M-5 = %+v, M-3 = %+v", got["M-5"], got["M-3"])
	}
	if d := byID(e.overview(t, true))["M-9"].Disposition; d != DispositionReady {
		t.Errorf("forced M-9 = %s, want ready", d)
	}
}

func TestOverviewInitiativeErrors(t *testing.T) {
	t.Parallel()
	e := newDepEnv(t)
	ctx := t.Context()
	if _, err := Overview(ctx, e.svc, e.cfg, e.dir, 99, false); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("missing initiative err = %v", err)
	}

	other := domain.Project{Slug: "other", Name: "Other"}
	if err := e.st.CreateProject(ctx, &other); err != nil {
		t.Fatal(err)
	}
	oi := domain.Initiative{ProjectID: other.ID, Slug: "foreign", Title: "Foreign"}
	if err := e.st.CreateInitiative(ctx, &oi); err != nil {
		t.Fatal(err)
	}
	if _, err := Overview(ctx, e.svc, e.cfg, e.dir, oi.ID, false); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("other project's initiative err = %v", err)
	}

	if _, err := e.svc.ArchiveInitiative(ctx, e.iID, service.DocumentChoice{}); err != nil {
		t.Fatal(err)
	}
	if _, err := Overview(ctx, e.svc, e.cfg, e.dir, e.iID, false); !errors.Is(err, service.ErrArchived) {
		t.Errorf("archived initiative err = %v", err)
	}
}

func TestNextStep(t *testing.T) {
	t.Parallel()
	entry := func(id, d string) ChainEntry {
		return ChainEntry{Milestone: id, Disposition: d, Reason: id + " reason", Fix: id + " fix"}
	}
	tests := []struct {
		name    string
		entries []ChainEntry
		action  string
		id      string
		reason  string
	}{
		{"empty", nil, ActionComplete, "", ""},
		{"all merged or cancelled", []ChainEntry{entry("M-1", "merged"), entry("M-2", "cancelled")}, ActionComplete, "", ""},
		{"skips merged and cancelled", []ChainEntry{entry("M-1", "merged"), entry("M-2", "cancelled"), entry("M-3", "ready"), entry("M-4", "ready")}, ActionRun, "M-3", ""},
		{"unmerged stops", []ChainEntry{entry("M-1", "done_unmerged"), entry("M-2", "ready")}, ActionStop, "M-1", "needs a merge"},
		{"skips to run", []ChainEntry{entry("M-1", "merged"), entry("M-2", "ready")}, ActionRun, "M-2", ""},
		{"waiting", []ChainEntry{entry("M-1", "waiting"), entry("M-2", "ready")}, ActionStop, "M-1", "M-1 reason"},
		{"blocked", []ChainEntry{entry("M-1", "merged"), entry("M-2", "blocked"), entry("M-3", "ready")}, ActionStop, "M-2", "M-2 reason"},
		{"not ready", []ChainEntry{entry("M-1", "not_ready"), entry("M-2", "ready")}, ActionStop, "M-1", "M-1 reason"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := NextStep(tt.entries, false)
			if s.Action != tt.action {
				t.Fatalf("action = %s, want %s", s.Action, tt.action)
			}
			if tt.id == "" {
				if s.Entry != nil {
					t.Errorf("entry = %+v, want nil", s.Entry)
				}
				return
			}
			if s.Entry.Milestone != tt.id || (tt.reason != "" && s.Entry.Reason != tt.reason) {
				t.Errorf("entry = %+v", s.Entry)
			}
			if tt.reason == "needs a merge" && s.Entry.Fix != "M-1 fix" {
				t.Errorf("fix = %q", s.Entry.Fix)
			}
		})
	}
}

func TestNextStepMerge(t *testing.T) {
	t.Parallel()
	entries := []ChainEntry{
		{Milestone: "M-1", Disposition: DispositionMerged},
		{Milestone: "M-2", Disposition: DispositionDoneUnmerged, Reason: "r", Fix: "f"},
		{Milestone: "M-3", Disposition: DispositionReady},
	}
	if s := NextStep(entries, true); s.Action != ActionMerge || s.Entry.Milestone != "M-2" || s.Entry.Reason != "r" {
		t.Errorf("step = %+v %+v", s, s.Entry)
	}
	entries[1].Disposition = DispositionBlocked
	if s := NextStep(entries, true); s.Action != ActionStop || s.Entry.Milestone != "M-2" {
		t.Errorf("blocked step = %+v %+v", s, s.Entry)
	}
}

func TestOverviewEmptyMilestone(t *testing.T) {
	t.Parallel()
	e := newDepEnv(t)
	ctx := t.Context()
	// M-1 has no tasks.
	if _, err := e.svc.SetTaskStatus(ctx, e.task(t, "dropped", 0, domain.StatusTodo), domain.StatusCancelled, "r"); err != nil {
		t.Fatal(err)
	}
	empty := e.depMilestone(t, "empty", doneSteps...)
	tip := gitCmd(t, e.dir, "rev-parse", "main")
	gitCmd(t, e.dir, "branch", "ralph/empty", tip)
	if err := e.svc.RecordMilestoneGit(ctx, empty, domain.MilestoneGit{Branch: "ralph/empty", BaseCommit: tip, HeadCommit: tip}); err != nil {
		t.Fatal(err)
	}

	if got := e.overview(t, false)[1]; got.Disposition != DispositionMerged {
		t.Errorf("with commit_per_task = %+v", got)
	}

	e.cfg.Loop.CommitPerTask = false
	entries := e.overview(t, false)
	fix := "commit its work, then run " + names.Binary + " milestone reconcile M-2 --accept"
	if got := entries[1]; got.Disposition != DispositionDoneUnmerged || got.Reason != "has no commits on its branch" || got.Fix != fix {
		t.Errorf("without commit_per_task = %+v", got)
	}
	for _, merge := range []bool{false, true} {
		if s := NextStep(entries, merge); s.Action != ActionStop || s.Entry.Reason != "has no commits on its branch" || s.Entry.Fix != fix {
			t.Errorf("merge %t: step = %+v %+v", merge, s, s.Entry)
		}
	}

	gitCmd(t, e.dir, "switch", "--quiet", "ralph/empty")
	commitFile(t, e.dir, "work.txt")
	head := gitCmd(t, e.dir, "rev-parse", "HEAD")
	gitCmd(t, e.dir, "switch", "--quiet", "main")
	if err := e.svc.RecordMilestoneGit(ctx, empty, domain.MilestoneGit{Branch: "ralph/empty", BaseCommit: tip, HeadCommit: head}); err != nil {
		t.Fatal(err)
	}
	if s := NextStep(e.overview(t, false), false); s.Entry == nil || s.Entry.Reason != "needs a merge" || s.Entry.Fix != names.Binary+" milestone merge M-2" {
		t.Errorf("step after committing = %+v %+v", s, s.Entry)
	}
}
