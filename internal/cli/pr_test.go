package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/pr"
	"github.com/bengearig/ralph/internal/pullrequest"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/testexec"
)

const prURL = "https://github.com/acme/widgets/pull/7"

// prFakes maps a project name to the fake provider its commands use, so
// parallel tests share the one replacement of newPRProvider.
var prFakes sync.Map

func init() {
	real := newPRProvider
	newPRProvider = func(cfg *config.Config, remoteURL string) (pr.Provider, error) {
		if f, ok := prFakes.Load(cfg.Project.Name); ok {
			return f.(*fakePRProvider), nil
		}
		return real(cfg, remoteURL)
	}
}

// fakePRProvider records its calls.
type fakePRProvider struct {
	mu          sync.Mutex
	calls       []string
	found       *pr.PullRequest
	created     pr.PullRequest
	validateErr error
}

func (f *fakePRProvider) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakePRProvider) Name() string { return "github" }

func (f *fakePRProvider) Validate() error {
	f.record("Validate")
	return f.validateErr
}

func (f *fakePRProvider) FindOpen(_ context.Context, source, destination string) (pr.PullRequest, bool, error) {
	f.record("FindOpen " + source + " " + destination)
	if f.found != nil {
		return *f.found, true, nil
	}
	return pr.PullRequest{}, false, nil
}

func (f *fakePRProvider) Create(_ context.Context, _ pr.Request) (pr.PullRequest, error) {
	f.record("Create")
	return f.created, nil
}

// apiCalls returns the calls that reach the hosting service.
func (f *fakePRProvider) apiCalls() []string {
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

func (f *fakePRProvider) allCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// prEnv is a loop environment whose milestone M-1 is DONE on its branch, with
// a fake pull request provider.
type prEnv struct {
	*loopEnv
	fake   *fakePRProvider
	branch string
}

func newPREnv(t *testing.T) *prEnv {
	t.Helper()
	e := &prEnv{loopEnv: newLoopEnv(t, 1)}
	e.branch = e.plan("M-1").Branch
	if out, err := e.loop("--milestone", "M-1"); err != nil {
		t.Fatalf("loop: %v\n%s", err, out)
	}
	e.fake = e.fakeProvider()
	return e
}

// fakeProvider gives the environment's commands a fake pull request provider.
func (e *loopEnv) fakeProvider() *fakePRProvider {
	f := &fakePRProvider{created: pr.PullRequest{Namespace: "acme", Repository: "widgets", Number: 7, URL: "provider-url"}}
	name := strings.TrimPrefix(e.rt.Environ[0], "RALPH_PROJECT__NAME=")
	prFakes.Store(name, f)
	e.t.Cleanup(func() { prFakes.Delete(name) })
	return f
}

func (e *prEnv) create(args ...string) (string, error) {
	e.t.Helper()
	return e.run(append([]string{"pr", "create", "--milestone", "M-1"}, args...)...)
}

func (e *prEnv) mustCreate(args ...string) string {
	e.t.Helper()
	out, err := e.create(args...)
	if err != nil {
		e.t.Fatalf("pr create %v: %v\n%s", args, err, e.errOut)
	}
	return out
}

func (e *prEnv) remoteHas() bool {
	e.t.Helper()
	return exec.CommandContext(context.Background(), "git", "-C", e.remote, "rev-parse", "--verify", "--quiet", "refs/heads/"+e.branch).Run() == nil
}

func (e *prEnv) holdLock() {
	e.t.Helper()
	path := config.LoopLockPath(e.rt.WorkDir, &config.Config{})
	lock, err := looplock.Acquire(path, "milestone M-9")
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = lock.Release() })
}

func (e *prEnv) wantNoProviderCalls() {
	e.t.Helper()
	if got := e.fake.allCalls(); len(got) != 0 {
		e.t.Errorf("provider calls = %q, want none", got)
	}
}

func TestPRCreateOpensAndRecords(t *testing.T) {
	t.Parallel()
	e := newPREnv(t)
	out := e.mustCreate()
	if out != "opened "+prURL+"\n" {
		t.Errorf("output = %q", out)
	}
	if !e.remoteHas() {
		t.Error("branch not pushed")
	}
	if got, want := e.fake.apiCalls(), []string{"FindOpen " + e.branch + " main", "Create"}; !slices.Equal(got, want) {
		t.Errorf("API calls = %q, want %q", got, want)
	}
	if m := e.milestone("M-1"); m.PullRequest == nil || m.PullRequest.Number != 7 || m.PullRequest.Namespace != "acme" {
		t.Errorf("milestone pull request = %+v", m.PullRequest)
	}
	mustContain(t, e.mustRun("milestone", "show", "M-1"), "Pull request:  "+prURL)
}

func TestPRCreateJSONOpened(t *testing.T) {
	t.Parallel()
	e := newPREnv(t)
	var got struct {
		Outcome     string                  `json:"outcome"`
		Pushed      bool                    `json:"pushed"`
		Remote      string                  `json:"remote"`
		PullRequest service.PullRequestView `json:"pull_request"`
	}
	e.mustJSON(&got, "pr", "create", "--milestone", "M-1")
	want := service.PullRequestView{Provider: "github", Namespace: "acme", Repository: "widgets", Number: 7, URL: prURL}
	if got.Outcome != "opened" || !got.Pushed || got.Remote != "origin" || got.PullRequest != want {
		t.Errorf("result = %+v", got)
	}
}

func TestPRCreateAdoptsOpenPullRequest(t *testing.T) {
	t.Parallel()
	e := newPREnv(t)
	e.fake.found = &pr.PullRequest{Namespace: "acme", Repository: "widgets", Number: 3}
	if out := e.mustCreate(); out != "adopted https://github.com/acme/widgets/pull/3\n" {
		t.Errorf("output = %q", out)
	}
	if slices.Contains(e.fake.apiCalls(), "Create") {
		t.Errorf("API calls = %q", e.fake.apiCalls())
	}
	if m := e.milestone("M-1"); m.PullRequest == nil || m.PullRequest.Number != 3 {
		t.Errorf("milestone pull request = %+v", m.PullRequest)
	}
}

func TestPRCreateExists(t *testing.T) {
	t.Parallel()
	e := newPREnv(t)
	e.mustCreate()
	before := e.fake.allCalls()
	if out := e.mustCreate(); out != "exists "+prURL+"\n" {
		t.Errorf("output = %q", out)
	}
	if after := e.fake.allCalls(); !slices.Equal(before, after) {
		t.Errorf("second run called the provider: %q then %q", before, after)
	}
}

func TestPRCreateRecordingFailureReportsLink(t *testing.T) {
	t.Parallel()
	e := newPREnv(t)
	e.fake.created.Number = 0
	_, err := e.create()
	if err == nil {
		t.Fatal("create succeeded although the pull request cannot be recorded")
	}
	mustContain(t, err.Error(), "the pull request exists", "https://github.com/acme/widgets/pull/0", "rerunning pr create adopts it")
	if e.milestone("M-1").PullRequest != nil {
		t.Error("a pull request was recorded")
	}
}

func TestPRCreateDryRun(t *testing.T) {
	t.Parallel()
	e := newPREnv(t)
	out := e.mustCreate("--dry-run")
	mustContain(t, out,
		"provider: github\n",
		"title:    M-1: Work\n",
		"branches: "+e.branch+" → main\n",
		"drift:    unchanged (",
		"draft:    ",
		"push:     origin "+e.branch+" (not pushed in a dry run)\n",
		"\n\n",
	)
	if strings.Contains(out, "already recorded") {
		t.Errorf("output names a recorded pull request:\n%s", out)
	}
	if e.errOut.Len() != 0 {
		t.Errorf("stderr = %q", e.errOut)
	}
	if e.remoteHas() {
		t.Error("branch pushed in a dry run")
	}
	if got := e.fake.apiCalls(); len(got) != 0 {
		t.Errorf("API calls = %q", got)
	}
	if e.milestone("M-1").PullRequest != nil {
		t.Error("a pull request was recorded")
	}
}

func TestPRCreateDryRunRecorded(t *testing.T) {
	t.Parallel()
	e := newPREnv(t)
	e.mustCreate()
	out := e.mustCreate("--dry-run")
	mustContain(t, out, "pull request: "+prURL+" (already recorded; nothing would be pushed or opened)\n")
}

func TestPRCreateDryRunJSON(t *testing.T) {
	t.Parallel()
	e := newPREnv(t)
	var res pullrequest.Result
	e.mustJSON(&res, "pr", "create", "--milestone", "M-1", "--dry-run")
	if !res.DryRun || res.Milestone != "M-1" || res.Provider != "github" || res.Branch != e.branch || res.Remote != "origin" {
		t.Errorf("result = %+v", res)
	}
	if res.Request.SourceBranch != e.branch || res.Request.DestinationBranch != "main" || res.Drift == nil || !res.Drift.Clean() {
		t.Errorf("request = %+v, drift = %+v", res.Request, res.Drift)
	}
	if res.Outcome != "" || res.Pushed || res.PullRequest != nil || e.remoteHas() {
		t.Errorf("a dry run acted: %+v", res)
	}
}

func TestPRCreateDryRunReportsWarnings(t *testing.T) {
	t.Parallel()
	e := newPREnv(t)
	e.fake.validateErr = errors.New("token missing")
	e.mustRun("milestone", "create", "I-1", "Prerequisite")
	e.mustRun("milestone", "update", "M-1", "--depends-on", "M-2")
	e.holdLock()
	e.advanceRemote()
	e.git("switch", "-q", e.branch)
	e.git("commit", "-q", "--allow-empty", "-m", "extra")
	e.git("switch", "-q", "main")

	out := e.mustCreate("--dry-run")
	mustContain(t, e.errOut.String(),
		"warning: provider is not ready:\ntoken missing\n",
		"M-1 depends on M-2",
		"would refuse",
		"loop",
	)
	mustContain(t, out, "drift:    ", "state:    ", "commits beyond the recorded head")
	if strings.Contains(out, "drift:    unchanged") {
		t.Errorf("drift not reported:\n%s", out)
	}
}

func TestPRCreateFailedPushExitsThree(t *testing.T) {
	t.Parallel()
	e := newPREnv(t)
	hook := filepath.Join(e.remote, "hooks", "pre-receive")
	if err := testexec.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := e.create()
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v, want ErrNeedsHuman", err)
	}
	mustContain(t, err.Error(), "pushing "+e.branch+" to origin failed")
	e.wantNoProviderCalls()
}

func TestPRCreateRefusesDrift(t *testing.T) {
	t.Parallel()
	e := newPREnv(t)
	e.git("switch", "-q", e.branch)
	e.git("commit", "-q", "--allow-empty", "-m", "extra")
	e.git("switch", "-q", "main")
	_, err := e.create()
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v, want ErrNeedsHuman", err)
	}
	mustContain(t, err.Error(), names.Binary+" milestone reconcile M-1")
	if e.remoteHas() {
		t.Error("branch pushed")
	}
	e.wantNoProviderCalls()
}

func TestPRCreateRefusesWhileLoopHoldsLock(t *testing.T) {
	t.Parallel()
	e := newPREnv(t)
	e.holdLock()
	_, err := e.create()
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v, want ErrNeedsHuman", err)
	}
	mustContain(t, err.Error(), "milestone M-1 is not ready for a pull request", "a loop (pid", "--force")
	if e.remoteHas() {
		t.Error("branch pushed")
	}
}

func TestPRCreateListsEveryReason(t *testing.T) {
	t.Parallel()
	e := newPREnv(t)
	e.holdLock()
	e.git("switch", "-q", e.branch)
	if err := os.WriteFile(filepath.Join(e.rt.WorkDir, "dirty.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.mustRun("task", "create", "M-1", "more work")
	_, err := e.create()
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v, want ErrNeedsHuman", err)
	}
	if n := strings.Count(err.Error(), "\n  - "); n != 3 {
		t.Errorf("error lists %d reasons, want 3: %v", n, err)
	}
	mustContain(t, err.Error(), "a loop", "uncommitted changes", "not DONE")
}

func TestPRCreateForceSkipsReadiness(t *testing.T) {
	t.Parallel()
	e := newPREnv(t)
	e.holdLock()
	if out := e.mustCreate("--force"); out != "opened "+prURL+"\n" {
		t.Errorf("output = %q", out)
	}
}

func TestPRCreateProviderUnset(t *testing.T) {
	t.Parallel()
	for _, dry := range []bool{false, true} {
		name := "real run"
		args := []string(nil)
		if dry {
			name, args = "dry run", []string{"--dry-run"}
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newPREnv(t)
			prFakes.Delete(strings.TrimPrefix(e.rt.Environ[0], "RALPH_PROJECT__NAME="))
			_, err := e.create(args...)
			if err == nil {
				t.Fatal("create succeeded without pr.provider")
			}
			mustContain(t, err.Error(), "pr.provider", "github", "bitbucket_cloud")
			if e.remoteHas() {
				t.Error("branch pushed")
			}
		})
	}
}

func TestPRCreateHelpDescribesReadiness(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	out := e.mustRun("pr", "create", "--help")
	mustContain(t, out,
		"never forced", "git.remote", "exists", "adopted", "opened", "--dry-run", "exit code 3",
		names.Binary+" milestone reconcile", "depends on", "stale", "a loop is\nrunning in the project",
		"uncommitted", "no recorded commit", "not DONE", "Every reason is listed", "--force",
	)
}

func TestPRUnlink(t *testing.T) {
	t.Parallel()
	e := newPREnv(t)
	e.mustCreate()
	prFakes.Delete(strings.TrimPrefix(e.rt.Environ[0], "RALPH_PROJECT__NAME="))
	e.rt.Environ = append(e.rt.Environ, "RALPH_PR__PROVIDER=")

	if out := e.mustRun("pr", "unlink", "--milestone", "M-1"); out != "unlinked "+prURL+"\n" {
		t.Errorf("output = %q", out)
	}
	if e.milestone("M-1").PullRequest != nil {
		t.Error("the pull request is still recorded")
	}
	if out := e.mustRun("pr", "unlink", "--milestone", "M-1"); out != "nothing to unlink\n" {
		t.Errorf("second output = %q", out)
	}

	var got struct {
		Milestone string                   `json:"milestone"`
		Unlinked  *service.PullRequestView `json:"unlinked"`
	}
	e.mustJSON(&got, "pr", "unlink", "--milestone", "M-1")
	if got.Milestone != "M-1" || got.Unlinked != nil {
		t.Errorf("empty JSON = %+v", got)
	}
	e.fake.found = nil
	prFakes.Store(strings.TrimPrefix(e.rt.Environ[0], "RALPH_PROJECT__NAME="), e.fake)
	e.mustCreate()
	e.mustJSON(&got, "pr", "unlink", "--milestone", "M-1")
	if got.Milestone != "M-1" || got.Unlinked == nil || got.Unlinked.URL != prURL || got.Unlinked.Number != 7 {
		t.Errorf("JSON = %+v", got)
	}
	raw := e.mustRun("pr", "unlink", "--milestone", "M-1", "--json")
	var keys map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &keys); err != nil || len(keys) != 2 || string(keys["unlinked"]) != "null" {
		t.Errorf("JSON %q: %v", raw, err)
	}
}

func TestPRFlags(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	for _, sub := range []string{"create", "unlink"} {
		if _, err := e.run("pr", sub); err == nil || !strings.Contains(err.Error(), "milestone") {
			t.Errorf("pr %s without --milestone: err = %v", sub, err)
		}
		_, err := e.run("pr", sub, "--milestone", "T-1")
		if err == nil {
			t.Fatalf("pr %s accepted T-1 as a milestone", sub)
		}
		mustContain(t, err.Error(), "--milestone", "T-1", "milestone")
	}
}
