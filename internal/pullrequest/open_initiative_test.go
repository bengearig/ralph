package pullrequest

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/pr"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

const initiativeBranch = "ralph/initiative/single-sign-on"

// failSetPRFor makes recording one milestone's pull request fail.
type failSetPRFor struct {
	store.Store
	id *int64
}

func (f failSetPRFor) InTx(ctx context.Context, fn func(store.Store) error) error {
	return f.Store.InTx(ctx, func(inner store.Store) error { return fn(failSetPRFor{inner, f.id}) })
}

func (f failSetPRFor) SetMilestonePullRequest(ctx context.Context, id int64, rec domain.PullRequestRecord) error {
	if id == *f.id {
		return errInjected
	}
	return f.Store.SetMilestonePullRequest(ctx, id, rec)
}

// newInitiativeEnv is an openEnv whose initiative branch holds M-1.
func newInitiativeEnv(t *testing.T, o openOpts) *openEnv {
	t.Helper()
	e := newOpenEnv(t, o)
	e.initiativeBranch(t)
	gitCmd(t, e.dir, "branch", "--force", initiativeBranch, testBranch)
	return e
}

func (e *openEnv) milestoneWithTask(t *testing.T, title string, status domain.Status) (id, task int64) {
	t.Helper()
	m, err := e.svc.CreateMilestone(t.Context(), service.MilestoneInput{InitiativeID: e.iID, Title: title, Description: "About " + title})
	if err != nil {
		t.Fatal(err)
	}
	id = mustID(t, domain.KindMilestone, m.ID)
	prev := e.mID
	e.mID = id
	task = e.addTask(t, status, "")
	e.mID = prev
	return id, task
}

// stack adds a DONE milestone with one commit on the initiative branch, and
// merges it into that branch unless unmerged is set.
func (e *openEnv) stack(t *testing.T, title string, unmerged bool) int64 {
	t.Helper()
	id, task := e.milestoneWithTask(t, title, domain.StatusDone)
	branch := "ralph/" + title
	base := gitCmd(t, e.dir, "rev-parse", initiativeBranch)
	gitCmd(t, e.dir, "switch", "--quiet", "-c", branch, initiativeBranch)
	writeFile(t, e.dir, title+".txt")
	gitCmd(t, e.dir, "add", title+".txt")
	gitCmd(t, e.dir, "commit", "--quiet", "-m", "add "+title)
	head := gitCmd(t, e.dir, "rev-parse", "HEAD")
	gitCmd(t, e.dir, "switch", "--quiet", "main")
	if !unmerged {
		gitCmd(t, e.dir, "branch", "--force", initiativeBranch, head)
	}
	if err := e.svc.RecordTaskCommit(t.Context(), task, head); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RecordMilestoneGit(t.Context(), id, domain.MilestoneGit{Branch: branch, BaseCommit: base, HeadCommit: head}); err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *openEnv) openInitiative(t *testing.T, opts Options) (InitiativeResult, error) {
	t.Helper()
	return OpenInitiative(t.Context(), e.deps(), e.iID, opts)
}

func (e *openEnv) mustOpenInitiative(t *testing.T, opts Options) InitiativeResult {
	t.Helper()
	res, err := e.openInitiative(t, opts)
	if err != nil {
		t.Fatalf("OpenInitiative: %v", err)
	}
	return res
}

// recordedOn returns the pull request number each milestone records, 0 for none.
func (e *openEnv) recordedOn(t *testing.T, ids ...int64) []int {
	t.Helper()
	out := make([]int, len(ids))
	for i, id := range ids {
		m, err := e.svc.GetMilestone(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if m.PullRequest != nil {
			out[i] = m.PullRequest.Number
		}
	}
	return out
}

func (e *openEnv) resetCalls() {
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	e.fake.calls = nil
}

func (e *openEnv) assertUntouched(t *testing.T, ids ...int64) {
	t.Helper()
	e.wantNoCalls(t)
	if e.remoteHas(t, e.origin, initiativeBranch) {
		t.Error("initiative branch pushed")
	}
	if got := e.recordedOn(t, ids...); slices.ContainsFunc(got, func(n int) bool { return n != 0 }) {
		t.Errorf("recorded = %v, want none", got)
	}
}

func TestOpenInitiativeOpensAndRecords(t *testing.T) {
	t.Parallel()
	e := newInitiativeEnv(t, openOpts{})
	second := e.stack(t, "second", false)
	res := e.mustOpenInitiative(t, Options{})
	if res.Outcome != OutcomeOpened || !res.Pushed || res.Branch != initiativeBranch || res.Initiative != "I-1" || res.Provider != "github" || res.Remote != "origin" {
		t.Errorf("result = %+v", res)
	}
	want := []string{"M-1", "M-2"}
	if !slices.Equal(res.Milestones, want) || !slices.Equal(res.Recorded, want) || len(res.NotIncluded) != 0 {
		t.Errorf("milestones %v, recorded %v, not included %v", res.Milestones, res.Recorded, res.NotIncluded)
	}
	if got := e.recordedOn(t, e.mID, second); !slices.Equal(got, []int{7, 7}) {
		t.Errorf("recorded = %v", got)
	}
	if got := e.fake.all(); !slices.Equal(got, []string{"FindOpen " + initiativeBranch + " main", "Create"}) {
		t.Errorf("calls = %q", got)
	}
	req := e.fake.gotRequest
	if req != res.Request || req.Title != "I-1: Single sign-on" || req.SourceBranch != initiativeBranch || req.DestinationBranch != "main" || req.Draft != e.cfg.PR.Draft {
		t.Errorf("request = %+v", req)
	}
	wantBody := "Initiative I-1 (Single sign-on).\n\n## M-1: OIDC login\n\n- [x] T-1 Work (DONE)\n\n## M-2: second\n\nAbout second\n\n- [x] T-2 Work (DONE)\n\nGenerated by ralph. Agents propose; people merge.\n"
	if req.Body != wantBody {
		t.Errorf("body = %q, want %q", req.Body, wantBody)
	}
}

func TestOpenInitiativeAdopts(t *testing.T) {
	t.Parallel()
	e := newInitiativeEnv(t, openOpts{})
	e.fake.found = &pr.PullRequest{Namespace: "acme", Repository: "widgets", Number: 3}
	res := e.mustOpenInitiative(t, Options{})
	if res.Outcome != OutcomeAdopted || slices.Contains(e.fake.all(), "Create") {
		t.Errorf("outcome %q, calls %q", res.Outcome, e.fake.all())
	}
	if got := e.recordedOn(t, e.mID); got[0] != 3 || !strings.HasSuffix(res.PullRequest.URL, "/pull/3") {
		t.Errorf("recorded = %v, url %q", got, res.PullRequest.URL)
	}
}

func TestOpenInitiativeRerun(t *testing.T) {
	t.Parallel()
	e := newInitiativeEnv(t, openOpts{})
	e.mustOpenInitiative(t, Options{})
	e.resetCalls()

	res := e.mustOpenInitiative(t, Options{})
	if res.Outcome != OutcomeExists || res.Pushed || len(res.Recorded) != 0 || res.PullRequest.Number != 7 || res.PullRequest.URL == "" {
		t.Errorf("rerun = %+v", res)
	}

	second := e.stack(t, "second", false)
	res = e.mustOpenInitiative(t, Options{})
	if res.Outcome != OutcomeUpdated || !res.Pushed || !slices.Equal(res.Recorded, []string{"M-2"}) {
		t.Errorf("after another merge = %+v", res)
	}
	if got := e.recordedOn(t, e.mID, second); !slices.Equal(got, []int{7, 7}) {
		t.Errorf("recorded = %v", got)
	}
	if got := e.fake.apiCalls(); len(got) != 0 {
		t.Errorf("API calls = %q, want none", got)
	}
	if local, remote := gitCmd(t, e.dir, "rev-parse", initiativeBranch), gitCmd(t, e.origin, "rev-parse", initiativeBranch); local != remote {
		t.Errorf("remote branch = %s, want %s", remote, local)
	}
}

func TestOpenInitiativeSkipsMilestonesInTheBase(t *testing.T) {
	t.Parallel()
	t.Run("in git", func(t *testing.T) {
		t.Parallel()
		e := newInitiativeEnv(t, openOpts{})
		gitCmd(t, e.dir, "merge", "--quiet", "--ff-only", testBranch)
		gitCmd(t, e.dir, "push", "--quiet", "origin", "main")
		second := e.stack(t, "second", false)
		res := e.mustOpenInitiative(t, Options{})
		if !slices.Equal(res.Milestones, []string{"M-2"}) || len(res.NotIncluded) != 0 {
			t.Errorf("result = %+v", res)
		}
		if got := e.recordedOn(t, e.mID, second); !slices.Equal(got, []int{0, 7}) {
			t.Errorf("recorded = %v", got)
		}
	})
	t.Run("by record", func(t *testing.T) {
		t.Parallel()
		e := newInitiativeEnv(t, openOpts{})
		second := e.stack(t, "second", false)
		if _, err := e.svc.RecordMilestoneMerged(t.Context(), e.mID, time.Now()); err != nil {
			t.Fatal(err)
		}
		res := e.mustOpenInitiative(t, Options{})
		if !slices.Equal(res.Milestones, []string{"M-2"}) {
			t.Errorf("milestones = %v", res.Milestones)
		}
		if got := e.recordedOn(t, e.mID, second); !slices.Equal(got, []int{0, 7}) {
			t.Errorf("recorded = %v", got)
		}
	})
}

func TestOpenInitiativeNeedsABranch(t *testing.T) {
	t.Parallel()
	for _, opts := range []Options{{}, {Force: true}, {DryRun: true}} {
		e := newOpenEnv(t, openOpts{})
		_, err := e.openInitiative(t, opts)
		wantErrorContains(t, err, errs.ErrNeedsHuman, "I-1 has no initiative branch", "loop --initiative I-1 --merge")

		e.initiativeBranch(t)
		gitCmd(t, e.dir, "branch", "--quiet", "-D", initiativeBranch)
		_, err = e.openInitiative(t, opts)
		wantErrorContains(t, err, errs.ErrNeedsHuman, "does not exist locally", "initiative drop-branch I-1")
		e.assertUntouched(t, e.mID)
	}
}

func TestOpenInitiativeNeedsAContainedMilestone(t *testing.T) {
	t.Parallel()
	for _, force := range []bool{false, true} {
		e := newOpenEnv(t, openOpts{})
		e.initiativeBranch(t)
		_, err := e.openInitiative(t, Options{Force: force})
		wantErrorContains(t, err, errs.ErrNeedsHuman, "nothing to review")
		if strings.Contains(err.Error(), "--force") {
			t.Errorf("error offers --force, which does not help: %v", err)
		}
		e.assertUntouched(t, e.mID)
	}
}

func TestOpenInitiativeRefusals(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		prepare func(t *testing.T, e *openEnv)
		want    []string
	}{
		"milestone not DONE": {func(t *testing.T, e *openEnv) { e.milestoneWithTask(t, "later", domain.StatusTodo) },
			[]string{"M-2 is ", "not DONE"}},
		"milestone not merged": {func(t *testing.T, e *openEnv) { e.stack(t, "second", true) },
			[]string{"M-2 is DONE but not merged into " + initiativeBranch, "milestone merge M-2"}},
		"milestone without git record": {func(t *testing.T, e *openEnv) { e.milestoneWithTask(t, "manual", domain.StatusDone) },
			[]string{"M-2 is DONE, but its merge into " + initiativeBranch + " cannot be confirmed", "milestone reconcile M-2"}},
		"lock held": {func(t *testing.T, e *openEnv) { e.holdLock(t) }, []string{"a loop"}},
		"dirty initiative branch": {func(t *testing.T, e *openEnv) {
			gitCmd(t, e.dir, "switch", "--quiet", initiativeBranch)
			writeFile(t, e.dir, "dirty.txt")
		}, []string{"branch " + initiativeBranch + " has uncommitted changes (dirty.txt)"}},
		"external dependency": {func(t *testing.T, e *openEnv) { e.externalDependency(t) }, []string{"M-1 depends on M-2"}},
		"stale base":          {func(t *testing.T, e *openEnv) { e.advanceOrigin(t) }, []string{"behind origin/main"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newInitiativeEnv(t, openOpts{})
			tc.prepare(t, e)
			_, err := e.openInitiative(t, Options{})
			wantErrorContains(t, err, errs.ErrNeedsHuman, tc.want...)
			e.assertUntouched(t, e.mID)
		})
	}
}

// externalDependency makes M-1 depend on an unfinished milestone of another
// initiative.
func (e *openEnv) externalDependency(t *testing.T) {
	t.Helper()
	i, err := e.svc.CreateInitiative(t.Context(), service.InitiativeInput{Title: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := e.svc.CreateMilestone(t.Context(), service.MilestoneInput{InitiativeID: mustID(t, domain.KindInitiative, i.ID), Title: "Prerequisite"})
	if err != nil {
		t.Fatal(err)
	}
	deps := []int64{mustID(t, domain.KindMilestone, m.ID)}
	if _, err := e.svc.UpdateMilestone(t.Context(), e.mID, service.MilestonePatch{DependsOn: &deps}); err != nil {
		t.Fatal(err)
	}
}

func TestOpenInitiativeIgnoresOwnDependencies(t *testing.T) {
	t.Parallel()
	e := newInitiativeEnv(t, openOpts{})
	second := e.stack(t, "second", false)
	deps := []int64{e.mID}
	if _, err := e.svc.UpdateMilestone(t.Context(), second, service.MilestonePatch{DependsOn: &deps}); err != nil {
		t.Fatal(err)
	}
	if res := e.mustOpenInitiative(t, Options{}); res.Outcome != OutcomeOpened {
		t.Errorf("outcome = %q", res.Outcome)
	}
}

func TestOpenInitiativeListsEveryReason(t *testing.T) {
	t.Parallel()
	e := newInitiativeEnv(t, openOpts{})
	e.milestoneWithTask(t, "later", domain.StatusTodo)
	e.externalDependency(t)
	e.holdLock(t)
	gitCmd(t, e.dir, "switch", "--quiet", initiativeBranch)
	writeFile(t, e.dir, "dirty.txt")
	_, err := e.openInitiative(t, Options{})
	wantErrorContains(t, err, errs.ErrNeedsHuman, "initiative I-1 is not ready", "pr create --initiative I-1, or pass --force")
	if n := strings.Count(err.Error(), "\n  - "); n != 4 {
		t.Errorf("error lists %d reasons, want 4: %v", n, err)
	}
}

func TestOpenInitiativeRefusesDifferingRecords(t *testing.T) {
	t.Parallel()
	e := newInitiativeEnv(t, openOpts{})
	second := e.stack(t, "second", false)
	for id, n := range map[int64]int{e.mID: 1, second: 2} {
		rec := domain.PullRequestRecord{Provider: "github", Namespace: "acme", Repository: "widgets", Number: n}
		if err := e.svc.RecordMilestonePullRequest(t.Context(), id, rec); err != nil {
			t.Fatal(err)
		}
	}
	_, err := e.openInitiative(t, Options{Force: true})
	wantErrorContains(t, err, errs.ErrNeedsHuman, "different pull requests", "pr unlink --milestone")
	e.wantNoCalls(t)
}

func TestOpenInitiativeForceOpensDraft(t *testing.T) {
	t.Parallel()
	e := newInitiativeEnv(t, openOpts{})
	e.cfg.PR.Draft = false
	later, _ := e.milestoneWithTask(t, "later", domain.StatusTodo)
	unmerged := e.stack(t, "second", true)
	e.externalDependency(t)
	e.holdLock(t)
	e.advanceOrigin(t)

	res := e.mustOpenInitiative(t, Options{Force: true})
	if res.Outcome != OutcomeOpened || !res.Request.Draft || len(res.ReadinessWarnings)+len(res.DependencyWarnings)+len(res.BaseWarnings) != 0 {
		t.Errorf("result = %+v", res)
	}
	if !slices.Equal(res.Milestones, []string{"M-1"}) || !slices.Equal(res.NotIncluded, []string{"M-2", "M-3"}) {
		t.Errorf("milestones %v, not included %v", res.Milestones, res.NotIncluded)
	}
	if !strings.Contains(res.Request.Body, "## Not included\n\n- M-2: later (") || !strings.Contains(res.Request.Body, "- M-3: second (DONE)") {
		t.Errorf("body = %q", res.Request.Body)
	}
	if got := e.recordedOn(t, e.mID, later, unmerged); !slices.Equal(got, []int{7, 0, 0}) {
		t.Errorf("recorded = %v", got)
	}
}

func TestOpenInitiativeIgnoresCancelled(t *testing.T) {
	t.Parallel()
	e := newInitiativeEnv(t, openOpts{})
	_, task := e.milestoneWithTask(t, "dropped", domain.StatusTodo)
	if _, err := e.svc.SetTaskStatus(t.Context(), task, domain.StatusCancelled, "r"); err != nil {
		t.Fatal(err)
	}
	res := e.mustOpenInitiative(t, Options{})
	if len(res.NotIncluded) != 0 || strings.Contains(res.Request.Body, "dropped") {
		t.Errorf("result = %+v", res)
	}
}

func TestOpenInitiativeDryRun(t *testing.T) {
	t.Parallel()
	e := newInitiativeEnv(t, openOpts{})
	e.fake.validateErr = errInjected
	e.milestoneWithTask(t, "later", domain.StatusTodo)
	e.externalDependency(t)
	e.holdLock(t)
	e.advanceOrigin(t)
	res := e.mustOpenInitiative(t, Options{DryRun: true})
	if !res.DryRun || res.Outcome != "" || res.Pushed || res.PullRequest != nil || res.ValidationError != errInjected.Error() {
		t.Errorf("result = %+v", res)
	}
	if !slices.Equal(res.Milestones, []string{"M-1"}) || res.Request.SourceBranch != initiativeBranch {
		t.Errorf("milestones %v, request %+v", res.Milestones, res.Request)
	}
	if len(res.ReadinessWarnings) != 2 || len(res.DependencyWarnings) != 1 || len(res.BaseWarnings) != 1 {
		t.Errorf("warnings: readiness %q, dependency %q, base %q", res.ReadinessWarnings, res.DependencyWarnings, res.BaseWarnings)
	}
	if got := e.fake.apiCalls(); len(got) != 0 {
		t.Errorf("API calls = %q", got)
	}
	if e.remoteHas(t, e.origin, initiativeBranch) || e.recordedOn(t, e.mID)[0] != 0 {
		t.Error("dry run pushed or recorded")
	}
}

func TestOpenInitiativeRejectedPush(t *testing.T) {
	t.Parallel()
	e := newInitiativeEnv(t, openOpts{})
	gitCmd(t, e.dir, "switch", "--quiet", "-c", "elsewhere", "main")
	writeFile(t, e.dir, "other.txt")
	gitCmd(t, e.dir, "add", "other.txt")
	gitCmd(t, e.dir, "commit", "--quiet", "-m", "someone else's")
	gitCmd(t, e.dir, "push", "--quiet", "origin", "elsewhere:"+initiativeBranch)
	_, err := e.openInitiative(t, Options{})
	wantErrorContains(t, err, errs.ErrNeedsHuman, "pushing "+initiativeBranch+" to origin failed", "pr create --initiative I-1")
	e.wantNoCalls(t)
	if e.recordedOn(t, e.mID)[0] != 0 {
		t.Error("recorded after a rejected push")
	}
}

func TestOpenInitiativeCompletesAPartialRecording(t *testing.T) {
	t.Parallel()
	var fail int64
	e := newInitiativeEnv(t, openOpts{wrap: func(s store.Store) store.Store { return failSetPRFor{s, &fail} }})
	second := e.stack(t, "second", false)
	fail = second
	res, err := e.openInitiative(t, Options{})
	link, _ := pr.Link("github", "acme", "widgets", 7)
	wantErrorContains(t, err, errInjected, "the pull request exists ("+link+")", "M-2", "completes it")
	if res.PullRequest == nil || res.PullRequest.URL != link || !slices.Equal(res.Recorded, []string{"M-1"}) {
		t.Errorf("result = %+v", res)
	}

	fail = 0
	e.resetCalls()
	res = e.mustOpenInitiative(t, Options{})
	if res.Outcome != OutcomeUpdated || !slices.Equal(res.Recorded, []string{"M-2"}) || len(e.fake.apiCalls()) != 0 {
		t.Errorf("rerun = %+v, calls %q", res, e.fake.apiCalls())
	}
	if got := e.recordedOn(t, e.mID, second); !slices.Equal(got, []int{7, 7}) {
		t.Errorf("recorded = %v", got)
	}
}

func TestOpenInitiativeWritesIssueLine(t *testing.T) {
	t.Parallel()
	for _, writeBack := range []bool{true, false} {
		e := newInitiativeEnv(t, openOpts{})
		e.link(t, writeBack, config.IssueTrackerGitHub)
		res := e.mustOpenInitiative(t, Options{})
		if got := strings.Contains(res.Request.Body, "\n"+issueLine); got != writeBack {
			t.Errorf("write back %v: body = %q", writeBack, res.Request.Body)
		}
	}
}

func TestOpenInitiativeShortensALongBody(t *testing.T) {
	t.Parallel()
	e := newInitiativeEnv(t, openOpts{})
	long := strings.Repeat("é", maxBodyChars)
	if _, err := e.svc.UpdateMilestone(t.Context(), e.mID, service.MilestonePatch{Description: &long}); err != nil {
		t.Fatal(err)
	}
	res := e.mustOpenInitiative(t, Options{})
	body := e.fake.gotRequest.Body
	if utf8.RuneCountInString(body) > maxBodyChars || strings.Contains(body, "é") || !strings.Contains(body, "- [x] T-1 Work") {
		t.Errorf("body = %.200q (%d runes), result %v", body, utf8.RuneCountInString(body), res.Outcome)
	}
}

func TestBuildInitiativeRequestDropsTaskLinesLast(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{}
	sections := []Section{{
		Milestone: service.MilestoneView{ID: "M-1", Title: "One", Description: "About one"},
		Tasks:     []service.TaskView{{ID: "T-1", Title: strings.Repeat("x", maxBodyChars), Status: "DONE"}},
	}}
	req := BuildInitiativeRequest(cfg, "main", service.InitiativeView{ID: "I-1", Title: "All"}, sections, nil, "b", nil)
	want := "Initiative I-1 (All).\n\n## M-1: One\n\nGenerated by ralph. Agents propose; people merge.\n"
	if req.Body != want {
		t.Errorf("body = %.200q, want %q", req.Body, want)
	}
}

func TestUnlinkInitiative(t *testing.T) {
	t.Parallel()
	e := newInitiativeEnv(t, openOpts{})
	second := e.stack(t, "second", false)
	e.mustOpenInitiative(t, Options{})
	if _, err := e.svc.RecordMilestoneMerged(t.Context(), e.mID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(e.origin)); err != nil {
		t.Fatal(err)
	}

	got, err := UnlinkInitiative(t.Context(), e.svc, e.cfg, e.iID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Milestone != "M-2" || got[0].PullRequest.Number != 7 || got[0].PullRequest.URL == "" {
		t.Errorf("unlinked = %+v", got)
	}
	if r := e.recordedOn(t, e.mID, second); !slices.Equal(r, []int{7, 0}) {
		t.Errorf("recorded = %v", r)
	}
	if got, err = UnlinkInitiative(t.Context(), e.svc, e.cfg, e.iID); err != nil || len(got) != 0 {
		t.Errorf("second unlink = %+v, %v", got, err)
	}
}
