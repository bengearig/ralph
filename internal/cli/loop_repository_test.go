package cli

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/basebranch"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/loop"
	"github.com/bengearig/ralph/internal/pr"
	"github.com/bengearig/ralph/internal/pullrequest"
)

const (
	apiURL = "https://git.example.test/acme/api.git"

	notInAPI    = `belongs to repository "widget", but this clone is of repository "api"; run this in a clone of "widget"`
	notInWidget = `belongs to repository "api", but this clone is of repository "widget"; run this in a clone of "api"`
)

// repositoryClone connects a clone of a second repository, api, whose base
// branch is trunk.
func (c *loopClone) repositoryClone() *loopClone {
	c.t.Helper()
	e := c.newCheckout()
	bare := c.t.TempDir()
	gitIn(c.t, bare, "init", "-q", "--bare", "-b", "trunk")
	gitIn(c.t, e.dir, "init", "-q", "-b", "trunk")
	identify(c.t, e.dir)
	gitIn(c.t, e.dir, "remote", "add", "origin", apiURL)
	e.mustJoin("--base-branch", "trunk")
	gitIn(c.t, e.dir, "add", "-A", "--", ".", ":(exclude).ralph")
	gitIn(c.t, e.dir, "commit", "-q", "-m", "api base")
	gitIn(c.t, e.dir, "push", "-q", bare, "trunk")
	return wrapClone(c.t, e, bare, apiURL)
}

// newTwoRepositories plans, in I-1, M-1 of the primary repository widget, M-2
// of api and M-3 of widget depending on M-2, and the one-off T-4 of api.
func newTwoRepositories(t *testing.T) (widget, api *loopClone) {
	t.Helper()
	widget = newLoopClone(t, 1)
	api = widget.repositoryClone()
	widget.ok("milestone", "create", "I-1", "Serve them", "--repo", "api")
	widget.ok("milestone", "create", "I-1", "Show them", "--depends-on", "M-2")
	for i, m := range []string{"M-2", "M-3"} {
		id := []string{"T-2", "T-3"}[i]
		widget.ok("task", "create", m, "More", "--description", "Make it.")
		widget.ok("task", "update", id, "--criteria", "It exists.")
		widget.ok("task", "status", id, "TODO")
	}
	widget.ok("task", "quick", "Fix the route", "--repo", "api", "--description", "Fix it.", "--criteria", "Fixed.")
	return widget, api
}

type libraryClone struct {
	deps pullrequest.Deps
	fake *fakePRProvider
	// remoteURL is the one the last provider was built for.
	remoteURL string
}

// library opens pull requests with a fake provider of its own.
func (c *loopClone) library() *libraryClone {
	c.t.Helper()
	l := &libraryClone{fake: &fakePRProvider{created: pr.PullRequest{Namespace: "acme", Repository: "api", Number: 7}}}
	l.deps = pullrequest.Deps{
		Service: c.client(), Config: c.settings(), ProjectDir: c.dir,
		Provider: func(_ *config.Config, remoteURL string) (pr.Provider, error) {
			l.remoteURL = remoteURL
			return l.fake, nil
		},
	}
	return l
}

func (c *loopClone) merge(milestoneID int64) (basebranch.MergeResult, error) {
	c.t.Helper()
	return basebranch.Merge(c.t.Context(), c.client().WithImplicit(), c.settings(), c.dir, milestoneID, basebranch.MergeOptions{})
}

func (c *loopClone) sync() (basebranch.SyncResult, error) {
	c.t.Helper()
	return basebranch.Sync(c.t.Context(), c.client(), c.settings(), c.dir, basebranch.SyncOptions{})
}

func (c *loopClone) plan(args ...string) loop.Plan {
	c.t.Helper()
	var plan loop.Plan
	if err := json.Unmarshal([]byte(c.ok(append([]string{"loop", "--dry-run", "--json"}, args...)...)), &plan); err != nil {
		c.t.Fatal(err)
	}
	return plan
}

// stops requires the chain to wait for a person, saying each of parts.
func (c *loopClone) stops(parts ...string) {
	c.t.Helper()
	out, err := c.command("loop", "--initiative", "I-1")
	if !errors.Is(err, errs.ErrNeedsHuman) {
		c.t.Errorf("loop --initiative = %v, want one needing a person\n%s", err, out)
		return
	}
	wantOutput(c.t, out, parts...)
}

func wantInvalid(t *testing.T, err error, message string) {
	t.Helper()
	if !errors.Is(err, domain.ErrInvalid) || errors.Is(err, errs.ErrNeedsHuman) {
		t.Errorf("error = %v, want an invalid input", err)
		return
	}
	wantOutput(t, err.Error(), message)
}

// callTool calls an MCP tool and returns what it answered and whether it failed.
func callTool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return toolText(res), res.IsError
}

func TestConnectedCloneRefusesAnotherRepository(t *testing.T) {
	t.Parallel()
	widget, api := newTwoRepositories(t)

	for _, run := range []struct {
		clone   *loopClone
		args    []string
		message string
	}{
		{widget, []string{"loop", "--milestone", "M-2"}, "M-2 " + notInWidget},
		{widget, []string{"loop", "--milestone", "M-2", "--dry-run"}, "M-2 " + notInWidget},
		{widget, []string{"loop", "--milestone", "M-2", "--force"}, "M-2 " + notInWidget},
		{widget, []string{"loop", "--task", "T-4"}, "T-4 " + notInWidget},
		{widget, []string{"milestone", "reconcile", "M-2"}, "M-2 " + notInWidget},
		{widget, []string{"milestone", "reconcile", "T-4"}, "T-4 " + notInWidget},
		{api, []string{"loop", "--milestone", "M-1"}, "M-1 " + notInAPI},
		{api, []string{"milestone", "reconcile", "M-1"}, "M-1 " + notInAPI},
	} {
		_, err := run.clone.command(run.args...)
		wantInvalid(t, err, run.message)
	}
	l := widget.library()
	_, err := widget.merge(2)
	wantInvalid(t, err, "M-2 "+notInWidget)
	_, err = pullrequest.Open(t.Context(), l.deps, 2, pullrequest.Options{})
	wantInvalid(t, err, "M-2 "+notInWidget)
	_, err = pullrequest.Unlink(t.Context(), l.deps.Service, l.deps.Config, 2)
	wantInvalid(t, err, "M-2 "+notInWidget)
	if calls := l.fake.allCalls(); len(calls) != 0 {
		t.Errorf("provider calls = %q", calls)
	}

	cs, stop := widget.mcp()
	defer stop()
	if text, failed := callTool(t, cs, "milestone_drift", map[string]any{"milestone_id": "M-2"}); !failed || !strings.Contains(text, notInWidget) {
		t.Errorf("milestone_drift = %q, failed %v", text, failed)
	}
	if text, failed := callTool(t, cs, "milestone_reconcile", map[string]any{"milestone_id": "M-2", "accept": true}); !failed || !strings.Contains(text, notInWidget) {
		t.Errorf("milestone_reconcile = %q, failed %v", text, failed)
	}
	if n := widget.fake.calls.Load() + api.fake.calls.Load(); n != 0 {
		t.Errorf("%d sessions ran", n)
	}
	if claims := widget.claims(); len(claims) != 0 {
		t.Errorf("claims = %+v", claims)
	}
}

func TestConnectedClonesWorkTheirOwnRepository(t *testing.T) {
	t.Parallel()
	widget, api := newTwoRepositories(t)

	api.stops(`stopped at M-1: belongs to repository "widget", not this clone's repository "api"; ` +
		`run ralph loop --initiative I-1 in a clone of "widget"`)
	widget.ok("loop", "--initiative", "I-1")
	if _, err := widget.merge(1); err != nil {
		t.Fatal(err)
	}
	gitIn(t, widget.dir, "push", "-q", "origin", "main")
	widget.stops(`stopped at M-2: belongs to repository "api", not this clone's repository "widget"; ` +
		`run ralph loop --initiative I-1 in a clone of "api"`)

	if base := api.plan("--milestone", "M-2").BaseBranch; base != "trunk" {
		t.Errorf("base branch = %q, want trunk", base)
	}
	api.ok("loop", "--initiative", "I-1")
	m, err := api.client().GetMilestone(t.Context(), 2)
	if err != nil || m.Status != domain.MilestoneDone || m.Branch == "" {
		t.Fatalf("M-2 = %+v, %v", m, err)
	}
	gitIn(t, api.dir, "merge-base", "--is-ancestor", "trunk", m.Branch)
	widget.stops(`stopped at M-2: belongs to repository "api"`,
		`in a clone of "api", run ralph milestone merge M-2, or ralph sync once its pull request is merged`)

	// The dependency is judged by its record, which is not there yet.
	_, err = widget.command("loop", "--milestone", "M-3")
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("loop M-3 = %v", err)
	}
	wantOutput(t, err.Error(), `M-3 depends on M-2, which is in repository "api" and not recorded as merged; `+
		`in a clone of "api", run ralph milestone merge M-2`)
	cs, stop := widget.mcp()
	if text, failed := callTool(t, cs, "milestone_get", map[string]any{"id": "M-3"}); failed || !strings.Contains(text, "not recorded as merged") {
		t.Errorf("milestone_get = %q, failed %v", text, failed)
	}
	stop()
	cs, stop = api.mcp()
	if text, failed := callTool(t, cs, "milestone_drift", map[string]any{"milestone_id": "M-2"}); failed {
		t.Errorf("milestone_drift in api = %q", text)
	}
	stop()

	// Initiative branches are the primary repository's.
	_, err = api.command("loop", "--initiative", "I-1", "--merge")
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("--merge in api = %v", err)
	}
	wantOutput(t, err.Error(), `initiative branches are kept in the primary repository "widget", but this clone is of repository "api"`)

	l := api.library()
	res, err := pullrequest.Open(t.Context(), l.deps, 2, pullrequest.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if l.remoteURL != apiURL || res.Request.DestinationBranch != "trunk" || res.PullRequest == nil {
		t.Errorf("pull request from %q: %+v", l.remoteURL, res)
	}
	other := widget.library()
	unlinked, err := pullrequest.UnlinkInitiative(t.Context(), other.deps.Service, other.deps.Config, 1)
	if err != nil || len(unlinked) != 0 {
		t.Errorf("unlink --initiative in widget = %+v, %v", unlinked, err)
	}
	unlinked, err = pullrequest.UnlinkInitiative(t.Context(), l.deps.Service, l.deps.Config, 1)
	if err != nil || len(unlinked) != 1 || unlinked[0].Milestone != "M-2" {
		t.Errorf("unlink --initiative in api = %+v, %v", unlinked, err)
	}

	// The hosting service merges M-2; only a sync in api records it.
	gitIn(t, api.dir, "push", "-q", "origin", m.Branch+":trunk")
	synced, err := widget.sync()
	if err != nil || synced.BaseBranch != "main" || len(synced.RecordedMerges) != 0 || len(synced.Warnings) != 0 {
		t.Errorf("sync in widget = %+v, %v", synced, err)
	}
	gitIn(t, api.dir, "switch", "-q", "trunk")
	synced, err = api.sync()
	if err != nil || synced.BaseBranch != "trunk" || !synced.Synced || strings.Join(synced.RecordedMerges, " ") != "M-2" {
		t.Errorf("sync in api = %+v, %v", synced, err)
	}
	widget.ok("loop", "--initiative", "I-1")
	if m, err := widget.client().GetMilestone(t.Context(), 3); err != nil || m.Status != domain.MilestoneDone {
		t.Errorf("M-3 = %+v, %v", m, err)
	}

	api.ok("loop", "--task", "T-4")
	work, err := api.client().ResolveWork(t.Context(), "T-4")
	if err != nil {
		t.Fatal(err)
	}
	_, err = widget.merge(work.MilestoneID)
	wantInvalid(t, err, "T-4 "+notInWidget)
	merged, err := api.merge(work.MilestoneID)
	if err != nil || !merged.Merged || !merged.MergedRecorded || merged.BaseBranch != "trunk" {
		t.Errorf("merge T-4 in api = %+v, %v", merged, err)
	}
	if n, m := widget.fake.calls.Load(), api.fake.calls.Load(); n != 2 || m != 2 {
		t.Errorf("sessions: widget %d, api %d, want 2 each", n, m)
	}
}

// An initiative branch of the primary repository does not concern another one.
func TestConnectedSecondaryCloneLeavesInitiativeBranches(t *testing.T) {
	t.Parallel()
	widget := newLoopClone(t, 1)
	api := widget.repositoryClone()
	widget.ok("loop", "--initiative", "I-1", "--merge")
	widget.ok("milestone", "create", "I-1", "Serve them", "--repo", "api")
	widget.ok("task", "create", "M-2", "More", "--description", "Make it.")
	widget.ok("task", "update", "T-2", "--criteria", "It exists.")
	widget.ok("task", "status", "T-2", "TODO")

	plan := api.plan("--milestone", "M-2")
	if plan.BaseBranch != "trunk" || plan.InitiativeBranch != "" {
		t.Errorf("plan = from %q, initiative branch %q", plan.BaseBranch, plan.InitiativeBranch)
	}
	api.ok("loop", "--milestone", "M-2")

	l := api.library()
	_, err := pullrequest.OpenInitiative(t.Context(), l.deps, 1, pullrequest.Options{DryRun: true})
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("pr create --initiative = %v", err)
	}
	wantOutput(t, err.Error(), `run this in a clone of "widget"`)
	res, err := pullrequest.Open(t.Context(), l.deps, 2, pullrequest.Options{})
	if err != nil || len(res.InitiativeWarnings) != 0 || res.Request.DestinationBranch != "trunk" {
		t.Errorf("pr create = %+v, %v", res, err)
	}
	synced, err := api.sync()
	if err != nil || len(synced.RetiredBranches) != 0 || len(synced.Warnings) != 0 {
		t.Errorf("sync = %+v, %v", synced, err)
	}

	for _, args := range [][]string{{"initiative", "drop-branch", "I-1"}, {"initiative", "drop-branch", "I-1", "--force"}} {
		if _, err := api.command(args...); !errors.Is(err, errs.ErrNeedsHuman) {
			t.Errorf("%v = %v, want one needing a person", args, err)
		}
	}
	wantOutput(t, widget.ok("initiative", "drop-branch", "I-1", "--force"), "dropped")
}

func TestConnectedCloneOfAnUnboundRepository(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 1)
	c.rt.Environ = append(c.rt.Environ, "RALPH_REMOTE__REPOSITORY=gone")
	const again = `remote.repository "gone" is not a repository of the project on the server; run ` + "`ralph connect`" + ` again`

	for _, args := range [][]string{
		{"loop", "--milestone", "M-1"},
		{"loop", "--milestone", "M-1", "--dry-run"},
		{"loop", "--initiative", "I-1"},
		{"loop", "--initiative", "I-1", "--merge"},
		{"milestone", "reconcile", "M-1"},
	} {
		_, err := c.command(args...)
		wantInvalid(t, err, again)
	}
	l := c.library()
	_, err := c.merge(1)
	wantInvalid(t, err, again)
	_, err = c.sync()
	wantInvalid(t, err, again)
	_, err = pullrequest.Open(t.Context(), l.deps, 1, pullrequest.Options{})
	wantInvalid(t, err, again)
	if n := c.fake.calls.Load(); n != 0 {
		t.Errorf("%d sessions ran", n)
	}
}
