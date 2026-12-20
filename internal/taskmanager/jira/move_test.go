package jira

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/config"
)

type transitionDef struct{ id, name, from, to string }

// workflow plays Jira's issue status and transitions for one issue.
type workflow struct {
	mu          sync.Mutex
	status      string
	transitions []transitionDef
	log         []string
	srv         *httptest.Server
}

func newWorkflow(t *testing.T, status string, transitions ...transitionDef) *workflow {
	t.Helper()
	w := &workflow{status: status, transitions: transitions}
	w.srv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		c := capture(t, r)
		w.mu.Lock()
		defer w.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && c.path == "/rest/api/3/issue/PROJ-1":
			_ = json.NewEncoder(rw).Encode(map[string]any{"fields": map[string]any{"status": map[string]string{"name": w.status}}})
		case r.Method == http.MethodGet && c.path == "/rest/api/3/issue/PROJ-1/transitions":
			var out []map[string]any
			for _, tr := range w.transitions {
				if strings.EqualFold(tr.from, w.status) {
					out = append(out, map[string]any{"id": tr.id, "name": tr.name, "to": map[string]string{"name": tr.to}})
				}
			}
			_ = json.NewEncoder(rw).Encode(map[string]any{"transitions": out})
		case r.Method == http.MethodPost && c.path == "/rest/api/3/issue/PROJ-1/transitions":
			id, _ := c.body["transition"].(map[string]any)["id"].(string)
			for _, tr := range w.transitions {
				if tr.id == id && strings.EqualFold(tr.from, w.status) {
					w.status = tr.to
					w.log = append(w.log, tr.id)
					rw.WriteHeader(http.StatusNoContent)
					return
				}
			}
			rw.WriteHeader(http.StatusBadRequest)
		default:
			t.Errorf("unexpected request %s %s", r.Method, c.path)
			rw.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(w.srv.Close)
	return w
}

func (w *workflow) state() (string, []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.status, append([]string(nil), w.log...)
}

func (w *workflow) client(t *testing.T) *Client {
	t.Helper()
	return newTestClient(t, w.srv.URL, 0)
}

func standardFlow(t *testing.T, status string) *workflow {
	return newWorkflow(t, status,
		transitionDef{"11", "Start", "To Do", "In Progress"},
		transitionDef{"21", "Finish", "In Progress", "Done"},
		transitionDef{"31", "Triage", "To Be Sized", "To Do"},
		transitionDef{"41", "Drop", "To Do", "Cancelled"},
	)
}

func assertMoved(t *testing.T, w *workflow, wantStatus string, wantLog ...string) {
	t.Helper()
	status, log := w.state()
	if status != wantStatus || strings.Join(log, ",") != strings.Join(wantLog, ",") {
		t.Errorf("status = %q, transitions = %v; want %q, %v", status, log, wantStatus, wantLog)
	}
}

func TestMoveIssueDirect(t *testing.T) {
	t.Parallel()
	w := standardFlow(t, "To Do")
	if err := w.client(t).MoveIssue(context.Background(), "PROJ-1", []string{"In Progress"}, nil); err != nil {
		t.Fatal(err)
	}
	assertMoved(t, w, "In Progress", "11")
}

func TestMoveIssueAlreadyThere(t *testing.T) {
	t.Parallel()
	w := standardFlow(t, "In Progress")
	if err := w.client(t).MoveIssue(context.Background(), "PROJ-1", []string{"In Progress"}, nil); err != nil {
		t.Fatal(err)
	}
	assertMoved(t, w, "In Progress")
}

func TestMoveIssueFollowsPath(t *testing.T) {
	t.Parallel()
	w := standardFlow(t, "To Be Sized")
	if err := w.client(t).MoveIssue(context.Background(), "PROJ-1", []string{"To Do", "In Progress", "Done"}, nil); err != nil {
		t.Fatal(err)
	}
	assertMoved(t, w, "Done", "31", "11", "21")
}

func TestMoveIssueResumesFromCurrentStep(t *testing.T) {
	t.Parallel()
	w := standardFlow(t, "In Progress")
	if err := w.client(t).MoveIssue(context.Background(), "PROJ-1", []string{"To Do", "In Progress", "Done"}, nil); err != nil {
		t.Fatal(err)
	}
	assertMoved(t, w, "Done", "21")
}

func TestMoveIssueMatchesTargetNotTransitionName(t *testing.T) {
	t.Parallel()
	w := newWorkflow(t, "To Do",
		transitionDef{"1", "In Progress", "To Do", "Blocked"},
		transitionDef{"2", "Start", "To Do", "In Progress"},
	)
	if err := w.client(t).MoveIssue(context.Background(), "PROJ-1", []string{"In Progress"}, nil); err != nil {
		t.Fatal(err)
	}
	assertMoved(t, w, "In Progress", "2")
}

func TestMoveIssueCaseInsensitive(t *testing.T) {
	t.Parallel()
	w := standardFlow(t, "to do")
	if err := w.client(t).MoveIssue(context.Background(), "PROJ-1", []string{"IN PROGRESS", "done"}, nil); err != nil {
		t.Fatal(err)
	}
	assertMoved(t, w, "Done", "11", "21")
}

func TestMoveIssueNoTransitionListsReachable(t *testing.T) {
	t.Parallel()
	w := standardFlow(t, "To Do")
	err := w.client(t).MoveIssue(context.Background(), "PROJ-1", []string{"In Progress", "Shipped"}, nil)
	const want = `jira: PROJ-1: no transition to status "Shipped"; reachable statuses: Done`
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	assertMoved(t, w, "In Progress", "11")

	w = newWorkflow(t, "Done")
	err = w.client(t).MoveIssue(context.Background(), "PROJ-1", []string{"To Do"}, nil)
	if err == nil || !strings.HasSuffix(err.Error(), "reachable statuses: none") {
		t.Errorf("err = %v, want one ending in 'reachable statuses: none'", err)
	}
}

func TestSetStatusUsesMapAndCancelled(t *testing.T) {
	t.Parallel()
	cfg := func(url, canceled string) config.JiraConfig {
		c := testConfig(url)
		c.StatusMap = map[string][]string{"TODO": {"To Do"}, "IN_PROGRESS": {"In Progress"}, "DONE": {"Done"}, "BLOCKED": {" "}}
		c.CanceledStatus = canceled
		return c
	}
	set := func(w *workflow, canceled, status string) error {
		return NewProvider(cfg(w.srv.URL, canceled), 0, goodEnv(), testHTTPClient(t)).SetStatus(context.Background(), "PROJ-1", status)
	}

	w := standardFlow(t, "To Be Sized")
	for _, tc := range []struct {
		status, want string
		log          []string
	}{
		{"TODO", "To Do", []string{"31"}},
		{"IN_PROGRESS", "In Progress", []string{"31", "11"}},
		{"DONE", "Done", []string{"31", "11", "21"}},
	} {
		if err := set(w, "", tc.status); err != nil {
			t.Fatalf("%s: %v", tc.status, err)
		}
		assertMoved(t, w, tc.want, tc.log...)
	}

	quiet := standardFlow(t, "To Do")
	quiet.srv.Config.Handler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected request")
	})
	for _, status := range []string{"PROPOSED", "BLOCKED", "CANCELLED"} {
		if err := set(quiet, "", status); err != nil {
			t.Errorf("%s: %v", status, err)
		}
	}

	c := standardFlow(t, "To Do")
	if err := set(c, "Cancelled", "CANCELLED"); err != nil {
		t.Fatal(err)
	}
	assertMoved(t, c, "Cancelled", "41")
}
