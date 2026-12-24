package cli

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/basebranch"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

func TestRepositoryFlag(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Plan")
	e.mustRun("project", "repo", "add", "api")

	out := e.mustRun("milestone", "create", "I-1", "Here")
	out += e.mustRun("milestone", "show", "M-1") + e.mustRun("milestone", "show", "M-1", "--json")
	out += e.mustRun("task", "quick", "Plain") + e.mustRun("task", "show", "T-1", "--json")
	if strings.Contains(strings.ToLower(out), "repository") {
		t.Errorf("output without a repository mentions one:\n%s", out)
	}

	mustContain(t, e.mustRun("milestone", "create", "I-1", "There", "--repo", "api"), "Repository:  ", "api")
	var m service.MilestoneView
	e.mustJSON(&m, "milestone", "show", "M-3")
	if m.Repository != "api" {
		t.Errorf("repository = %q, want api", m.Repository)
	}
	e.mustJSON(&m, "milestone", "update", "M-1", "--repo", "api")
	if m.Repository != "api" {
		t.Errorf("after set = %q, want api", m.Repository)
	}
	var cleared service.MilestoneView
	e.mustJSON(&cleared, "milestone", "update", "M-1", "--repo", "")
	if cleared.Repository != "" {
		t.Errorf("after clear = %q", cleared.Repository)
	}

	for _, args := range [][]string{
		{"milestone", "create", "I-1", "Bad", "--repo", "nope"},
		{"milestone", "update", "M-1", "--repo", "nope"},
		{"task", "quick", "Bad", "--repo", "nope"},
		{"task", "convert", "T-1", "--repo", "nope"},
	} {
		if _, err := e.run(args...); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%v = %v, want ErrInvalid", args, err)
		}
	}

	mustContain(t, e.mustRun("task", "quick", "Elsewhere", "--repo", "api"), "T-2")
	mustContain(t, e.mustRun("task", "show", "T-2"), "Repository:", "api")
	var converted service.ConvertedOneOff
	e.mustJSON(&converted, "task", "convert", "T-2")
	if converted.Milestone.Repository != "api" {
		t.Errorf("converted repository = %q, want the task's", converted.Milestone.Repository)
	}
	mustContain(t, e.mustRun("task", "convert", "T-1", "--repo", "api"), "Plain (repository api)")

	st := e.service().Store()
	if err := st.SetMilestoneGit(context.Background(), 3, domain.MilestoneGit{Branch: "b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.run("milestone", "update", "M-3", "--repo", ""); !errors.Is(err, store.ErrConflict) {
		t.Errorf("update of a recorded milestone = %v, want ErrConflict", err)
	}
}

// moveToAPI puts a milestone into a second repository behind the service's
// back, as records made by another clone would be.
func (e *loopEnv) moveToAPI(id int64) {
	e.t.Helper()
	ctx := context.Background()
	svc := e.service()
	p, err := svc.GetProject(ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	if !slices.ContainsFunc(p.Repositories, func(r service.RepositoryView) bool { return r.Name == "api" }) {
		e.mustRun("project", "repo", "add", "api")
		if p, err = svc.GetProject(ctx); err != nil {
			e.t.Fatal(err)
		}
	}
	i := slices.IndexFunc(p.Repositories, func(r service.RepositoryView) bool { return r.Name == "api" })
	repo, err := domain.ParseID(domain.KindRepository, p.Repositories[i].ID)
	if err != nil {
		e.t.Fatal(err)
	}
	st := svc.Store()
	m, err := st.GetMilestone(ctx, id)
	if err != nil {
		e.t.Fatal(err)
	}
	m.RepositoryID = &repo
	if err := st.UpdateMilestone(ctx, &m); err != nil {
		e.t.Fatal(err)
	}
}

// untouched returns a check that neither git nor the store has changed.
func (e *loopEnv) untouched() func(what string) {
	e.t.Helper()
	state := func() string {
		ctx := context.Background()
		svc := e.service()
		p, err := svc.GetProject(ctx)
		if err != nil {
			e.t.Fatal(err)
		}
		pid, err := domain.ParseID(domain.KindProject, p.ID)
		if err != nil {
			e.t.Fatal(err)
		}
		events, err := svc.Store().ListEvents(ctx, pid, event.Filter{Limit: 1000})
		if err != nil {
			e.t.Fatal(err)
		}
		records, err := json.Marshal(events)
		if err != nil {
			e.t.Fatal(err)
		}
		i, err := svc.Store().GetInitiative(ctx, 1)
		if err != nil {
			e.t.Fatal(err)
		}
		return strings.Join([]string{
			e.git("for-each-ref"), e.git("rev-parse", "HEAD"), e.git("branch", "--show-current"), e.git("status", "--porcelain"),
			e.mustRun("milestone", "list", "--json"), e.mustRun("task", "list", "--json"), string(records), i.Git.Branch,
		}, "\n")
	}
	before := state()
	return func(what string) {
		e.t.Helper()
		if after := state(); after != before {
			e.t.Errorf("%s changed git or the store:\nbefore:\n%s\nafter:\n%s", what, before, after)
		}
	}
}

func (e *loopEnv) wantRefused(display string, commands ...[]string) {
	e.t.Helper()
	unchanged := e.untouched()
	for _, args := range commands {
		out, err := e.run(args...)
		if !errors.Is(err, domain.ErrInvalid) || errors.Is(err, errs.ErrNeedsHuman) {
			e.t.Errorf("%v = %v, want ErrInvalid\n%s", args, err, out)
			continue
		}
		mustContain(e.t, err.Error(), display, `"api"`, "not the project's primary repository")
		unchanged(strings.Join(args, " "))
	}
}

func TestOtherRepositoryRefusedBeforeWork(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 1)
	// A behind base branch would be fetched by the stale base guard.
	e.advanceRemote()
	e.moveToAPI(1)
	e.mustRun("task", "quick", "Fix", "--repo", "api", "--description", "d", "--criteria", "c")

	e.wantRefused("M-1",
		[]string{"loop", "--milestone", "M-1"},
		[]string{"loop", "--milestone", "M-1", "--dry-run"},
		[]string{"loop", "--milestone", "M-1", "--force"},
		[]string{"milestone", "reconcile", "M-1"},
		[]string{"milestone", "merge", "M-1"},
		[]string{"pr", "create", "--milestone", "M-1"},
	)
	e.wantRefused("T-2",
		[]string{"loop", "--task", "T-2"},
		[]string{"milestone", "reconcile", "T-2"},
		[]string{"milestone", "merge", "T-2"},
		[]string{"pr", "create", "--task", "T-2"},
	)
}

func TestOtherRepositoryRefusedWhenDone(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	provider := e.fakeProvider()
	e.moveToAPI(1)

	e.wantRefused("M-1",
		[]string{"milestone", "reconcile", "M-1", "--accept"},
		[]string{"milestone", "merge", "M-1"},
		[]string{"milestone", "merge", "M-1", "--dry-run"},
		[]string{"pr", "create", "--milestone", "M-1"},
		[]string{"pr", "create", "--milestone", "M-1", "--dry-run"},
		[]string{"pr", "create", "--milestone", "M-1", "--force"},
	)
	if calls := provider.allCalls(); len(calls) != 0 {
		t.Errorf("provider calls = %q", calls)
	}
}

func TestSyncSkipsOtherRepository(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.git("push", "-q", "origin", e.branch+":main")
	e.moveToAPI(1)

	for _, args := range [][]string{{"sync", "--dry-run", "--json"}, {"sync", "--json"}, {"sync", "--json"}} {
		e.errOut.Reset()
		var res basebranch.SyncResult
		e.mustJSON(&res, args...)
		if len(res.NewlyMerged) != 0 || len(res.RecordedMerges) != 0 || len(res.Warnings) != 0 {
			t.Errorf("%v = %+v, want M-1 skipped silently", args, res)
		}
	}
	if m := e.milestone("M-1"); m.MergedAt != "" {
		t.Errorf("merged_at = %q", m.MergedAt)
	}
}

func TestChainStopsAtOtherRepository(t *testing.T) {
	t.Parallel()
	for _, merge := range []bool{false, true} {
		e := newChainEnv(t, 1)
		e.moveToAPI(1)
		args := []string{"loop", "--initiative", "I-1"}
		if merge {
			args = append(args, "--merge")
		}
		unchanged := e.untouched()
		out, err := e.run(args...)
		if !errors.Is(err, errs.ErrNeedsHuman) {
			t.Fatalf("merge=%t: err = %v, want ErrNeedsHuman\n%s", merge, err, out)
		}
		mustContain(t, out, "stopped at M-1", `repository "api"`, `milestone update M-1 --repo ""`)
		unchanged(strings.Join(args, " "))
		mustContain(t, e.mustRun(append(args, "--dry-run")...), "waiting", "next: stop at M-1")
		unchanged("dry run")
	}
}

func TestChainRunsUpToOtherRepository(t *testing.T) {
	t.Parallel()
	e := newChainEnv(t, 1)
	if out, err := e.chain(); err != nil {
		t.Fatalf("chain: %v\n%s", err, out)
	}
	e.mustRun("project", "repo", "add", "api")
	e.mustRun("milestone", "create", "I-1", "There", "--repo", "api")
	e.addTask("M-2", "elsewhere")

	unchanged := e.untouched()
	doc, err := e.chainJSON()
	if !errors.Is(err, errs.ErrNeedsHuman) || doc.Result != chainStopped || len(doc.Steps) != 1 || doc.Steps[0].Milestone != "M-2" {
		t.Fatalf("chain = %+v, %v", doc, err)
	}
	mustContain(t, doc.Reason, `repository "api"`)
	unchanged("chain")

	// Only its record can say that another repository's milestone is merged.
	e.mustRun("task", "status", "T-2", "CANCELLED")
	e.mustRun("milestone", "create", "I-1", "Merged elsewhere", "--repo", "api")
	id := e.addTask("M-3", "done elsewhere")
	e.mustRun("task", "status", id, "IN_PROGRESS")
	e.mustRun("task", "status", id, "DONE")
	if _, err := e.service().RecordMilestoneMerged(context.Background(), 3, time.Now()); err != nil {
		t.Fatal(err)
	}
	mustContain(t, e.mustRun("loop", "--initiative", "I-1"), "initiative I-1 is complete")
}

func TestInitiativeBranchWithOtherRepository(t *testing.T) {
	t.Parallel()
	e := newChainEnv(t, 1)
	if out, err := e.chain(); err != nil {
		t.Fatalf("chain: %v\n%s", err, out)
	}
	provider := e.fakeProvider()
	e.mustRun("project", "repo", "add", "api")
	e.mustRun("milestone", "create", "I-1", "There", "--repo", "api")
	id := e.addTask("M-2", "elsewhere")
	e.mustRun("task", "status", id, "IN_PROGRESS")
	e.mustRun("task", "status", id, "DONE")

	e.wantRefused("M-2", []string{"pr", "create", "--initiative", "I-1"})
	if calls := provider.allCalls(); len(calls) != 0 {
		t.Errorf("provider calls = %q", calls)
	}
	e.errOut.Reset()
	e.mustRun("initiative", "drop-branch", "I-1", "--force")
	if strings.Contains(e.errOut.String(), "M-2") {
		t.Errorf("drop-branch warned about another repository's milestone: %s", e.errOut)
	}
}

func TestDependencyOnOtherRepository(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 1)
	e.mustRun("task", "status", "T-1", "IN_PROGRESS")
	e.mustRun("task", "status", "T-1", "DONE")
	e.moveToAPI(1)
	e.mustRun("milestone", "create", "I-1", "Next", "--depends-on", "M-1")
	e.addTask("M-2", "after")

	unchanged := e.untouched()
	_, err := e.loop("--milestone", "M-2")
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v, want ErrNeedsHuman", err)
	}
	mustContain(t, err.Error(), "M-2 depends on M-1", `repository "api"`)
	unchanged("loop")
	mustContain(t, e.mustRun("milestone", "show", "M-2"), "M-1 (waiting: ", `repository "api"`)

	if _, err := e.service().RecordMilestoneMerged(context.Background(), 1, time.Now()); err != nil {
		t.Fatal(err)
	}
	mustContain(t, e.mustRun("milestone", "show", "M-2"), "M-1 (merged)")
	if out, err := e.loop("--milestone", "M-2", "--dry-run"); err != nil {
		t.Errorf("after the merge is recorded: %v\n%s", err, out)
	}
}
