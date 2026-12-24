package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/basebranch"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/loop"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/pullrequest"
	"github.com/bengearig/ralph/internal/remote"
	"github.com/bengearig/ralph/internal/service"
)

const otherHolder = "other-clone"

// loopClone is a connected clone that can run the loop against a bare remote
// with a fake harness.
type loopClone struct {
	*connectEnv
	bare string
	fake *fakeLoopHarness
}

// newLoopClone plans milestone M-1 of I-1 with tasks TODO tasks.
func newLoopClone(t *testing.T, tasks int) *loopClone {
	t.Helper()
	e := connectedEnv(t)
	bare := t.TempDir()
	gitIn(t, bare, "init", "-q", "--bare", "-b", "main")
	identify(t, e.dir)
	gitIn(t, e.dir, "add", "-A", "--", ".", ":(exclude)"+names.ProjectDir)
	gitIn(t, e.dir, "commit", "-q", "-m", "base")
	gitIn(t, e.dir, "push", "-q", bare, "main")
	c := wrapClone(t, e, bare, cloneURL)

	c.ok("initiative", "create", "Widgets")
	c.ok("milestone", "create", "I-1", "Build them")
	for range tasks {
		c.ok("task", "create", "M-1", "A widget", "--description", "Make it.")
	}
	for i := range tasks {
		id := "T-" + string(rune('1'+i))
		c.ok("task", "update", id, "--criteria", "It exists.")
		c.ok("task", "status", id, "TODO")
	}
	return c
}

func identify(t *testing.T, dir string) {
	t.Helper()
	gitIn(t, dir, "config", "user.name", "Test")
	gitIn(t, dir, "config", "user.email", "test@example.com")
}

// wrapClone sends fetches from the clone's origin, origin, to bare and gives it
// a fake harness.
func wrapClone(t *testing.T, e *connectEnv, bare, origin string) *loopClone {
	t.Helper()
	gitIn(t, e.dir, "config", "url."+bare+".insteadOf", origin)
	name := strings.ReplaceAll(t.Name(), "/", "_") + filepath.Base(e.dir) + filepath.Base(filepath.Dir(e.dir))
	e.rt.Environ = append(e.rt.Environ, "RALPH_PROJECT__NAME="+name)
	c := &loopClone{connectEnv: e, bare: bare}
	c.fake = &fakeLoopHarness{}
	c.fake.behave = func(_ context.Context, taskID string) (harness.Result, error) { return c.finish(taskID) }
	loopFakes.Store(name, c.fake)
	t.Cleanup(func() { loopFakes.Delete(name) })
	return c
}

// secondClone is another checkout of the same repository and project, on the
// same server.
func (c *loopClone) secondClone() *loopClone {
	c.t.Helper()
	e := c.newCheckout()
	gitIn(c.t, e.dir, "clone", "-q", c.bare, ".")
	identify(c.t, e.dir)
	gitIn(c.t, e.dir, "remote", "set-url", "origin", cloneURL)
	e.mustJoin()
	return wrapClone(c.t, e, c.bare, cloneURL)
}

// newCheckout is an empty directory with its own user, not yet connected.
func (c *loopClone) newCheckout() *connectEnv {
	c.t.Helper()
	rt, _, _ := testRuntime(c.t)
	configDir := c.t.TempDir()
	rt.ConfigDir = func() (string, error) { return configDir, nil }
	rt.Environ = []string{"RALPH_API_KEY=" + c.key}
	rt.DetectFileSystem = c.rt.DetectFileSystem
	return &connectEnv{t: c.t, rt: rt, url: c.url, key: c.key, build: c.build, server: c.server, dir: rt.WorkDir, configDir: configDir}
}

// finish writes a file for the task and sets it DONE, as a session would.
func (c *loopClone) finish(taskID string) (harness.Result, error) {
	if err := os.WriteFile(filepath.Join(c.dir, taskID+".txt"), []byte(taskID+"\n"), 0o644); err != nil {
		return harness.Result{}, err
	}
	if _, err := c.command("task", "status", taskID, "DONE"); err != nil {
		return harness.Result{}, err
	}
	return harness.Result{Completed: true, Subtype: "success", Turns: 1}, nil
}

// client is the server's project as the clone's key sees it.
func (c *loopClone) client() *remote.Client {
	c.t.Helper()
	client, err := remote.New(remote.Options{URL: c.url, Project: "alpha", Key: c.key, Version: connectBuild})
	if err != nil {
		c.t.Fatal(err)
	}
	return client
}

func (c *loopClone) settings() *config.Config {
	c.t.Helper()
	loaded, err := config.Load(config.Sources{ProjectFile: config.ProjectPath(c.dir), Environ: c.rt.Environ})
	if err != nil {
		c.t.Fatal(err)
	}
	return loaded.Config
}

func (c *loopClone) claims() []service.ClaimView {
	c.t.Helper()
	claims, err := c.client().ListClaims(c.t.Context())
	if err != nil {
		c.t.Fatal(err)
	}
	return claims
}

func (c *loopClone) claim(milestoneID int64, holder string) {
	c.t.Helper()
	in := service.ClaimInput{Holder: holder, Host: "elsewhere"}
	if _, err := c.client().ClaimMilestone(c.t.Context(), milestoneID, in); err != nil {
		c.t.Fatal(err)
	}
}

func (c *loopClone) cloneID() string {
	c.t.Helper()
	return strings.TrimSpace(c.read(names.ProjectDir + "/" + names.CloneIDFile))
}

func (c *loopClone) wantUnlocked() {
	c.t.Helper()
	_, held, err := looplock.Probe(filepath.Join(c.dir, names.ProjectDir, "loop.lock"))
	if err != nil || held {
		c.t.Errorf("loop lock held %v, %v; want free", held, err)
	}
}

// wantRefusal requires the exit 3 that names what a person needs to know.
func wantRefusal(t *testing.T, err error, work string) {
	t.Helper()
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Errorf("error = %v, want one needing a person", err)
		return
	}
	wantOutput(t, err.Error(), work+" is claimed by ", " on host elsewhere since ", "ralph loop release "+work)
}

func TestConnectedLoopClaimsAndReleases(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 2)
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	var seen []service.ClaimView
	c.fake.behave = func(_ context.Context, taskID string) (harness.Result, error) {
		seen = append(seen, c.claims()...)
		h, held, err := looplock.Probe(filepath.Join(c.dir, names.ProjectDir, "loop.lock"))
		if err != nil || !held || h.Milestone != "M-1" {
			t.Errorf("loop lock = %+v, held %v, %v", h, held, err)
		}
		return c.finish(taskID)
	}

	c.ok("loop", "--milestone", "M-1")

	if len(seen) != 2 {
		t.Fatalf("claims seen in the sessions = %+v", seen)
	}
	got := seen[0]
	if got.Work != "M-1" || got.Holder != c.cloneID() || got.Host != host || got.Principal == "" {
		t.Errorf("claim = %+v, want M-1 held by %q on %q", got, c.cloneID(), host)
	}
	if claims := c.claims(); len(claims) != 0 {
		t.Errorf("claims after the run = %+v", claims)
	}
	c.wantUnlocked()
	c.noDatabase()
	id := c.cloneID()
	c.ok("loop", "--milestone", "M-1", "--dry-run")
	if c.cloneID() != id {
		t.Error("the clone ID changed")
	}
}

func TestConnectedLoopReleasesWhenInterrupted(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c.fake.behave = func(context.Context, string) (harness.Result, error) {
		if len(c.claims()) != 1 {
			t.Error("the session ran without a claim")
		}
		cancel()
		return harness.Result{}, context.Canceled
	}
	rt := c.rt
	rt.Out, rt.Err = io.Discard, io.Discard
	b := newBuilder(rt)
	b.buildVersion = c.build

	err := b.execute(ctx, []string{"loop", "--milestone", "M-1"})

	if !errors.Is(err, errs.ErrInterrupted) {
		t.Errorf("error = %v, want interrupted", err)
	}
	if claims := c.claims(); len(claims) != 0 {
		t.Errorf("claims = %+v", claims)
	}
	c.wantUnlocked()
}

// A run that died left its claim; only the checkout that made it takes it back.
func TestConnectedLoopTakesItsClaimBack(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 1)
	c.write(names.ProjectDir+"/"+names.CloneIDFile, "crashed-run\n")
	c.claim(1, "crashed-run")

	if out := c.ok("loop", "--milestone", "M-1", "--dry-run"); strings.Contains(out+c.errOut, "claimed") {
		t.Errorf("the clone's own claim is reported:\n%s%s", out, c.errOut)
	}
	c.ok("loop", "--milestone", "M-1")

	if claims := c.claims(); len(claims) != 0 {
		t.Errorf("claims = %+v", claims)
	}
}

func TestConnectedLoopRefusesClaimedWork(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 1)
	c.ok("task", "quick", "Fix the hinge", "--description", "Fix it.", "--criteria", "Fixed.")
	work, err := c.client().ResolveWork(t.Context(), "T-2")
	if err != nil {
		t.Fatal(err)
	}
	c.claim(1, otherHolder)
	c.claim(work.MilestoneID, otherHolder)

	for _, run := range []struct{ flag, id, work string }{
		{"--milestone", "M-1", "M-1"}, {"--initiative", "I-1", "M-1"}, {"--task", "T-2", "T-2"},
	} {
		_, err := c.command("loop", run.flag, run.id)
		wantRefusal(t, err, run.work)
		c.wantUnlocked()

		before := c.claims()
		out, err := c.command("loop", run.flag, run.id, "--dry-run")
		if err != nil {
			t.Fatalf("dry run %s: %v", run.id, err)
		}
		wantOutput(t, out+c.errOut, "would refuse: "+run.work+" is claimed by ")
		if after := c.claims(); len(after) != len(before) {
			t.Errorf("dry run changed the claims: %+v", after)
		}
	}
	_, err = c.command("loop", "--initiative", "I-1", "--merge")
	wantRefusal(t, err, "M-1")
	if n := c.fake.calls.Load(); n != 0 {
		t.Errorf("%d sessions ran", n)
	}
}

func TestConnectedLoopRefusesASecondClone(t *testing.T) {
	t.Parallel()
	a := newLoopClone(t, 1)
	b := a.secondClone()
	a.fake.behave = func(_ context.Context, taskID string) (harness.Result, error) {
		_, err := b.command("loop", "--milestone", "M-1")
		if !errors.Is(err, errs.ErrNeedsHuman) {
			t.Errorf("second clone: %v", err)
		} else {
			wantOutput(t, err.Error(), "M-1 is claimed by ", " on host ", " since ", "ralph loop release M-1")
		}
		if claims := a.claims(); len(claims) != 1 || claims[0].Holder != a.cloneID() || b.cloneID() == a.cloneID() {
			t.Errorf("claims = %+v", claims)
		}
		return a.finish(taskID)
	}

	a.ok("loop", "--milestone", "M-1")

	if n := b.fake.calls.Load(); n != 0 {
		t.Errorf("the second clone ran %d sessions", n)
	}
}

func TestConnectedLoopWarnsWhenReleaseFails(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 1)
	c.fake.behave = func(_ context.Context, taskID string) (harness.Result, error) {
		c.ok("loop", "release", "M-1", "--yes")
		c.claim(1, otherHolder)
		return c.finish(taskID)
	}

	c.ok("loop", "--milestone", "M-1")

	wantOutput(t, c.errOut, "releasing the claim: ", "ralph loop release M-1")
	if claims := c.claims(); len(claims) != 1 || claims[0].Holder != otherHolder {
		t.Errorf("claims = %+v", claims)
	}
	c.wantUnlocked()
}

func TestConnectedLoopRelease(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 1)
	c.claim(1, otherHolder)

	if _, err := c.command("loop", "release", "M-1"); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Errorf("without a terminal: %v", err)
	}
	c.rt.IsTerminal = func(io.Reader) bool { return true }
	c.rt.In = strings.NewReader("n\n")
	if _, err := c.command("loop", "release", "M-1"); !errors.Is(err, errs.ErrCancelled) {
		t.Errorf("declined: %v", err)
	}
	wantOutput(t, c.errOut, "M-1 is claimed by ", "release the claim?")
	if len(c.claims()) != 1 {
		t.Fatal("the claim was released")
	}
	c.rt.In = strings.NewReader("y\n")
	wantOutput(t, c.ok("loop", "release", "M-1"), "released: M-1 is claimed by ", "elsewhere")
	if claims := c.claims(); len(claims) != 0 {
		t.Errorf("claims = %+v", claims)
	}
	wantOutput(t, c.ok("loop", "release", "M-1"), "M-1 is not claimed")

	c.ok("task", "quick", "Fix the hinge")
	work, err := c.client().ResolveWork(t.Context(), "T-2")
	if err != nil {
		t.Fatal(err)
	}
	c.claim(work.MilestoneID, otherHolder)
	var res releaseResult
	if err := json.Unmarshal([]byte(c.ok("loop", "release", "T-2", "--yes", "--json")), &res); err != nil {
		t.Fatal(err)
	}
	if res.Work != "T-2" || res.Released == nil || res.Released.Holder != otherHolder {
		t.Errorf("result = %+v", res)
	}
	if _, err := c.command("loop", "release", "T-1", "--yes"); err == nil || !strings.Contains(err.Error(), "M-1") {
		t.Errorf("a milestone's task: %v", err)
	}
}

func TestLoopReleaseInALocalProject(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 1)
	wantOutput(t, e.mustRun("loop", "release", "M-1"), "there is no claim to release")
}

func TestConnectedMergeAndPullRequestRefuseClaimedWork(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 1)
	c.ok("loop", "--milestone", "M-1")
	c.claim(1, otherHolder)
	client, cfg := c.client(), c.settings()
	deps := pullrequest.Deps{Service: client, Config: cfg, ProjectDir: c.dir}
	main := gitIn(t, c.dir, "rev-parse", "main")

	for _, dryRun := range []bool{false, true} {
		_, err := basebranch.Merge(t.Context(), client, cfg, c.dir, 1, basebranch.MergeOptions{DryRun: dryRun})
		wantRefusal(t, err, "M-1")
	}
	_, err := pullrequest.Open(t.Context(), deps, 1, pullrequest.Options{})
	wantRefusal(t, err, "M-1")
	if got := gitIn(t, c.dir, "rev-parse", "main"); got != main {
		t.Errorf("main moved to %s", got)
	}

	// Sync brings the merged branch in but leaves the claimed record alone.
	m, err := client.GetMilestone(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, c.dir, "push", "-q", c.bare, m.Branch+":main")
	synced, err := basebranch.Sync(t.Context(), client, cfg, c.dir, basebranch.SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !synced.Synced || len(synced.RecordedMerges) != 0 {
		t.Errorf("sync = %+v", synced)
	}
	wantOutput(t, strings.Join(synced.Warnings, "\n"), "did not record M-1 as merged: M-1 is claimed by ")

	// The holder is not refused.
	c.write(names.ProjectDir+"/"+names.CloneIDFile, otherHolder+"\n")
	synced, err = basebranch.Sync(t.Context(), client, cfg, c.dir, basebranch.SyncOptions{})
	if err != nil || len(synced.RecordedMerges) != 1 {
		t.Errorf("sync by the holder = %+v, %v", synced, err)
	}
}

func TestConnectedInitiativeRefusesClaimedWork(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 1)
	c.ok("loop", "--initiative", "I-1", "--merge")
	if claims := c.claims(); len(claims) != 0 {
		t.Fatalf("claims = %+v", claims)
	}
	c.claim(1, otherHolder)
	client, cfg := c.client(), c.settings()
	deps := pullrequest.Deps{Service: client, Config: cfg, ProjectDir: c.dir}

	_, err := pullrequest.OpenInitiative(t.Context(), deps, 1, pullrequest.Options{})
	wantRefusal(t, err, "M-1")

	i, err := client.GetInitiative(t.Context(), 1)
	if err != nil || i.Branch == "" {
		t.Fatalf("initiative = %+v, %v", i, err)
	}
	gitIn(t, c.dir, "push", "-q", c.bare, i.Branch+":main")
	synced, err := basebranch.Sync(t.Context(), client, cfg, c.dir, basebranch.SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(synced.RetiredBranches) != 0 {
		t.Errorf("retired %+v", synced.RetiredBranches)
	}
	wantOutput(t, strings.Join(synced.Warnings, "\n"), "kept initiative branch "+i.Branch, "M-1 is claimed by ")
}

func TestConnectedLoopSessionNeedsTheServer(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 1)
	marker := loop.SessionMarker(config.StoreIdentity(c.dir, c.settings()), 1, false)
	c.rt.Environ = append(c.rt.Environ, names.LoopSessionEnv+"="+marker)
	_, stop := c.mcp()
	stop()

	srv := httptest.NewServer(http.NotFoundHandler())
	gone := srv.URL
	srv.Close()
	c.rt.Environ = append(c.rt.Environ, "RALPH_REMOTE__URL="+gone)
	if err := remote.NewApprovals(c.configDir).Add(gone, "RALPH_API_KEY"); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	rt := c.rt
	rt.In, rt.Out, rt.Err = strings.NewReader(""), &out, &out
	b := newBuilder(rt)
	b.buildVersion = c.build

	err := b.execute(t.Context(), []string{"mcp"})

	if !errors.Is(err, remote.ErrUnreachable) {
		t.Errorf("mcp: %v, want unreachable", err)
	}
}

// A session whose tools never started leaves its task as it was, and the run
// says when the server is why.
func TestConnectedLoopUnreachableSessionCountsNoFailure(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 1)
	c.fake.behave = func(context.Context, string) (harness.Result, error) {
		return harness.Result{}, harness.ErrToolsUnavailable
	}

	_, err := c.command("loop", "--milestone", "M-1")

	if !errors.Is(err, harness.ErrToolsUnavailable) {
		t.Errorf("loop: %v", err)
	}
	task, err := c.client().GetTask(t.Context(), 1)
	if err != nil || task.Status != "IN_PROGRESS" || task.FailureCount != 0 {
		t.Errorf("task = %+v, %v", task, err)
	}
	if claims := c.claims(); len(claims) != 0 {
		t.Errorf("claims = %+v", claims)
	}
}

// An unreadable clone ID stops the run before anything is claimed.
func TestConnectedLoopCorruptCloneID(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 1)
	c.write(names.ProjectDir+"/"+names.CloneIDFile, "\n")

	_, err := c.command("loop", "--milestone", "M-1")

	if err == nil || !strings.Contains(err.Error(), "does not hold a clone ID") {
		t.Errorf("loop: %v", err)
	}
	if claims := c.claims(); len(claims) != 0 {
		t.Errorf("claims = %+v", claims)
	}
	c.wantUnlocked()
	if _, err := os.Stat(filepath.Join(c.dir, names.ProjectDir, "runs")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("runs: %v", err)
	}
}
