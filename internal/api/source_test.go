package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/issuetracker/github"
	"github.com/bengearig/ralph/internal/service"
)

const (
	githubToken   = "ghp_hush4f1c9a"
	fromIssue     = initiativesPath + "/from-issue"
	taskFromIssue = oneOffsPath + "/from-issue"
)

func initiativeSource(id string) string { return initiativesPath + "/" + id + "/source" }

func taskSource(id string) string { return tasksPath + "/" + id + "/source" }

type fakeIssue struct {
	title, body string
	pull        bool
}

// fakeGitHub serves the issues of o/r, and fails every request while status is
// set, quoting the token it was sent.
type fakeGitHub struct {
	url string

	mu       sync.Mutex
	issues   map[int]fakeIssue
	status   int
	requests int
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	g := &fakeGitHub{issues: map[int]fakeIssue{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.requests++
		if got := r.Header.Get("Authorization"); got != "Bearer "+githubToken {
			t.Errorf("Authorization = %q", got)
		}
		if g.status != 0 {
			w.WriteHeader(g.status)
			_, _ = fmt.Fprintf(w, `{"message":"refused %s"}`, githubToken)
			return
		}
		var n int
		_, err := fmt.Sscanf(r.URL.Path, "/repos/o/r/issues/%d", &n)
		issue, ok := g.issues[n]
		if err != nil || !ok || r.Method != http.MethodGet {
			w.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(w, `{"message":"Not Found"}`)
			return
		}
		payload := map[string]any{
			"title": issue.title, "body": issue.body, "state": "open",
			"html_url":   fmt.Sprintf("https://github.com/o/r/issues/%d", n),
			"updated_at": "2030-01-01T00:00:00Z",
		}
		if issue.pull {
			payload["pull_request"] = map[string]string{}
		}
		if err := json.NewEncoder(w).Encode(payload); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(srv.Close)
	g.url = srv.URL
	return g
}

func (g *fakeGitHub) set(n int, issue fakeIssue) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.issues[n] = issue
}

func (g *fakeGitHub) remove(n int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.issues, n)
}

func (g *fakeGitHub) fail(status int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.status = status
}

func (g *fakeGitHub) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.requests
}

func githubTracker(t *testing.T, url string) func() (issuetracker.Tracker, error) {
	t.Helper()
	lookup := func(string) (string, bool) { return githubToken, true }
	c, err := github.NewClient("GH_TOKEN", 5*time.Second, lookup, nil, url)
	if err != nil {
		t.Fatal(err)
	}
	return func() (issuetracker.Tracker, error) { return github.New(c), nil }
}

// sourceFixture is the plan fixture with a tracker that reads a fake GitHub.
type sourceFixture struct {
	*planFixture
	github *fakeGitHub
	// responses are the bodies of all requests made through send.
	responses strings.Builder
}

func newSourceFixture(t *testing.T) *sourceFixture {
	t.Helper()
	f := &sourceFixture{planFixture: newPlanFixture(t), github: newFakeGitHub(t)}
	f.server.tracker = githubTracker(t, f.github.url)
	f.github.set(1, fakeIssue{title: "Web shop", body: "Sell things."})
	f.github.set(2, fakeIssue{title: "Broken link", body: "Fix it."})
	t.Cleanup(func() {
		if strings.Contains(f.responses.String(), githubToken) {
			t.Errorf("a response holds the token: %s", f.responses.String())
		}
		if strings.Contains(f.log.String(), githubToken) {
			t.Errorf("the log holds the token: %s", f.log)
		}
	})
	return f
}

func (f *sourceFixture) send(secret, method, target, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	w := f.planFixture.send(secret, method, target, body)
	f.responses.Write(w.Body.Bytes())
	return w
}

func (f *sourceFixture) do(method, target, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.send(f.rootSecret, method, target, body)
}

func (f *sourceFixture) receive(issue string) service.InitiativeView {
	f.t.Helper()
	w := f.do(http.MethodPost, fromIssue, `{"issue":"`+issue+`"}`)
	return decoded[service.InitiativeView](f.t, w, http.StatusCreated)
}

func (f *sourceFixture) receiveTask(issue string) service.TaskView {
	f.t.Helper()
	w := f.do(http.MethodPost, taskFromIssue, `{"issue":"`+issue+`"}`)
	return decoded[service.TaskView](f.t, w, http.StatusCreated)
}

func (f *sourceFixture) source(target string) service.SourceView {
	f.t.Helper()
	w := f.do(http.MethodGet, target, "")
	v := decoded[service.SourceView](f.t, w, http.StatusOK)
	if tag := w.Header().Get("ETag"); tag != entityTag(w.Body.Bytes()) {
		f.t.Errorf("ETag = %q", tag)
	}
	return v
}

func (f *sourceFixture) check(initiative string) service.CheckResult {
	f.t.Helper()
	w := f.do(http.MethodPost, initiativeSource(initiative)+"/check", "")
	return decoded[service.CheckResult](f.t, w, http.StatusOK)
}

func (f *sourceFixture) checkTask(task string) oneOffCheck {
	f.t.Helper()
	w := f.do(http.MethodPost, taskSource(task)+"/check", "")
	return decoded[oneOffCheck](f.t, w, http.StatusOK)
}

// wantUnchanged runs fn and requires that alpha's plan is as before.
func (f *sourceFixture) wantUnchanged(fn func()) {
	f.t.Helper()
	before := f.everything()
	fn()
	if after := f.everything(); after != before {
		f.t.Errorf("the plan changed from %s to %s", before, after)
	}
}

func (f *sourceFixture) everything() string {
	f.t.Helper()
	oneOffs := f.do(http.MethodGet, oneOffsPath+"?include_archived=true", "").Body.String()
	return f.state() + oneOffs
}

func TestCreateInitiativeFromIssue(t *testing.T) {
	t.Parallel()
	f := newSourceFixture(t)

	w := f.do(http.MethodPost, fromIssue, `{"issue":"o/r#1"}`)
	got := decoded[service.InitiativeView](t, w, http.StatusCreated)
	if got.Title != "Web shop" || got.Brief != "Web shop\n\nSell things." || got.Source == nil {
		t.Fatalf("created %+v", got)
	}
	src := *got.Source
	if src.Provider != "github" || src.Namespace != "o" || src.Repository != "r" || src.Number != 1 ||
		src.URL != "https://github.com/o/r/issues/1" || src.Revision != "2030-01-01T00:00:00Z" ||
		src.CheckedAt.IsZero() || src.Drift {
		t.Errorf("source = %+v", src)
	}
	f.wantTagged(w, got.ID)
	if shown := f.source(initiativeSource(got.ID)); !reflect.DeepEqual(shown, src) {
		t.Errorf("shown %+v, want %+v", shown, src)
	}

	again := f.receive("https://github.com/o/r/issues/1")
	if again.ID == got.ID || again.Source == nil || again.Source.Number != 1 {
		t.Errorf("received again %+v", again)
	}
}

func TestCreateOneOffFromIssue(t *testing.T) {
	t.Parallel()
	f := newSourceFixture(t)

	w := f.do(http.MethodPost, taskFromIssue, `{"issue":"o/r#2"}`)
	got := decoded[service.TaskView](t, w, http.StatusCreated)
	if !got.OneOff || got.MilestoneID != "" || got.Title != "Broken link" ||
		got.Description != "Broken link\n\nFix it." || got.Status != string(domain.StatusProposed) ||
		got.Source == nil || got.Source.Number != 2 {
		t.Fatalf("created %+v", got)
	}
	f.wantTaskTagged(w, got.ID)
	if shown := f.source(taskSource(got.ID)); !reflect.DeepEqual(shown, *got.Source) {
		t.Errorf("shown %+v, want %+v", shown, *got.Source)
	}
	if again := f.receiveTask("o/r#2"); again.ID == got.ID || again.Source == nil {
		t.Errorf("received again %+v", again)
	}
}

func TestCheckAndAcceptSource(t *testing.T) {
	t.Parallel()
	f := newSourceFixture(t)
	v := f.receive("o/r#1")
	task := f.receiveTask("o/r#2")

	if r := f.check(v.ID); r.Initiative != v.ID || r.Ref != "o/r#1" || r.State != service.DriftNone ||
		r.CheckedAt.IsZero() || !r.DriftFlaggedAt.IsZero() {
		t.Errorf("unchanged = %+v", r)
	}
	if r := f.checkTask(task.ID); r.Task != task.ID || r.Ref != "o/r#2" || r.State != service.DriftNone {
		t.Errorf("unchanged task = %+v", r)
	}

	f.github.set(1, fakeIssue{title: "Web shop", body: "Sell more."})
	f.github.set(2, fakeIssue{title: "Broken link", body: "Fix both."})
	flagged := f.check(v.ID)
	if flagged.State != service.DriftFlagged || flagged.DriftFlaggedAt.IsZero() {
		t.Errorf("changed = %+v", flagged)
	}
	if r := f.check(v.ID); r.State != service.DriftStillFlagged || !r.DriftFlaggedAt.Equal(flagged.DriftFlaggedAt) {
		t.Errorf("still changed = %+v", r)
	}
	if r := f.checkTask(task.ID); r.State != service.DriftFlagged || r.DriftFlaggedAt.IsZero() {
		t.Errorf("changed task = %+v", r)
	}
	if !f.source(initiativeSource(v.ID)).Drift || !f.source(taskSource(task.ID)).Drift {
		t.Error("the drift is not shown")
	}

	f.github.set(1, fakeIssue{title: "Web shop", body: "Sell things."})
	if r := f.check(v.ID); r.State != service.DriftCleared || !r.DriftFlaggedAt.IsZero() {
		t.Errorf("restored = %+v", r)
	}

	f.github.set(1, fakeIssue{title: "Web shop", body: "Sell more."})
	f.check(v.ID)
	for _, target := range []string{initiativeSource(v.ID), taskSource(task.ID)} {
		w := f.do(http.MethodPost, target+"/accept", "")
		if got := decoded[service.SourceView](t, w, http.StatusOK); got.Drift {
			t.Errorf("accepted %s = %+v", target, got)
		}
	}
	if r := f.check(v.ID); r.State != service.DriftNone {
		t.Errorf("after accepting = %+v", r)
	}
	if r := f.checkTask(task.ID); r.State != service.DriftNone {
		t.Errorf("task after accepting = %+v", r)
	}
	if got := f.get(v.ID).Brief; got != v.Brief {
		t.Errorf("accepting changed the brief to %q", got)
	}
	if got := f.getTask(task.ID).Description; got != task.Description {
		t.Errorf("accepting changed the description to %q", got)
	}
}

func TestRefreshSource(t *testing.T) {
	t.Parallel()
	f := newSourceFixture(t)
	v := f.receive("o/r#1")
	task := f.receiveTask("o/r#2")
	f.github.set(1, fakeIssue{title: "Web shop", body: "Sell more."})
	f.github.set(2, fakeIssue{title: "Broken link", body: "Fix both."})
	f.check(v.ID)

	w := f.do(http.MethodPost, initiativeSource(v.ID)+"/refresh", "")
	res := decoded[service.RefreshResult](t, w, http.StatusOK)
	if res.Source.Drift || res.PreviousBrief == "" {
		t.Fatalf("refreshed = %+v", res)
	}
	if got := f.get(v.ID).Brief; got != "Web shop\n\nSell more." {
		t.Errorf("brief = %q", got)
	}
	w = f.do(http.MethodGet, "/v1/projects/alpha/documents/"+res.PreviousBrief, "")
	doc := decoded[service.DocumentView](t, w, http.StatusOK)
	if doc.Body != v.Brief || doc.Kind != string(domain.DocBrief) || doc.InitiativeID != v.ID {
		t.Errorf("previous brief = %+v", doc)
	}

	w = f.do(http.MethodPost, taskSource(task.ID)+"/refresh", "")
	res = decoded[service.RefreshResult](t, w, http.StatusOK)
	if res.Source.Number != 2 || res.PreviousBrief != "" {
		t.Errorf("refreshed task = %+v", res)
	}
	got := f.getTask(task.ID)
	if got.Description != "Broken link\n\nFix both." || got.Status != task.Status || len(got.Notes) != 1 ||
		!strings.Contains(got.Notes[0].Body, task.Description) {
		t.Errorf("task = %+v", got)
	}
}

func TestSourceReferenceRefused(t *testing.T) {
	t.Parallel()
	f := newSourceFixture(t)
	f.github.set(3, fakeIssue{title: "A change", pull: true})
	tests := []struct{ name, body, message string }{
		{"bare number", `{"issue":"1"}`, "<owner>/<repo>#<number>"},
		{"number with hash", `{"issue":"#1"}`, "<owner>/<repo>#<number>"},
		{"not a reference", `{"issue":"the shop one"}`, "recognized"},
		{"blank", `{"issue":"  "}`, "empty"},
		{"another host", `{"issue":"https://gitlab.com/o/r/issues/1"}`, "github.com"},
		{"a pull request URL", `{"issue":"https://github.com/o/r/pull/1"}`, "pull request"},
		{"a pull request", `{"issue":"o/r#3"}`, "pull request"},
		{"absent", `{}`, "issue"},
		{"empty", `{"issue":""}`, "issue"},
		{"a number", `{"issue":1}`, "issue"},
		{"unknown field", `{"issue":"o/r#1","task":true}`, "task"},
	}
	for _, target := range []string{fromIssue, taskFromIssue} {
		for _, tt := range tests {
			f.wantUnchanged(func() {
				detail := wantError(t, f.do(http.MethodPost, target, tt.body), http.StatusBadRequest, codeInvalid)
				if !strings.Contains(detail.Message, tt.message) {
					t.Errorf("%s: message = %q, want it to contain %q", tt.name, detail.Message, tt.message)
				}
			})
		}
	}
}

func TestSourceIssueMissing(t *testing.T) {
	t.Parallel()
	f := newSourceFixture(t)
	v := f.receive("o/r#1")
	task := f.receiveTask("o/r#2")
	f.github.remove(1)
	f.github.remove(2)

	for _, target := range []string{fromIssue, taskFromIssue} {
		f.wantUnchanged(func() {
			wantError(t, f.do(http.MethodPost, target, `{"issue":"o/r#9"}`), http.StatusNotFound, codeNotFound)
		})
	}
	for _, source := range []string{initiativeSource(v.ID), taskSource(task.ID)} {
		for _, action := range []string{"/check", "/accept", "/refresh"} {
			f.wantUnchanged(func() {
				wantError(t, f.do(http.MethodPost, source+action, ""), http.StatusNotFound, codeNotFound)
			})
		}
		f.source(source)
	}
}

func TestSourceTrackerUnavailable(t *testing.T) {
	t.Parallel()
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	for name, breakTracker := range map[string]func(*sourceFixture){
		"unreachable": func(f *sourceFixture) { f.server.tracker = githubTracker(t, gone.URL) },
		"failing":     func(f *sourceFixture) { f.github.fail(http.StatusInternalServerError) },
		"refusing":    func(f *sourceFixture) { f.github.fail(http.StatusUnauthorized) },
		"limiting":    func(f *sourceFixture) { f.github.fail(http.StatusTooManyRequests) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newSourceFixture(t)
			v := f.receive("o/r#1")
			task := f.receiveTask("o/r#2")
			breakTracker(f)

			calls := []string{fromIssue, taskFromIssue}
			for _, source := range []string{initiativeSource(v.ID), taskSource(task.ID)} {
				calls = append(calls, source+"/check", source+"/accept", source+"/refresh")
			}
			for _, target := range calls {
				var body string
				if strings.HasSuffix(target, "/from-issue") {
					body = `{"issue":"o/r#1"}`
				}
				f.wantUnchanged(func() {
					wantError(t, f.do(http.MethodPost, target, body), http.StatusServiceUnavailable, codeUnavailable)
				})
			}
			f.source(initiativeSource(v.ID))
			f.source(taskSource(task.ID))
		})
	}
}

func TestSourceTrackerNotConfigured(t *testing.T) {
	t.Parallel()
	missingToken := func() (issuetracker.Tracker, error) {
		return issuetracker.Require(&config.Config{IssueTracker: config.IssueTrackerConfig{
			Provider: config.IssueTrackerGitHub,
			Timeout:  time.Second,
			GitHub:   config.IssueTrackerGitHubConfig{TokenEnv: "GH_TOKEN"},
		}}, func(string) (string, bool) { return "", false })
	}
	for name, tt := range map[string]struct {
		tracker func() (issuetracker.Tracker, error)
		setting string
	}{
		"no tracker":    {noTracker, "issue_tracker.provider"},
		"missing token": {missingToken, "issue_tracker.github.token_env"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newSourceFixture(t)
			v := f.receive("o/r#1")
			task := f.receiveTask("o/r#2")
			f.server.tracker = tt.tracker

			calls := []string{fromIssue, taskFromIssue}
			for _, source := range []string{initiativeSource(v.ID), taskSource(task.ID)} {
				calls = append(calls, source+"/check", source+"/accept", source+"/refresh")
			}
			for _, target := range calls {
				var body string
				if strings.HasSuffix(target, "/from-issue") {
					body = `{"issue":"o/r#1"}`
				}
				f.wantUnchanged(func() {
					detail := wantError(t, f.do(http.MethodPost, target, body), http.StatusBadRequest, codeInvalid)
					if !strings.Contains(detail.Message, tt.setting) {
						t.Errorf("%s: message = %q, want it to name %s", target, detail.Message, tt.setting)
					}
				})
			}
			// Showing a source reads no issue.
			f.source(initiativeSource(v.ID))
			f.source(taskSource(task.ID))
		})
	}
}

func TestSourceAccess(t *testing.T) {
	t.Parallel()
	f := newSourceFixture(t)
	v := f.receive("o/r#1")
	task := f.receiveTask("o/r#2")
	before := f.github.count()

	for _, source := range []string{initiativeSource(v.ID), taskSource(task.ID)} {
		w := f.send(f.readerSecret, http.MethodGet, source, "")
		decoded[service.SourceView](t, w, http.StatusOK)
		for _, action := range []string{"/check", "/accept", "/refresh"} {
			w := f.send(f.readerSecret, http.MethodPost, source+action, "")
			wantError(t, w, http.StatusForbidden, codeForbidden)
		}
	}
	for _, target := range []string{fromIssue, taskFromIssue} {
		w := f.send(f.readerSecret, http.MethodPost, target, `{"issue":"o/r#1"}`)
		wantError(t, w, http.StatusForbidden, codeForbidden)
	}
	if got := f.github.count(); got != before {
		t.Errorf("refused requests reached the tracker %d times", got-before)
	}
}

func TestSourceTargetNotFound(t *testing.T) {
	t.Parallel()
	f := newSourceFixture(t)
	beta := "/v1/projects/beta"
	w := f.do(http.MethodPost, beta+"/initiatives/from-issue", `{"issue":"o/r#1"}`)
	theirs := decoded[service.InitiativeView](t, w, http.StatusCreated)
	w = f.do(http.MethodPost, beta+"/one-off-tasks/from-issue", `{"issue":"o/r#2"}`)
	theirTask := decoded[service.TaskView](t, w, http.StatusCreated)
	f.receiveTask("o/r#2")
	hidden, _ := f.hiddenParents()
	if len(hidden) != 1 {
		t.Fatalf("hidden initiatives = %v", hidden)
	}
	unlinked := f.initiative("alpha", "No source")
	milestone := f.milestone(unlinked.ID, "First")
	w = f.do(http.MethodPost, tasksPath, `{"milestone_id":"`+milestone.ID+`","title":"Build"}`)
	planned := decoded[service.TaskView](t, w, http.StatusCreated)
	bare := f.quick("alpha", "No source either")
	before := f.github.count()

	each := func(source string, status int, code, message string) {
		t.Helper()
		for _, request := range []struct{ method, action string }{
			{http.MethodGet, ""},
			{http.MethodPost, "/check"},
			{http.MethodPost, "/accept"},
			{http.MethodPost, "/refresh"},
		} {
			f.wantUnchanged(func() {
				t.Helper()
				detail := wantError(t, f.do(request.method, source+request.action, ""), status, code)
				if !strings.Contains(detail.Message, message) {
					t.Errorf("%s%s: message = %q, want it to contain %q", source, request.action, detail.Message, message)
				}
			})
		}
	}
	notFound := func(source, message string) {
		t.Helper()
		each(source, http.StatusNotFound, codeNotFound, message)
	}
	notFound(initiativeSource(theirs.ID), "not found")
	notFound(taskSource(theirTask.ID), "not found")
	notFound(initiativeSource("I-999"), "not found")
	notFound(taskSource("T-999"), "not found")
	notFound(initiativeSource(hidden[0]), "not found")
	notFound(initiativeSource(unlinked.ID), unlinked.ID+" has no source")
	notFound(taskSource(bare.ID), bare.ID+" has no source")
	each(taskSource(planned.ID), http.StatusBadRequest, codeInvalid, unlinked.ID)
	each(initiativeSource("T-1"), http.StatusBadRequest, codeInvalid, "T-1")
	if got := f.github.count(); got != before {
		t.Errorf("refused requests reached the tracker %d times", got-before)
	}
}

func TestSourceOfAnArchivedInitiative(t *testing.T) {
	t.Parallel()
	f := newSourceFixture(t)
	v := f.receive("o/r#1")
	w := f.do(http.MethodPost, initiativesPath+"/"+v.ID+"/archive", `{"promote":"none"}`)
	decoded[service.InitiativeView](t, w, http.StatusOK)
	f.github.set(1, fakeIssue{title: "Web shop", body: "Sell more."})

	f.source(initiativeSource(v.ID))
	if r := f.check(v.ID); r.State != service.DriftFlagged {
		t.Errorf("check = %+v", r)
	}
	f.wantUnchanged(func() {
		w := f.do(http.MethodPost, initiativeSource(v.ID)+"/refresh", "")
		wantError(t, w, http.StatusConflict, codeArchived)
	})
	w = f.do(http.MethodPost, initiativeSource(v.ID)+"/accept", "")
	if got := decoded[service.SourceView](t, w, http.StatusOK); got.Drift {
		t.Errorf("accepted = %+v", got)
	}
}
