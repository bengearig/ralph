package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/doctor"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/remote"
	"github.com/bengearig/ralph/internal/version"
	"github.com/bengearig/ralph/internal/webhook"
)

// doctorClone is a healthy connected clone that records the requests of the
// server from here on.
type doctorClone struct {
	*connectEnv
	mu       sync.Mutex
	requests []string
	// down makes the server answer as one that is not serving.
	down atomic.Bool
}

func newDoctorClone(t *testing.T) *doctorClone {
	t.Helper()
	c := &doctorClone{connectEnv: connectedEnv(t)}
	c.rt.Environ = append(doctorEnviron(t, t.TempDir()), "RALPH_API_KEY="+c.key)
	gitIn(t, c.dir, "config", "user.name", "Test")
	gitIn(t, c.dir, "config", "user.email", "test@example.com")
	gitIn(t, c.dir, "commit", "-q", "--allow-empty", "-m", "base")
	gitIn(t, c.dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	c.outage.Store(&outage{match: func(r *http.Request) bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.requests = append(c.requests, r.Method+" "+r.URL.Path)
		return c.down.Load()
	}})
	return c
}

// forget drops the requests of a test's setup.
func (c *doctorClone) forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.requests = nil
}

func (c *doctorClone) requested() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.requests)
}

// expect runs doctor both ways and requires the checks that wants names, only
// GETs of the server and no file of the clone or config directory to change.
func (c *doctorClone) expect(wants map[string]expected) doctor.Report {
	c.t.Helper()
	before := snapshot(c.t, c.dir, c.configDir)
	run := func(args ...string) (string, int) {
		c.t.Helper()
		out, err := c.command(append([]string{"doctor"}, args...)...)
		var exit *errs.ExitError
		switch {
		case err == nil:
			return out, 0
		case errors.As(err, &exit):
			return out, exit.Code
		}
		c.t.Fatalf("doctor: %v", err)
		return "", 0
	}
	out, code := run("--json")
	var report doctor.Report
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		c.t.Fatalf("invalid JSON %q: %v", out, err)
	}
	if _, got := run(); got != code {
		c.t.Errorf("text exits %d, JSON %d", got, code)
	}
	checkDoctorReport(c.t, report, code, wants)
	for _, r := range c.requested() {
		if !strings.HasPrefix(r, http.MethodGet+" ") {
			c.t.Errorf("request %s, want only GETs", r)
		}
	}
	if after := snapshot(c.t, c.dir, c.configDir); !maps.Equal(before, after) {
		c.t.Errorf("the files changed:\nbefore %v\nafter  %v", before, after)
	}
	return report
}

func TestDoctorHealthyConnectedClone(t *testing.T) {
	t.Parallel()
	c := newDoctorClone(t)
	wants := map[string]expected{}
	for _, id := range doctorChecks {
		wants[id] = want(doctorOK)
	}
	for _, id := range []string{"database.path", "database.schema", "database.project", "database.store-id",
		"services.webhooks"} {
		wants[id] = want(doctorSkipped, "the server holds the plan")
	}
	for _, id := range []string{"services.pr", "services.issue-tracker", "services.task-manager", "services.embeddings"} {
		wants[id] = want(doctorSkipped)
	}
	wants["delivery.index"] = want(doctorSkipped, "the client cannot read")
	wants["delivery.events"] = want(doctorSkipped, "the client cannot read")
	wants["server.server"] = want(doctorOK, "serves project alpha")
	wants["server.repository"] = want(doctorOK, "repository widget matches git remote origin")
	wants["git.base-branch"] = want(doctorOK, "level with origin/main")

	report := c.expect(wants)
	if report.Failures != 0 || report.Warnings != 0 || len(report.Checks) != len(doctorChecks) {
		t.Errorf("report = %+v", report)
	}
	got := c.requested()
	slices.Sort(got)
	if got = slices.Compact(got); !slices.Equal(got, []string{
		"GET /v1/projects/alpha", "GET /v1/projects/alpha/webhook-deliveries",
	}) {
		t.Errorf("requests = %v", got)
	}
}

func TestDoctorConnectedFailures(t *testing.T) {
	t.Parallel()
	// unanswered are the checks after a server that gave no project.
	unanswered := func(says ...string) map[string]expected {
		return map[string]expected{
			"server.api-key":      want(doctorOK),
			"server.server":       want(doctorFailure, says...),
			"server.repository":   want(doctorSkipped, "needs server.server"),
			"git.base-branch":     want(doctorSkipped, "needs server.repository"),
			"delivery.deliveries": want(doctorSkipped, "needs server.server"),
			"server.unreported":   want(doctorOK),
		}
	}
	keyless := func(says ...string) map[string]expected {
		wants := unanswered()
		wants["server.api-key"] = want(doctorFailure, says...)
		wants["server.server"] = want(doctorSkipped, "needs server.api-key")
		return wants
	}
	unbound := func(says ...string) map[string]expected {
		return map[string]expected{
			"server.server":       want(doctorOK),
			"server.repository":   want(doctorFailure, says...),
			"git.base-branch":     want(doctorSkipped, "needs server.repository"),
			"delivery.deliveries": want(doctorOK),
		}
	}
	env := func(entry string) func(*testing.T, *doctorClone) {
		return func(_ *testing.T, c *doctorClone) { c.rt.Environ = append(c.rt.Environ, entry) }
	}
	for name, tc := range map[string]struct {
		setup func(*testing.T, *doctorClone)
		want  map[string]expected
		// silent is set when nothing may be sent to the server.
		silent bool
	}{
		"unset key": {
			setup:  env("RALPH_API_KEY="),
			want:   keyless("RALPH_API_KEY, which remote.key_env names, is unset", "set RALPH_API_KEY"),
			silent: true,
		},
		"unapproved server": {
			setup:  func(t *testing.T, c *doctorClone) { c.configDir = t.TempDir() },
			want:   keyless("is not approved on this machine", `"ralph connect"`),
			silent: true,
		},
		"unreachable server": {
			setup: func(t *testing.T, c *doctorClone) {
				closed := httptest.NewServer(http.NotFoundHandler())
				closed.Close()
				if err := remote.NewApprovals(c.configDir).Add(closed.URL, "RALPH_API_KEY"); err != nil {
					t.Fatal(err)
				}
				c.rt.Environ = append(c.rt.Environ, "RALPH_REMOTE__URL="+closed.URL)
			},
			want:   unanswered("cannot reach the ralph server at http://127.0.0.1:"),
			silent: true,
		},
		"server not serving": {
			setup: func(_ *testing.T, c *doctorClone) { c.down.Store(true) },
			want:  unanswered("is not serving (HTTP 503)"),
		},
		"version mismatch": {
			setup: func(_ *testing.T, c *doctorClone) { c.build = version.Info{Version: "v9.9.9"} },
			want:  unanswered("version mismatch", "ralph update --version v1.2.3"),
		},
		"refused key": {
			setup: env("RALPH_API_KEY=nope"),
			want:  unanswered("the server refused the API key"),
		},
		"archived project": {
			setup: func(_ *testing.T, c *doctorClone) {
				c.server.mustRun("project", "archive", "alpha")
			},
			want: map[string]expected{
				"server.server": want(doctorFailure, "project alpha on the server at http://127.0.0.1:", " is archived",
					`"ralph remote project unarchive alpha"`, `"ralph server project unarchive alpha" on the server`),
				"server.repository":   want(doctorOK, "repository widget matches git remote origin"),
				"git.base-branch":     want(doctorOK, "level with origin/main"),
				"delivery.deliveries": want(doctorOK, "no failed webhook deliveries"),
				"server.unreported":   want(doctorOK),
			},
		},
		"unknown project": {
			setup: env("RALPH_REMOTE__PROJECT=beta"),
			want:  unanswered("check remote.project"),
		},
		"another git remote": {
			setup: func(t *testing.T, c *doctorClone) {
				gitIn(t, c.dir, "remote", "set-url", "origin", "https://git.example.test/acme/other.git")
			},
			want: unbound(`git remote "origin" does not match the remote URL of repository "widget"`, `"ralph connect"`),
		},
		"the remote of another repository": {
			setup: func(t *testing.T, c *doctorClone) {
				c.ok("project", "repo", "add", "gadget", "--remote-url", "https://git.example.test/acme/gadget.git")
				c.forget()
				c.rt.Environ = append(c.rt.Environ, "RALPH_REMOTE__REPOSITORY=gadget")
			},
			want: unbound(`repository "gadget" on the server; it matches repository "widget"`, `"ralph connect"`),
		},
		"a repository the server lacks": {
			setup: env("RALPH_REMOTE__REPOSITORY=gadget"),
			want:  unbound(`"gadget" is not a repository of project alpha`, `"ralph connect"`),
		},
		"no repository setting": {
			setup: func(_ *testing.T, c *doctorClone) {
				c.write(".ralph/config.yaml", strings.Replace(c.read(".ralph/config.yaml"), "  repository: widget\n", "", 1))
			},
			want: unbound("remote.repository is not set", `"ralph connect"`),
		},
		"no git remote": {
			setup: func(t *testing.T, c *doctorClone) { gitIn(t, c.dir, "remote", "remove", "origin") },
			want:  unbound(`there is no git remote "origin"`, "git remote add origin", "ralph connect"),
		},
		"the server's base branch": {
			setup: func(_ *testing.T, c *doctorClone) {
				c.ok("project", "repo", "update", "widget", "--base-branch", "trunk")
				c.forget()
			},
			want: map[string]expected{
				"server.repository": want(doctorOK),
				"git.base-branch":   want(doctorFailure, "base branch trunk does not exist locally"),
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newDoctorClone(t)
			tc.setup(t, c)
			report := c.expect(tc.want)
			if report.Failures != 1 || report.Warnings != 0 {
				t.Errorf("%d failure(s), %d warning(s): %+v", report.Failures, report.Warnings, report.Checks)
			}
			if sent := c.requested(); tc.silent && len(sent) != 0 {
				t.Errorf("requests = %v, want none", sent)
			}
		})
	}
}

func TestDoctorUnreportedResults(t *testing.T) {
	t.Parallel()
	entry := func(url, task string, oneOff bool) map[string]any {
		return map[string]any{"url": url, "project": "alpha", "milestone": "M-1", "task": task, "one_off": oneOff,
			"branch": "ralph/M-1-x", "commit": strings.Repeat("a", 40), "remaining": []string{"record_commit"}}
	}
	file := func(t *testing.T, entries ...map[string]any) string {
		data, err := json.Marshal(map[string]any{"entries": entries})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for name, tc := range map[string]struct {
		content func(t *testing.T, c *doctorClone) string
		want    expected
	}{
		"waiting": {
			content: func(t *testing.T, c *doctorClone) string {
				return file(t, entry(c.url, "T-1", false), entry(c.url, "T-2", false))
			},
			want: want(doctorWarning, "which the next loop run sends: T-1, T-2", `run "ralph loop --milestone M-1"`),
		},
		"of a one-off task": {
			content: func(t *testing.T, c *doctorClone) string { return file(t, entry(c.url, "T-3", true)) },
			want:    want(doctorWarning, "T-3", `run "ralph loop --task T-3"`),
		},
		"of another server": {
			content: func(t *testing.T, _ *doctorClone) string {
				return file(t, entry("https://elsewhere.example.test", "T-4", false))
			},
			want: want(doctorWarning, "on which the next loop run stops: T-4", "remove those entries from "),
		},
		"corrupt": {
			content: func(*testing.T, *doctorClone) string { return "{" },
			want:    want(doctorFailure, "is corrupt"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newDoctorClone(t)
			c.write(unreportedPath, tc.content(t, c))
			c.expect(map[string]expected{"server.unreported": tc.want, "server.server": want(doctorOK)})
		})
	}

	// A server that cannot be reached hides nothing of what the file holds.
	c := newDoctorClone(t)
	c.down.Store(true)
	c.write(unreportedPath, file(t, entry(c.url, "T-1", false)))
	c.expect(map[string]expected{"server.unreported": want(doctorWarning, "T-1")})
	if _, err := os.Stat(filepath.Join(c.dir, unreportedPath)); errors.Is(err, fs.ErrNotExist) {
		t.Error("the unreported results were removed")
	}
}

func TestDoctorConnectedFailedDeliveries(t *testing.T) {
	t.Parallel()
	c := newDoctorClone(t)
	c.ok("webhook", "add", "ci", "https://hooks.example.test/ralph", "--secret-env", "HOOK_SECRET")
	ctx := t.Context()
	st := c.server.open()
	p, err := st.GetProjectBySlug(ctx, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	hook, err := st.GetWebhookByName(ctx, p.ID, "ci")
	if err != nil {
		t.Fatal(err)
	}
	ev := event.Event{
		ProjectID: p.ID, Type: event.TaskCreated, Version: event.Version(event.TaskCreated),
		Kind: domain.KindTask, ResourceID: 5, Payload: json.RawMessage(`{}`),
	}
	if err := st.AppendEvent(ctx, &ev); err != nil {
		t.Fatal(err)
	}
	row := webhook.Delivery{
		EventID: ev.ID, SubscriptionID: hook.ID, Attempts: 1, LastError: "connection refused", UpdatedAt: time.Now(),
	}
	if err := st.SaveWebhookDelivery(ctx, &row); err != nil {
		t.Fatal(err)
	}
	c.forget()

	report := c.expect(map[string]expected{
		"delivery.deliveries": want(doctorWarning, "1 failed webhook delivery(ies); newest failure, webhook ci: connection refused",
			"POST "+c.url+"/v1/projects/alpha/webhooks/ci/deliveries/", "/retry"),
	})
	if report.Failures != 0 || report.Warnings != 1 {
		t.Errorf("report = %+v", report)
	}
}
