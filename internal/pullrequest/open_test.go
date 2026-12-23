package pullrequest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/gittest"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/pr"
	_ "github.com/bengearig/ralph/internal/pr/github"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
	"github.com/bengearig/ralph/internal/testexec"
)

const repoRemoteURL = "https://github.com/acme/widgets.git"

var errInjected = errors.New("injected failure")

// fakeProvider records its calls, in order, and runs onCall before each.
type fakeProvider struct {
	mu          sync.Mutex
	calls       []string
	onCall      func(call string)
	found       *pr.PullRequest
	findErr     error
	createErr   error
	validateErr error
	created     pr.PullRequest
	gotURL      string
	gotRequest  pr.Request
}

func (f *fakeProvider) record(call string) {
	f.mu.Lock()
	f.calls = append(f.calls, call)
	hook := f.onCall
	f.mu.Unlock()
	if hook != nil {
		hook(call)
	}
}

func (f *fakeProvider) Name() string { return "github" }

func (f *fakeProvider) Validate() error {
	f.record("Validate")
	return f.validateErr
}

func (f *fakeProvider) FindOpen(_ context.Context, source, destination string) (pr.PullRequest, bool, error) {
	f.record("FindOpen " + source + " " + destination)
	if f.findErr != nil {
		return pr.PullRequest{}, false, f.findErr
	}
	if f.found != nil {
		return *f.found, true, nil
	}
	return pr.PullRequest{}, false, nil
}

func (f *fakeProvider) Create(_ context.Context, req pr.Request) (pr.PullRequest, error) {
	f.record("Create")
	f.mu.Lock()
	f.gotRequest = req
	f.mu.Unlock()
	if f.createErr != nil {
		return pr.PullRequest{}, f.createErr
	}
	return f.created, nil
}

func (f *fakeProvider) apiCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if c != "Validate" {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeProvider) all() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// failSetPR makes recording a pull request fail.
type failSetPR struct{ store.Store }

func (f failSetPR) InTx(ctx context.Context, fn func(store.Store) error) error {
	return f.Store.InTx(ctx, func(inner store.Store) error { return fn(failSetPR{inner}) })
}

func (failSetPR) SetMilestonePullRequest(context.Context, int64, domain.PullRequestRecord) error {
	return errInjected
}

type openEnv struct {
	dir    string
	origin string
	svc    *service.Service
	cfg    *config.Config
	iID    int64
	mID    int64
	taskID int64
	repoID int64
	tip    string
	fake   *fakeProvider
}

type openOpts struct {
	wrap func(store.Store) store.Store
}

// openTree is main with one commit and the milestone branch one commit ahead,
// main checked out.
var openTree = gittest.NewTemplate(func(t testing.TB, dir string) {
	gitCmd(t, dir, "init", "--quiet", "--initial-branch=main")
	writeFile(t, dir, "README.md")
	gitCmd(t, dir, "add", "README.md")
	gitCmd(t, dir, "commit", "--quiet", "-m", "initial")
	gitCmd(t, dir, "switch", "--quiet", "-c", testBranch)
	writeFile(t, dir, "work.txt")
	gitCmd(t, dir, "add", "work.txt")
	gitCmd(t, dir, "commit", "--quiet", "-m", "T-1: work")
	gitCmd(t, dir, "switch", "--quiet", "main")
})

// newOpenEnv builds a work tree on main with a bare remote named origin, the
// milestone branch with one commit, and milestone M-1 DONE with a recorded git
// state and a clean drift check.
func newOpenEnv(t *testing.T, o openOpts) *openEnv {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	ctx := t.Context()
	e := &openEnv{dir: openTree.Restore(t), origin: filepath.Join(t.TempDir(), "origin.git"), fake: &fakeProvider{
		created: pr.PullRequest{Namespace: "acme", Repository: "widgets", Number: 7, URL: "provider-url"},
	}}
	gitCmd(t, filepath.Dir(e.origin), "init", "--quiet", "--bare", "--initial-branch=main", e.origin)
	gitCmd(t, e.dir, "remote", "add", "origin", e.origin)
	gitCmd(t, e.dir, "push", "--quiet", "origin", "main")
	base := gitCmd(t, e.dir, "rev-parse", "main")
	e.tip = gitCmd(t, e.dir, "rev-parse", testBranch)

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "ralph.db"), sqlite.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	p, err := store.EnsureImplicitProject(ctx, st, "Demo")
	if err != nil {
		t.Fatal(err)
	}
	var s store.Store = st
	if o.wrap != nil {
		s = o.wrap(st)
	}
	e.svc, err = service.New(s, service.Options{ProjectID: p.Project.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.repoID = p.Repository.ID
	url := repoRemoteURL
	if _, err := e.svc.UpdateRepository(ctx, e.repoID, service.RepositoryPatch{RemoteURL: &url}); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load(config.Sources{})
	if err != nil {
		t.Fatal(err)
	}
	e.cfg = loaded.Config
	e.cfg.PR.Provider = "github"

	i, err := e.svc.CreateInitiative(ctx, service.InitiativeInput{Title: "Single sign-on"})
	if err != nil {
		t.Fatal(err)
	}
	e.iID = mustID(t, domain.KindInitiative, i.ID)
	m, err := e.svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: e.iID, Title: "OIDC login"})
	if err != nil {
		t.Fatal(err)
	}
	e.mID = mustID(t, domain.KindMilestone, m.ID)
	e.taskID = e.addTask(t, domain.StatusDone, e.tip)
	if err := e.svc.RecordMilestoneGit(ctx, e.mID, domain.MilestoneGit{Branch: testBranch, BaseCommit: base, HeadCommit: e.tip}); err != nil {
		t.Fatal(err)
	}
	return e
}

func mustID(t *testing.T, kind domain.Kind, s string) int64 {
	t.Helper()
	id, err := domain.ParseID(kind, s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func writeFile(t testing.TB, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// addTask creates a task in the milestone and drives it to status; a DONE task
// records commit when it is not empty.
func (e *openEnv) addTask(t *testing.T, status domain.Status, commit string) int64 {
	t.Helper()
	ctx := t.Context()
	tv, err := e.svc.CreateTask(ctx, service.TaskInput{MilestoneID: e.mID, Title: "Work", Description: "d", AcceptanceCriteria: "c"})
	if err != nil {
		t.Fatal(err)
	}
	id := mustID(t, domain.KindTask, tv.ID)
	steps := map[domain.Status][]domain.Status{
		domain.StatusProposed: nil,
		domain.StatusTodo:     {domain.StatusTodo},
		domain.StatusDone:     {domain.StatusTodo, domain.StatusInProgress, domain.StatusDone},
	}[status]
	for _, s := range steps {
		if _, err := e.svc.SetTaskStatus(ctx, id, s, "r"); err != nil {
			t.Fatal(err)
		}
	}
	if commit != "" {
		if err := e.svc.RecordTaskCommit(ctx, id, commit); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func (e *openEnv) deps() Deps {
	return Deps{
		Service:    e.svc,
		Config:     e.cfg,
		ProjectDir: e.dir,
		Provider: func(_ *config.Config, remoteURL string) (pr.Provider, error) {
			e.fake.mu.Lock()
			e.fake.gotURL = remoteURL
			e.fake.mu.Unlock()
			return e.fake, nil
		},
	}
}

func (e *openEnv) open(t *testing.T, opts Options) (Result, error) {
	t.Helper()
	return Open(t.Context(), e.deps(), e.mID, opts)
}

func (e *openEnv) mustOpen(t *testing.T, opts Options) Result {
	t.Helper()
	res, err := e.open(t, opts)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return res
}

func (e *openEnv) remoteHas(t *testing.T, remote, branch string) bool {
	t.Helper()
	return exec.CommandContext(t.Context(), "git", "-C", remote, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch).Run() == nil
}

func (e *openEnv) milestone(t *testing.T) service.MilestoneView {
	t.Helper()
	m, err := e.svc.GetMilestone(t.Context(), e.mID)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (e *openEnv) holdLock(t *testing.T) {
	t.Helper()
	path := config.LoopLockPath(e.dir, e.cfg)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	lock, err := looplock.Acquire(path, "milestone M-9")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Release() })
}

// dependency adds an unfinished milestone that M-1 depends on.
func (e *openEnv) dependency(t *testing.T) {
	t.Helper()
	m, err := e.svc.CreateMilestone(t.Context(), service.MilestoneInput{InitiativeID: e.iID, Title: "Prerequisite"})
	if err != nil {
		t.Fatal(err)
	}
	deps := []int64{mustID(t, domain.KindMilestone, m.ID)}
	if _, err := e.svc.UpdateMilestone(t.Context(), e.mID, service.MilestonePatch{DependsOn: &deps}); err != nil {
		t.Fatal(err)
	}
}

// advanceOrigin commits to main on the remote, leaving the local main behind.
func (e *openEnv) advanceOrigin(t *testing.T) {
	t.Helper()
	other := t.TempDir()
	gitCmd(t, other, "clone", "--quiet", e.origin, "clone")
	clone := filepath.Join(other, "clone")
	writeFile(t, clone, "remote.txt")
	gitCmd(t, clone, "add", "remote.txt")
	gitCmd(t, clone, "commit", "--quiet", "-m", "remote work")
	gitCmd(t, clone, "push", "--quiet", "origin", "main")
}

func (e *openEnv) wantNoCalls(t *testing.T) {
	t.Helper()
	if got := e.fake.all(); len(got) != 0 {
		t.Errorf("provider calls = %q, want none", got)
	}
}

func wantErrorContains(t *testing.T, err error, sentinel error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("Open succeeded, want an error")
	}
	if sentinel != nil && !errors.Is(err, sentinel) {
		t.Errorf("error %v does not wrap %v", err, sentinel)
	}
	for _, p := range parts {
		if !strings.Contains(err.Error(), p) {
			t.Errorf("error %q lacks %q", err, p)
		}
	}
}

func TestOpenOpensAndRecords(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{})
	var onRemote []bool
	e.fake.onCall = func(call string) {
		if call != "Validate" {
			onRemote = append(onRemote, e.remoteHas(t, e.origin, testBranch))
		}
	}
	res := e.mustOpen(t, Options{})
	if res.Outcome != OutcomeOpened || res.Milestone != "M-1" || res.Branch != testBranch || res.Remote != "origin" || res.Provider != "github" || !res.Pushed || res.DryRun {
		t.Errorf("result = %+v", res)
	}
	if got := e.fake.all(); len(got) != 2 || got[0] != "FindOpen "+testBranch+" main" || got[1] != "Create" {
		t.Errorf("calls = %q", got)
	}
	if len(onRemote) != 2 || !onRemote[0] || !onRemote[1] {
		t.Errorf("branch on the remote at each call = %v, want pushed before both", onRemote)
	}
	wantURL, _ := pr.Link("github", "acme", "widgets", 7)
	want := service.PullRequestView{Provider: "github", Namespace: "acme", Repository: "widgets", Number: 7, URL: wantURL}
	if res.PullRequest == nil || *res.PullRequest != want {
		t.Errorf("pull request = %+v, want %+v", res.PullRequest, want)
	}
	if rec := e.milestone(t).PullRequest; rec == nil || rec.Number != 7 || rec.Namespace != "acme" || rec.Repository != "widgets" || rec.Provider != "github" {
		t.Errorf("recorded = %+v", rec)
	}
	if e.fake.gotRequest != res.Request || res.Request.SourceBranch != testBranch || res.Request.DestinationBranch != "main" {
		t.Errorf("request sent = %+v, result = %+v", e.fake.gotRequest, res.Request)
	}
}

func TestOpenAdoptsOpenPullRequest(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{})
	e.fake.found = &pr.PullRequest{Namespace: "acme", Repository: "widgets", Number: 3, URL: "found-url"}
	res := e.mustOpen(t, Options{})
	if res.Outcome != OutcomeAdopted {
		t.Errorf("outcome = %q", res.Outcome)
	}
	for _, c := range e.fake.all() {
		if c == "Create" {
			t.Error("Create called when a pull request was open")
		}
	}
	if rec := e.milestone(t).PullRequest; rec == nil || rec.Number != 3 {
		t.Errorf("recorded = %+v", rec)
	}
	if res.PullRequest == nil || res.PullRequest.Number != 3 || !strings.HasSuffix(res.PullRequest.URL, "/pull/3") {
		t.Errorf("pull request = %+v", res.PullRequest)
	}
}

func TestOpenExistsPushesNothing(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{})
	e.mustOpen(t, Options{})
	gitCmd(t, e.origin, "branch", "-D", testBranch)
	e.fake.mu.Lock()
	e.fake.calls = nil
	e.fake.mu.Unlock()
	e.holdLock(t)

	res := e.mustOpen(t, Options{})
	if res.Outcome != OutcomeExists || res.Pushed {
		t.Errorf("result = %+v", res)
	}
	if res.PullRequest == nil || res.PullRequest.Number != 7 || res.PullRequest.URL == "" {
		t.Errorf("pull request = %+v", res.PullRequest)
	}
	if e.remoteHas(t, e.origin, testBranch) {
		t.Error("branch pushed again")
	}
	if got := e.fake.apiCalls(); len(got) != 0 {
		t.Errorf("API calls = %q, want none", got)
	}
}

func TestOpenProviderFailuresRecordNothing(t *testing.T) {
	t.Parallel()
	t.Run("FindOpen", func(t *testing.T) {
		t.Parallel()
		e := newOpenEnv(t, openOpts{})
		e.fake.findErr = errInjected
		_, err := e.open(t, Options{})
		wantErrorContains(t, err, errInjected)
		if e.milestone(t).PullRequest != nil {
			t.Error("a pull request was recorded")
		}
	})
	t.Run("Create", func(t *testing.T) {
		t.Parallel()
		e := newOpenEnv(t, openOpts{})
		e.fake.createErr = errInjected
		_, err := e.open(t, Options{})
		wantErrorContains(t, err, errInjected)
		if e.milestone(t).PullRequest != nil {
			t.Error("a pull request was recorded")
		}
	})
}

func TestOpenRecordingFailureReportsLink(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{wrap: func(s store.Store) store.Store { return failSetPR{s} }})
	res, err := e.open(t, Options{})
	link, _ := pr.Link("github", "acme", "widgets", 7)
	wantErrorContains(t, err, errInjected, "the pull request exists ("+link+")", "rerunning pr create adopts it")
	if res.PullRequest == nil || res.PullRequest.Number != 7 || res.PullRequest.URL != link {
		t.Errorf("pull request = %+v", res.PullRequest)
	}
	if res.Outcome != OutcomeOpened {
		t.Errorf("outcome = %q", res.Outcome)
	}
}

func TestOpenFailedPushNeedsHuman(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{})
	hook := filepath.Join(e.origin, "hooks", "pre-receive")
	if err := testexec.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := e.open(t, Options{})
	wantErrorContains(t, err, errs.ErrNeedsHuman, "pushing "+testBranch+" to origin failed", "fix the push, then rerun: ", "pr create --milestone M-1")
	e.wantNoCalls(t)
	if e.milestone(t).PullRequest != nil {
		t.Error("a pull request was recorded")
	}
}

func TestOpenPushesToConfiguredRemote(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{})
	upstream := filepath.Join(t.TempDir(), "upstream.git")
	gitCmd(t, filepath.Dir(upstream), "init", "--quiet", "--bare", "--initial-branch=main", upstream)
	gitCmd(t, e.dir, "remote", "add", "upstream", upstream)
	gitCmd(t, e.dir, "push", "--quiet", "upstream", "main")
	e.cfg.Git.Remote = "upstream"
	res := e.mustOpen(t, Options{})
	if res.Remote != "upstream" || !res.Pushed {
		t.Errorf("result = %+v", res)
	}
	if !e.remoteHas(t, upstream, testBranch) {
		t.Error("branch missing from upstream")
	}
	if e.remoteHas(t, e.origin, testBranch) {
		t.Error("branch pushed to origin")
	}
}

func TestOpenDryRun(t *testing.T) {
	t.Parallel()
	t.Run("nothing recorded", func(t *testing.T) {
		t.Parallel()
		e := newOpenEnv(t, openOpts{})
		e.fake.validateErr = errors.New("token missing")
		res := e.mustOpen(t, Options{DryRun: true})
		if !res.DryRun || res.Outcome != "" || res.Pushed || res.PullRequest != nil {
			t.Errorf("result = %+v", res)
		}
		if e.remoteHas(t, e.origin, testBranch) {
			t.Error("branch pushed in a dry run")
		}
		if got := e.fake.apiCalls(); len(got) != 0 {
			t.Errorf("API calls = %q", got)
		}
		if res.ValidationError != "token missing" {
			t.Errorf("validation = %q", res.ValidationError)
		}
		if res.Request.Title != "M-1: OIDC login" || res.Request.SourceBranch != testBranch || res.Request.DestinationBranch != "main" {
			t.Errorf("request = %+v", res.Request)
		}
		if res.Drift == nil || !res.Drift.Clean() || res.DriftError != "" {
			t.Errorf("drift = %+v, error %q", res.Drift, res.DriftError)
		}
		if res.Provider != "github" || res.Branch != testBranch || res.Remote != "origin" {
			t.Errorf("result = %+v", res)
		}
	})
	t.Run("recorded pull request", func(t *testing.T) {
		t.Parallel()
		e := newOpenEnv(t, openOpts{})
		e.mustOpen(t, Options{})
		gitCmd(t, e.origin, "branch", "-D", testBranch)
		res := e.mustOpen(t, Options{DryRun: true})
		if res.PullRequest == nil || res.PullRequest.Number != 7 || !strings.HasSuffix(res.PullRequest.URL, "/pull/7") {
			t.Errorf("pull request = %+v", res.PullRequest)
		}
		if res.ValidationError != "" || e.remoteHas(t, e.origin, testBranch) {
			t.Errorf("validation %q, branch pushed %v", res.ValidationError, e.remoteHas(t, e.origin, testBranch))
		}
		if got := e.fake.apiCalls(); len(got) != 2 {
			t.Errorf("API calls = %q, want only those of the first run", got)
		}
	})
}

func TestOpenDryRunReportsWarnings(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{})
	e.dependency(t)
	e.holdLock(t)
	e.advanceOrigin(t)
	res := e.mustOpen(t, Options{DryRun: true})
	if len(res.DependencyWarnings) != 1 || !strings.Contains(res.DependencyWarnings[0], "M-1 depends on M-2") {
		t.Errorf("dependency warnings = %q", res.DependencyWarnings)
	}
	if len(res.ReadinessWarnings) == 0 || !strings.Contains(res.ReadinessWarnings[0], "loop") {
		t.Errorf("readiness warnings = %q", res.ReadinessWarnings)
	}
	if len(res.BaseWarnings) != 1 || !strings.Contains(res.BaseWarnings[0], "would refuse") {
		t.Errorf("base warnings = %q", res.BaseWarnings)
	}
}

func TestOpenRefusesDrift(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{})
	gitCmd(t, e.dir, "switch", "--quiet", testBranch)
	writeFile(t, e.dir, "more.txt")
	gitCmd(t, e.dir, "add", "more.txt")
	gitCmd(t, e.dir, "commit", "--quiet", "-m", "extra")
	gitCmd(t, e.dir, "switch", "--quiet", "main")
	_, err := e.open(t, Options{})
	wantErrorContains(t, err, errs.ErrNeedsHuman, "milestone reconcile M-1", "run: ")
	e.wantNoCalls(t)
	if e.remoteHas(t, e.origin, testBranch) {
		t.Error("branch pushed despite drift")
	}
	res := e.mustOpen(t, Options{DryRun: true})
	if res.Drift == nil || res.Drift.Clean() {
		t.Errorf("dry run drift = %+v", res.Drift)
	}
}

func TestOpenAcceptsOriginIDTrailers(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{})
	gitCmd(t, e.dir, "switch", "--quiet", testBranch)
	gitCmd(t, e.dir, "commit", "--quiet", "--amend", "-m", "work\n\n"+drift.TrailerKey+": "+domain.FormatID(domain.KindTask, 41))
	tip := gitCmd(t, e.dir, "rev-parse", "HEAD")
	gitCmd(t, e.dir, "switch", "--quiet", "main")
	base := gitCmd(t, e.dir, "rev-parse", "main")
	if err := e.svc.RecordMilestoneGit(t.Context(), e.mID, domain.MilestoneGit{Branch: testBranch, BaseCommit: base, HeadCommit: tip}); err != nil {
		t.Fatal(err)
	}
	err := e.svc.Store().SaveOriginIDs(t.Context(), []store.OriginID{
		{Kind: domain.KindTask, EntityID: e.taskID, StoreID: "k7q2", Display: 41},
	})
	if err != nil {
		t.Fatal(err)
	}

	res := e.mustOpen(t, Options{})
	if res.Outcome != OutcomeOpened || res.Drift == nil || !res.Drift.Clean() {
		t.Fatalf("result = %+v", res)
	}
	// Without the origin ID only the patch-id would find the rewritten commit.
	if got := res.Drift.Tasks; len(got) != 1 || got[0].Match != drift.MatchTrailer || got[0].Commit != tip {
		t.Errorf("tasks = %+v, want %s by trailer", got, tip)
	}
	if got := res.Drift.UnattributedCommits; len(got) != 0 {
		t.Errorf("unattributed = %+v", got)
	}
}

func TestOpenRefusesUnmetDependency(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{})
	e.dependency(t)
	_, err := e.open(t, Options{})
	wantErrorContains(t, err, errs.ErrNeedsHuman, "M-1 depends on M-2")
	e.wantNoCalls(t)
}

func TestOpenForceSkipsDependencyAndReadiness(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{})
	e.dependency(t)
	e.holdLock(t)
	e.advanceOrigin(t)
	res := e.mustOpen(t, Options{Force: true})
	if res.Outcome != OutcomeOpened {
		t.Errorf("outcome = %q", res.Outcome)
	}
	if len(res.DependencyWarnings) != 0 || len(res.ReadinessWarnings) != 0 || len(res.BaseWarnings) != 0 {
		t.Errorf("warnings = %+v", res)
	}
}

func TestOpenRefusesEachNotReadyCondition(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		setup func(t *testing.T, e *openEnv)
		want  string
	}{
		{"lock held", func(t *testing.T, e *openEnv) { e.holdLock(t) }, "a loop"},
		{"dirty branch", func(t *testing.T, e *openEnv) {
			gitCmd(t, e.dir, "switch", "--quiet", testBranch)
			writeFile(t, e.dir, "dirty.txt")
		}, "branch " + testBranch + " has uncommitted changes (dirty.txt)"},
		{"DONE task without commit", func(t *testing.T, e *openEnv) {
			if err := e.svc.RecordTaskCommit(t.Context(), e.taskID, ""); err != nil {
				t.Fatal(err)
			}
		}, "DONE with no recorded commit (T-1)"},
		{"milestone not DONE", func(t *testing.T, e *openEnv) { e.addTask(t, domain.StatusTodo, "") }, "M-1 is "},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newOpenEnv(t, openOpts{})
			c.setup(t, e)
			_, err := e.open(t, Options{})
			wantErrorContains(t, err, errs.ErrNeedsHuman, "milestone M-1 is not ready for a pull request:\n  - ", c.want, "pr create --milestone M-1, or pass --force")
			e.wantNoCalls(t)
			if e.remoteHas(t, e.origin, testBranch) {
				t.Error("branch pushed")
			}
		})
	}
}

func TestOpenListsEveryReason(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{})
	e.holdLock(t)
	gitCmd(t, e.dir, "switch", "--quiet", testBranch)
	writeFile(t, e.dir, "dirty.txt")
	if err := e.svc.RecordTaskCommit(t.Context(), e.taskID, ""); err != nil {
		t.Fatal(err)
	}
	e.addTask(t, domain.StatusTodo, "")
	_, err := e.open(t, Options{})
	wantErrorContains(t, err, errs.ErrNeedsHuman)
	if n := strings.Count(err.Error(), "\n  - "); n != 4 {
		t.Errorf("error lists %d reasons, want 4: %v", n, err)
	}
}

func TestOpenStaleBase(t *testing.T) {
	t.Parallel()
	t.Run("refuse", func(t *testing.T) {
		t.Parallel()
		e := newOpenEnv(t, openOpts{})
		e.advanceOrigin(t)
		before := gitCmd(t, e.dir, "rev-parse", "main")
		_, err := e.open(t, Options{})
		wantErrorContains(t, err, errs.ErrNeedsHuman, "behind origin/main")
		e.wantNoCalls(t)
		if after := gitCmd(t, e.dir, "rev-parse", "main"); after != before {
			t.Error("main moved in refuse mode")
		}
	})
	t.Run("sync", func(t *testing.T) {
		t.Parallel()
		e := newOpenEnv(t, openOpts{})
		e.cfg.Git.StaleBase = config.StaleBaseSync
		e.advanceOrigin(t)
		res := e.mustOpen(t, Options{})
		if res.Outcome != OutcomeOpened {
			t.Errorf("outcome = %q", res.Outcome)
		}
		if local, remote := gitCmd(t, e.dir, "rev-parse", "main"), gitCmd(t, e.origin, "rev-parse", "main"); local != remote {
			t.Errorf("main = %s, origin main = %s", local, remote)
		}
	})
}

func TestOpenUsesRepositoryRemoteURL(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{})
	e.mustOpen(t, Options{})
	if e.fake.gotURL != repoRemoteURL {
		t.Errorf("provider got %q, want %q", e.fake.gotURL, repoRemoteURL)
	}
}

func TestOpenUnsetProviderIsAnError(t *testing.T) {
	t.Parallel()
	for _, dry := range []bool{false, true} {
		t.Run(fmt.Sprintf("dry run %v", dry), func(t *testing.T) {
			t.Parallel()
			e := newOpenEnv(t, openOpts{})
			e.cfg.PR.Provider = ""
			d := e.deps()
			d.Provider = nil
			_, err := Open(t.Context(), d, e.mID, Options{DryRun: dry})
			wantErrorContains(t, err, nil, "pr.provider is not set")
			if e.remoteHas(t, e.origin, testBranch) {
				t.Error("branch pushed")
			}
		})
	}
}

func TestOpenRefusesArchivedInitiative(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{})
	if _, err := e.svc.ArchiveInitiative(t.Context(), e.iID, service.DocumentChoice{}); err != nil {
		t.Fatal(err)
	}
	_, err := e.open(t, Options{})
	wantErrorContains(t, err, service.ErrArchived)
	e.wantNoCalls(t)
	if e.remoteHas(t, e.origin, testBranch) {
		t.Error("branch pushed")
	}
}

const issueLine = "Source issue: owner/repo#12 (https://github.com/owner/repo/issues/12)\n"

func (e *openEnv) link(t *testing.T, writeBack bool, provider string) {
	t.Helper()
	src := domain.InitiativeSource{
		InitiativeID: e.iID, Provider: "github", Namespace: "owner", Repository: "repo", IssueNumber: 12,
		URL: "https://github.com/owner/repo/issues/12", Revision: "r1",
	}
	if err := e.svc.Store().CreateInitiativeSource(t.Context(), &src); err != nil {
		t.Fatal(err)
	}
	e.cfg.IssueTracker.Provider = provider
	e.cfg.IssueTracker.WriteBack = writeBack
}

func TestOpenWritesIssueLineWhenLinked(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{})
	e.link(t, true, config.IssueTrackerGitHub)
	res := e.mustOpen(t, Options{})
	if !strings.Contains(e.fake.gotRequest.Body, "\n"+issueLine+"\n") || e.fake.gotRequest != res.Request {
		t.Errorf("body sent = %q", e.fake.gotRequest.Body)
	}
}

func TestOpenOmitsLineWhenWriteBackOff(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{})
	e.link(t, false, config.IssueTrackerGitHub)
	e.mustOpen(t, Options{})
	if strings.Contains(e.fake.gotRequest.Body, "Source issue") {
		t.Errorf("body sent = %q", e.fake.gotRequest.Body)
	}
}

func TestOpenOmitsLineWhenProviderNone(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{})
	e.link(t, true, config.IssueTrackerNone)
	e.mustOpen(t, Options{})
	if strings.Contains(e.fake.gotRequest.Body, "Source issue") {
		t.Errorf("body sent = %q", e.fake.gotRequest.Body)
	}
}

func TestOpenWithoutSourceHasNoLine(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{})
	e.cfg.IssueTracker.Provider = config.IssueTrackerGitHub
	e.cfg.IssueTracker.WriteBack = true
	e.mustOpen(t, Options{})
	if strings.Contains(e.fake.gotRequest.Body, "Source issue") {
		t.Errorf("body sent = %q", e.fake.gotRequest.Body)
	}
}

func TestOpenAdoptedPullRequestIsNotEdited(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{})
	e.link(t, true, config.IssueTrackerGitHub)
	e.fake.found = &pr.PullRequest{Namespace: "acme", Repository: "widgets", Number: 3, URL: "found-url"}
	res := e.mustOpen(t, Options{})
	if res.Outcome != OutcomeAdopted {
		t.Errorf("outcome = %q", res.Outcome)
	}
	if got := e.fake.all(); len(got) != 1 || !strings.HasPrefix(got[0], "FindOpen ") {
		t.Errorf("calls = %q, want only FindOpen", got)
	}
}

func TestOpenDryRunShowsLine(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{})
	e.link(t, true, config.IssueTrackerGitHub)
	res := e.mustOpen(t, Options{DryRun: true})
	if !strings.Contains(res.Request.Body, "\n"+issueLine+"\n") {
		t.Errorf("request body = %q", res.Request.Body)
	}
}

func TestOpenDryRunOneOffBranch(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{})
	ctx := t.Context()
	svc := e.svc.WithImplicit()
	v, err := svc.CreateOneOff(ctx, service.OneOffInput{Title: "Fix login bug", Description: "d", AcceptanceCriteria: "c"})
	if err != nil {
		t.Fatal(err)
	}
	w, err := svc.ResolveWork(ctx, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	d := e.deps()
	d.Service = svc
	res, err := Open(ctx, d, w.MilestoneID, Options{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	want := "ralph/" + strings.ToLower(v.ID) + "-fix-login-bug"
	if res.Request.SourceBranch != want || res.Branch != want {
		t.Errorf("SourceBranch = %q, Branch = %q; want %q", res.Request.SourceBranch, res.Branch, want)
	}
}
