package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/fscheck"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/remote"
	"github.com/bengearig/ralph/internal/service"
)

// servedProject is the project alpha of a running "ralph serve", on which the
// principals alice and bob may write.
type servedProject struct {
	*hosted
	url        string
	alice, bob string
	// outage, when set, makes the server unreachable.
	outage atomic.Pointer[outage]
}

func newServedProject(t *testing.T) *servedProject {
	t.Helper()
	p := &servedProject{hosted: newHosted(t)}
	p.mustRun("project", "create", "alpha")
	for _, name := range []string{"alice", "bob"} {
		p.mustRun("principal", "add", name)
		p.mustRun("grant", "set", name, "alpha", "write")
	}
	p.alice, p.bob = p.createKey("alice").Secret, p.createKey("bob").Secret
	p.start(func(b *builder) {
		b.buildVersion = connectBuild
		b.wrapHandler = func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if o := p.outage.Load(); o != nil && o.takes(w, r, next) {
					return
				}
				next.ServeHTTP(w, r)
			})
		}
	})
	p.url = "http://" + p.serve.address
	return p
}

// checkout is an empty directory with its own user config and API key.
func (p *servedProject) checkout(key string) *connectEnv {
	t := p.t
	t.Helper()
	rt, _, _ := testRuntime(t)
	configDir := t.TempDir()
	rt.ConfigDir = func() (string, error) { return configDir, nil }
	rt.Environ = []string{"RALPH_API_KEY=" + key}
	rt.DetectFileSystem = func(path string) (fscheck.Info, error) {
		t.Errorf("the file system of %s was checked", path)
		return fscheck.Info{}, nil
	}
	return &connectEnv{t: t, rt: rt, url: p.url, key: key, build: connectBuild, dir: rt.WorkDir, configDir: configDir}
}

func (p *servedProject) events() []service.EventView {
	p.t.Helper()
	got := get(p.serve.address, "/v1/projects/alpha/events?limit=500", p.alice)
	var page struct {
		Items      []service.EventView `json:"items"`
		NextCursor string              `json:"next_cursor"`
	}
	if got.err != nil || got.status != http.StatusOK || json.Unmarshal([]byte(got.body), &page) != nil || page.NextCursor != "" {
		p.t.Fatalf("events = %d %s, %v", got.status, got.body, got.err)
	}
	return page.Items
}

// agent is a loop session that works its task through the clone's "ralph mcp",
// started in the session's environment.
func (c *loopClone) agent(work func(taskID string, cs *mcp.ClientSession)) func(context.Context, harness.Request) (harness.Result, error) {
	return func(_ context.Context, req harness.Request) (harness.Result, error) {
		_, rest, _ := strings.Cut(req.Prompt, "Your task: ")
		taskID, _, _ := strings.Cut(rest, " ")
		if len(req.Env) == 0 {
			c.t.Error("the session has no environment of its own")
		}
		environ := c.rt.Environ
		c.rt.Environ = slices.Concat(environ, req.Env)
		cs, stop := c.mcp()
		c.rt.Environ = environ
		defer stop()
		wantOutput(c.t, call(c.t, cs, "task_get", map[string]any{"id": taskID}), "IN_PROGRESS")
		work(taskID, cs)
		return harness.Result{Completed: true, Subtype: "success", Turns: 1}, nil
	}
}

// implement writes the task's file and marks it DONE.
func (c *loopClone) implement(taskID string, cs *mcp.ClientSession) {
	c.t.Helper()
	c.write(taskID+".txt", taskID+"\n")
	call(c.t, cs, "task_set_status", map[string]any{"id": taskID, "status": "DONE"})
}

func TestTwoClonesWorkOneHostedProject(t *testing.T) {
	t.Parallel()
	p := newServedProject(t)
	bare := t.TempDir()
	gitIn(t, bare, "init", "-q", "--bare", "-b", "main")

	first := p.checkout(p.alice)
	gitIn(t, first.dir, "init", "-q", "-b", "main")
	identify(t, first.dir)
	gitIn(t, first.dir, "remote", "add", "origin", cloneURL)
	first.ok("connect", p.url, "--project", "alpha", "--yes")
	gitIn(t, first.dir, "add", "-A")
	gitIn(t, first.dir, "commit", "-q", "-m", "connect to ralph")
	gitIn(t, first.dir, "push", "-q", bare, "main")
	a := wrapClone(t, first, bare, cloneURL)

	// The second clone gets the settings from git and only approves them.
	second := p.checkout(p.bob)
	gitIn(t, second.dir, "clone", "-q", bare, ".")
	identify(t, second.dir)
	gitIn(t, second.dir, "remote", "set-url", "origin", cloneURL)
	if _, err := second.command("status"); !errors.Is(err, remote.ErrNotApproved) {
		t.Fatalf("before approval: %v", err)
	}
	second.ok("connect", "--yes")
	b := wrapClone(t, second, bare, cloneURL)
	if out := gitIn(t, b.dir, "status", "--porcelain"); out != "" {
		t.Errorf("connecting changed the second clone:\n%s", out)
	}

	cs, stop := a.mcp()
	call(t, cs, "initiative_create", map[string]any{"title": "Widgets", "brief": "Make widgets."})
	call(t, cs, "milestone_create", map[string]any{"initiative_id": "I-1", "title": "Build them"})
	for _, id := range []string{"T-1", "T-2", "T-3"} {
		call(t, cs, "task_create", map[string]any{
			"milestone_id": "M-1", "title": "Widget " + id, "description": "Make it.", "acceptance_criteria": "It exists.",
		})
		call(t, cs, "task_set_status", map[string]any{"id": id, "status": "TODO"})
	}
	stop()
	cs, stop = b.mcp()
	wantOutput(t, call(t, cs, "milestone_get", map[string]any{"id": "M-1"}), "Widget T-1", "Widget T-2", "Widget T-3", "TODO")
	stop()

	// The first clone does T-1, and the second is refused while it runs.
	a.fake.session = a.agent(func(taskID string, cs *mcp.ClientSession) {
		if taskID != "T-1" {
			call(t, cs, "task_set_status", map[string]any{"id": taskID, "status": "BLOCKED", "reason": "for the other clone"})
			return
		}
		_, err := b.command("loop", "--milestone", "M-1")
		if !errors.Is(err, errs.ErrNeedsHuman) {
			t.Errorf("the second clone while the first runs: %v", err)
		} else {
			wantOutput(t, err.Error(), "M-1 is claimed by alice on host ", "ralph loop release M-1")
		}
		a.implement(taskID, cs)
	})
	if _, err := a.command("loop", "--milestone", "M-1"); !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("first clone: %v\n%s", err, a.errOut)
	}
	if n := b.fake.calls.Load(); n != 0 {
		t.Errorf("the refused clone ran %d sessions", n)
	}
	if claims := a.claims(); len(claims) != 0 {
		t.Fatalf("claims after the first clone's run = %+v", claims)
	}
	branch := a.record().Branch
	fromFirst := a.tip(branch)
	if got := a.onRemote(branch); got != fromFirst {
		t.Fatalf("remote has %q, want %s", got, fromFirst)
	}

	// The second clone continues from that commit, and loses the server after
	// committing T-3.
	b.ok("task", "status", "T-2", "TODO")
	b.ok("task", "status", "T-3", "TODO")
	b.fake.session = b.agent(func(taskID string, cs *mcp.ClientSession) {
		if got := b.tip("HEAD"); taskID == "T-2" && got != fromFirst {
			t.Errorf("T-2 started at %s, want %s", got, fromFirst)
		}
		if _, err := os.Stat(b.dir + "/T-1.txt"); err != nil {
			t.Errorf("the first clone's work is missing: %v", err)
		}
		b.implement(taskID, cs)
		if taskID == "T-3" {
			p.outage.Store(&outage{match: write(http.MethodPut, "/tasks/T-3/commit")})
		}
	})
	_, err := b.command("loop", "--milestone", "M-1")
	p.outage.Store(nil)
	if !errors.Is(err, remote.ErrUnreachable) {
		t.Fatalf("second clone without the server: %v\n%s", err, b.errOut)
	}
	wantOutput(t, err.Error(), "will be reported on the next run")
	wantOutput(t, b.errOut, "releasing the claim: ")
	last := b.tip(branch)
	if got := b.onRemote(branch); got != b.tip(branch+"~1") {
		t.Errorf("remote has %q, want T-2's commit", got)
	}
	if task := b.task(3); task.Status != "DONE" || task.Commit != "" {
		t.Errorf("T-3 = %s with commit %q before the replay", task.Status, task.Commit)
	}

	// The claim could not be released, so a person releases it.
	if claims := a.claims(); len(claims) != 1 || claims[0].Principal != "bob" || claims[0].Holder != b.cloneID() {
		t.Fatalf("claims left by the second clone = %+v", claims)
	}
	wantOutput(t, a.ok("loop", "release", "M-1", "--yes"), "released: M-1 is claimed by bob")

	b.ok("loop", "--milestone", "M-1")
	wantOutput(t, b.errOut, "reported the kept result of T-3")
	b.wantNoEntry()
	if task := b.task(3); task.Commit != last || task.FailureCount != 0 {
		t.Errorf("T-3 has commit %q and %d failures, want %s", task.Commit, task.FailureCount, last)
	}
	if got := b.record().HeadCommit; got != last || b.onRemote(branch) != last {
		t.Errorf("head %s, remote %s, want %s", got, b.onRemote(branch), last)
	}
	if n := b.fake.calls.Load(); n != 2 {
		t.Errorf("the second clone ran %d sessions, want 2", n)
	}

	// The first clone opens the pull request and merges; the second syncs.
	provider := a.prProvider()
	wantOutput(t, a.ok("pr", "create", "--milestone", "M-1"), "opened ")
	if got, want := provider.apiCalls(), []string{"FindOpen " + branch + " main", "Create"}; !slices.Equal(got, want) {
		t.Errorf("provider calls = %q, want %q", got, want)
	}
	if a.tip(branch) != last {
		t.Errorf("the first clone's branch is at %s, want %s", a.tip(branch), last)
	}
	wantOutput(t, a.ok("milestone", "merge", "M-1"), "merged M-1 into main", "recorded as merged")
	a.push("main")
	wantOutput(t, b.ok("sync"), "fast-forwarded main")
	if got, want := b.tip("main"), a.tip("main"); got != want {
		t.Errorf("synced main = %s, want %s", got, want)
	}
	for _, id := range []string{"T-1", "T-2", "T-3"} {
		gitIn(t, b.dir, "cat-file", "-e", "main:"+id+".txt")
	}
	if m := b.record(); m.MergedAt == "" || m.PullRequest == nil || m.PullRequest.Number != 7 {
		t.Errorf("M-1 = merged %q, pull request %+v", m.MergedAt, m.PullRequest)
	}

	wantActors(t, p.events())
}

// wantActors requires every event to name the principal whose clone caused it.
func wantActors(t *testing.T, events []service.EventView) {
	t.Helper()
	got := map[string]string{}
	for _, e := range events {
		var payload event.Payload
		if err := json.Unmarshal(e.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if e.Actor != "alice" && e.Actor != "bob" {
			t.Errorf("%s of %s names %q", e.Type, e.ResourceID, e.Actor)
		}
		key := e.Type + " " + e.ResourceID
		if payload.To != "" {
			key += " " + payload.To
		}
		got[key] = e.Actor
	}
	for key, actor := range map[string]string{
		"initiative.created I-1":       "alice",
		"milestone.created M-1":        "alice",
		"task.created T-3":             "alice",
		"task.status_changed T-1 DONE": "alice",
		"task.status_changed T-2 TODO": "bob",
		"task.status_changed T-2 DONE": "bob",
		"task.status_changed T-3 DONE": "bob",
		"pull_request.recorded M-1":    "alice",
		"milestone.merged M-1":         "alice",
	} {
		if got[key] != actor {
			t.Errorf("%q names %q, want %q; events: %v", key, got[key], actor, got)
		}
	}
}
