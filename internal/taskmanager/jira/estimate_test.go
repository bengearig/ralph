package jira

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/config"
)

// estimateIssue plays one issue with a status, an issue type and time tracking.
type estimateIssue struct {
	mu                            sync.Mutex
	status                        string
	issueType                     string
	tracking                      map[string]any
	puts                          []map[string]any
	estimateReqs, transitionPosts int
	srv                           *httptest.Server
}

func newEstimateIssue(t *testing.T, status, issueType string, tracking map[string]any) *estimateIssue {
	t.Helper()
	e := &estimateIssue{status: status, issueType: issueType, tracking: tracking}
	e.srv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		c := capture(t, r)
		e.mu.Lock()
		defer e.mu.Unlock()
		if strings.Contains(r.URL.RawQuery, "timetracking") || (r.Method == http.MethodPut && c.path == "/rest/api/3/issue/PROJ-1") {
			e.estimateReqs++
		}
		switch {
		case r.Method == http.MethodGet && c.path == "/rest/api/3/issue/PROJ-1":
			_ = json.NewEncoder(rw).Encode(map[string]any{"fields": map[string]any{
				"status":       map[string]string{"name": e.status},
				"issuetype":    map[string]string{"name": e.issueType},
				"timetracking": e.tracking,
			}})
		case r.Method == http.MethodPut && c.path == "/rest/api/3/issue/PROJ-1":
			e.puts = append(e.puts, c.body)
			rw.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && c.path == "/rest/api/3/issue/PROJ-1/transitions":
			_ = json.NewEncoder(rw).Encode(map[string]any{"transitions": []map[string]any{
				{"id": "11", "name": "Start", "to": map[string]string{"name": "In Progress"}},
			}})
		case r.Method == http.MethodPost && c.path == "/rest/api/3/issue/PROJ-1/transitions":
			e.transitionPosts++
			e.status = "In Progress"
			rw.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request %s %s", r.Method, c.path)
			rw.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(e.srv.Close)
	return e
}

func (e *estimateIssue) client(t *testing.T) *Client { return newTestClient(t, e.srv.URL, 0) }

func (e *estimateIssue) snapshot() (puts []map[string]any, estimateReqs, transitions int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]map[string]any(nil), e.puts...), e.estimateReqs, e.transitionPosts
}

func pickFixed(value string) func(string) string { return func(string) string { return value } }

func TestEnsureOriginalEstimateSetsWhenMissing(t *testing.T) {
	t.Parallel()
	e := newEstimateIssue(t, "To Do", "Sub-task", map[string]any{})
	var gotType string
	err := e.client(t).EnsureOriginalEstimate(context.Background(), "PROJ-1", func(typ string) string {
		gotType = typ
		return "1d 4h"
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotType != "Sub-task" {
		t.Errorf("pick got issue type %q, want Sub-task", gotType)
	}
	puts, _, _ := e.snapshot()
	want := []map[string]any{{"fields": map[string]any{"timetracking": map[string]any{"originalEstimate": "1d 4h"}}}}
	if !reflect.DeepEqual(puts, want) {
		t.Errorf("PUT bodies = %v, want %v", puts, want)
	}
}

func TestEnsureOriginalEstimateKeepsExisting(t *testing.T) {
	t.Parallel()
	for name, tracking := range map[string]map[string]any{
		"text":    {"originalEstimate": "3h"},
		"seconds": {"originalEstimateSeconds": 600},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEstimateIssue(t, "To Do", "Task", tracking)
			if err := e.client(t).EnsureOriginalEstimate(context.Background(), "PROJ-1", pickFixed("5m")); err != nil {
				t.Fatal(err)
			}
			if puts, _, _ := e.snapshot(); len(puts) != 0 {
				t.Errorf("PUT bodies = %v, want none", puts)
			}
		})
	}
}

func TestEnsureOriginalEstimateEmptyPickSetsNothing(t *testing.T) {
	t.Parallel()
	e := newEstimateIssue(t, "To Do", "Task", map[string]any{})
	if err := e.client(t).EnsureOriginalEstimate(context.Background(), "PROJ-1", pickFixed("")); err != nil {
		t.Fatal(err)
	}
	if puts, _, _ := e.snapshot(); len(puts) != 0 {
		t.Errorf("PUT bodies = %v, want none", puts)
	}
}

func TestMoveIssuePrepareRunsOnceBeforeFirstStep(t *testing.T) {
	t.Parallel()
	e := newEstimateIssue(t, "To Do", "Task", map[string]any{})
	calls, transitionsAtCall := 0, -1
	prepare := func(context.Context) error {
		calls++
		_, _, transitionsAtCall = e.snapshot()
		return nil
	}
	if err := e.client(t).MoveIssue(context.Background(), "PROJ-1", []string{"In Progress"}, prepare); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || transitionsAtCall != 0 {
		t.Errorf("prepare calls = %d, transitions at call = %d; want 1 and 0", calls, transitionsAtCall)
	}
	if _, _, n := e.snapshot(); n != 1 {
		t.Errorf("transitions = %d, want 1", n)
	}
}

func TestMoveIssueSkipsPrepareWhenNoStep(t *testing.T) {
	t.Parallel()
	e := newEstimateIssue(t, "In Progress", "Task", map[string]any{})
	p := NewProvider(estimateConfig(e.srv.URL, config.JiraOriginalEstimate{Task: "5m"}), 0, goodEnv(), testHTTPClient(t))
	called := false
	if err := e.client(t).MoveIssue(context.Background(), "PROJ-1", []string{"In Progress"}, func(context.Context) error {
		called = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := p.SetStatus(context.Background(), "PROJ-1", "IN_PROGRESS"); err != nil {
		t.Fatal(err)
	}
	puts, estimateReqs, transitions := e.snapshot()
	if called || len(puts) != 0 || estimateReqs != 0 || transitions != 0 {
		t.Errorf("called = %v, puts = %v, estimate requests = %d, transitions = %d; want none", called, puts, estimateReqs, transitions)
	}
}

func TestMoveIssuePrepareErrorStopsMove(t *testing.T) {
	t.Parallel()
	e := newEstimateIssue(t, "To Do", "Task", map[string]any{})
	boom := errors.New("boom")
	err := e.client(t).MoveIssue(context.Background(), "PROJ-1", []string{"In Progress"}, func(context.Context) error { return boom })
	if !errors.Is(err, boom) {
		t.Errorf("err = %v, want boom", err)
	}
	if _, _, n := e.snapshot(); n != 0 {
		t.Errorf("transitions = %d, want 0", n)
	}
}

func estimateConfig(url string, est config.JiraOriginalEstimate) config.JiraConfig {
	c := testConfig(url)
	c.StatusMap = map[string][]string{"IN_PROGRESS": {"In Progress"}}
	c.OriginalEstimate = est
	return c
}

func TestSetStatusSetsEstimateForCardKind(t *testing.T) {
	t.Parallel()
	est := config.JiraOriginalEstimate{Initiative: "3d", Milestone: "2h", Task: "5m"}
	for _, tc := range []struct{ issueType, want string }{
		{"Sub-task", "5m"},
		{"sub-TASK", "5m"},
		{"Task", "2h"},
		{"TASK", "2h"},
		{"Epic", "3d"},
		{"Bug", ""},
	} {
		t.Run(tc.issueType, func(t *testing.T) {
			t.Parallel()
			e := newEstimateIssue(t, "To Do", tc.issueType, map[string]any{})
			p := NewProvider(estimateConfig(e.srv.URL, est), 0, goodEnv(), testHTTPClient(t))
			if err := p.SetStatus(context.Background(), "PROJ-1", "IN_PROGRESS"); err != nil {
				t.Fatal(err)
			}
			puts, _, transitions := e.snapshot()
			if transitions != 1 {
				t.Errorf("transitions = %d, want 1", transitions)
			}
			var want []map[string]any
			if tc.want != "" {
				want = []map[string]any{{"fields": map[string]any{"timetracking": map[string]any{"originalEstimate": tc.want}}}}
			}
			if !reflect.DeepEqual(puts, want) {
				t.Errorf("PUT bodies = %v, want %v", puts, want)
			}
		})
	}
}

func TestSetStatusWithoutEstimatesMakesNoEstimateRequests(t *testing.T) {
	t.Parallel()
	e := newEstimateIssue(t, "To Do", "Sub-task", map[string]any{})
	p := NewProvider(estimateConfig(e.srv.URL, config.JiraOriginalEstimate{}), 0, goodEnv(), testHTTPClient(t))
	if err := p.SetStatus(context.Background(), "PROJ-1", "IN_PROGRESS"); err != nil {
		t.Fatal(err)
	}
	puts, estimateReqs, transitions := e.snapshot()
	if len(puts) != 0 || estimateReqs != 0 || transitions != 1 {
		t.Errorf("puts = %v, estimate requests = %d, transitions = %d; want none, 0 and 1", puts, estimateReqs, transitions)
	}
}
