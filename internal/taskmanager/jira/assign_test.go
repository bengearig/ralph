package jira

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/taskmanager"
)

type assignServer struct {
	*httptest.Server
	mu         sync.Mutex
	reqs       []string
	status     string
	assignees  map[string]*userJSON
	failMyself int
	failPath   string
	assigned   map[string]string
}

func newAssignServer(t *testing.T, status string, assignees map[string]*userJSON) *assignServer {
	t.Helper()
	s := &assignServer{status: status, assignees: assignees, assigned: map[string]string{}}
	s.Server = httptest.NewServer(s.handle(t))
	t.Cleanup(s.Close)
	return s
}

func (s *assignServer) handle(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := capture(t, r)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.reqs = append(s.reqs, r.Method+" "+c.path)
		switch {
		case s.failPath != "" && c.path == s.failPath:
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"errorMessages":["no"]}`))
		case c.path == "/rest/api/3/myself":
			if s.failMyself > 0 {
				s.failMyself--
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(userJSON{AccountID: "me-1", DisplayName: "Token User"})
		case r.Method == http.MethodGet && strings.HasSuffix(c.path, "/transitions"):
			_ = json.NewEncoder(w).Encode(map[string]any{"transitions": []map[string]any{
				{"id": "11", "name": "Start", "to": map[string]string{"name": "In Progress"}},
			}})
		case r.Method == http.MethodGet && strings.HasPrefix(c.path, "/rest/api/3/issue/"):
			key := strings.TrimPrefix(c.path, "/rest/api/3/issue/")
			_ = json.NewEncoder(w).Encode(map[string]any{"fields": map[string]any{
				"assignee": s.assignees[key],
				"status":   map[string]string{"name": s.status},
			}})
		case r.Method == http.MethodPut && strings.HasSuffix(c.path, "/assignee"):
			key := strings.TrimSuffix(strings.TrimPrefix(c.path, "/rest/api/3/issue/"), "/assignee")
			s.assigned[key], _ = c.body["accountId"].(string)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && strings.HasSuffix(c.path, "/transitions"):
			s.status = "In Progress"
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

func (s *assignServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.reqs)
}

func (s *assignServer) count(req string) int {
	n := 0
	for _, r := range s.requests() {
		if r == req {
			n++
		}
	}
	return n
}

func (s *assignServer) moved() bool { return s.count("POST /rest/api/3/issue/PROJ-1/transitions") > 0 }

func assignProvider(t *testing.T, url string, on bool, mutate ...func(*config.JiraConfig)) *Provider {
	t.Helper()
	cfg := testConfig(url)
	cfg.StatusMap = map[string][]string{"IN_PROGRESS": {"In Progress"}, "DONE": {"Done"}}
	cfg.AssignOnStart = on
	for _, m := range mutate {
		m(&cfg)
	}
	return NewProvider(cfg, 0, goodEnv(), testHTTPClient(t))
}

func TestAssignOffMakesNoExtraRequests(t *testing.T) {
	t.Parallel()
	s := newAssignServer(t, "To Do", nil)
	if err := assignProvider(t, s.URL, false).SetStatus(context.Background(), "PROJ-1", "IN_PROGRESS"); err != nil {
		t.Fatal(err)
	}
	for _, r := range s.requests() {
		if strings.Contains(r, "/myself") || strings.Contains(r, "/assignee") || strings.Contains(r, "fields=assignee") {
			t.Errorf("unexpected request %s", r)
		}
	}
	if s.count("GET /rest/api/3/myself")+len(s.assigned) != 0 || !s.moved() {
		t.Errorf("requests = %v, want only the move", s.requests())
	}
}

func TestAssignUnassignedCardThenMoves(t *testing.T) {
	t.Parallel()
	s := newAssignServer(t, "To Do", nil)
	if err := assignProvider(t, s.URL, true).SetStatus(context.Background(), "PROJ-1", "IN_PROGRESS"); err != nil {
		t.Fatal(err)
	}
	reqs := s.requests()
	want := []string{
		"GET /rest/api/3/myself",
		"GET /rest/api/3/issue/PROJ-1",
		"PUT /rest/api/3/issue/PROJ-1/assignee",
		"POST /rest/api/3/issue/PROJ-1/transitions",
	}
	var order []string
	for _, r := range reqs {
		if slices.Contains(want, r) && !slices.Contains(order, r) {
			order = append(order, r)
		}
	}
	if !slices.Equal(order, want) {
		t.Errorf("requests = %v, want %v in order", reqs, want)
	}
	if s.assigned["PROJ-1"] != "me-1" {
		t.Errorf("assigned = %v, want PROJ-1 to the token's user", s.assigned)
	}
}

func TestAssignedToTokenUserIsLeftAndMoved(t *testing.T) {
	t.Parallel()
	s := newAssignServer(t, "To Do", map[string]*userJSON{"PROJ-1": {AccountID: "me-1", DisplayName: "Token User"}})
	if err := assignProvider(t, s.URL, true).SetStatus(context.Background(), "PROJ-1", "IN_PROGRESS"); err != nil {
		t.Fatal(err)
	}
	if s.count("PUT /rest/api/3/issue/PROJ-1/assignee") != 0 || !s.moved() {
		t.Errorf("requests = %v, want a move and no assignment", s.requests())
	}
}

func TestAssignedToOtherIsConflictAndNotMoved(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, display, want string }{
		{"display name", "Dana Smith", "Dana Smith"},
		{"account id", "", "acct-9"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newAssignServer(t, "To Do", map[string]*userJSON{"PROJ-1": {AccountID: "acct-9", DisplayName: tc.display}})
			err := assignProvider(t, s.URL, true).SetStatus(context.Background(), "PROJ-1", "IN_PROGRESS")
			var conflict *taskmanager.AssigneeConflictError
			if !errors.As(err, &conflict) {
				t.Fatalf("err = %v, want an *AssigneeConflictError", err)
			}
			if conflict.Key != "PROJ-1" || conflict.Assignee != tc.want {
				t.Errorf("conflict = %+v, want PROJ-1 held by %q", conflict, tc.want)
			}
			if want := "card PROJ-1 is already assigned to " + tc.want; err.Error() != want {
				t.Errorf("message = %q, want %q", err, want)
			}
			if s.count("PUT /rest/api/3/issue/PROJ-1/assignee") != 0 || s.moved() {
				t.Errorf("requests = %v, want no assignment and no move", s.requests())
			}
		})
	}
}

func TestAssignRunsWhenInProgressMappingIsBlank(t *testing.T) {
	t.Parallel()
	s := newAssignServer(t, "To Do", nil)
	p := assignProvider(t, s.URL, true, func(c *config.JiraConfig) { c.StatusMap["IN_PROGRESS"] = []string{" "} })
	if err := p.SetStatus(context.Background(), "PROJ-1", "IN_PROGRESS"); err != nil {
		t.Fatal(err)
	}
	if s.assigned["PROJ-1"] != "me-1" || s.moved() {
		t.Errorf("assigned = %v, moved = %v, want an assignment and no move", s.assigned, s.moved())
	}
}

func TestAssignRunsWhenCardAlreadyInProgress(t *testing.T) {
	t.Parallel()
	s := newAssignServer(t, "In Progress", nil)
	if err := assignProvider(t, s.URL, true).SetStatus(context.Background(), "PROJ-1", "IN_PROGRESS"); err != nil {
		t.Fatal(err)
	}
	if s.assigned["PROJ-1"] != "me-1" || s.moved() {
		t.Errorf("assigned = %v, moved = %v, want an assignment and no move", s.assigned, s.moved())
	}
}

func TestTokenUserIsCachedAcrossCalls(t *testing.T) {
	t.Parallel()
	s := newAssignServer(t, "In Progress", nil)
	p := assignProvider(t, s.URL, true)
	for _, key := range []string{"PROJ-1", "PROJ-2"} {
		if err := p.SetStatus(context.Background(), key, "IN_PROGRESS"); err != nil {
			t.Fatal(err)
		}
	}
	if n := s.count("GET /rest/api/3/myself"); n != 1 {
		t.Errorf("myself requests = %d, want 1", n)
	}
	if len(s.assigned) != 2 {
		t.Errorf("assigned = %v, want both cards", s.assigned)
	}
}

func TestFailedTokenUserLookupIsRetried(t *testing.T) {
	t.Parallel()
	s := newAssignServer(t, "In Progress", nil)
	s.failMyself = 1
	p := assignProvider(t, s.URL, true)
	err := p.SetStatus(context.Background(), "PROJ-1", "IN_PROGRESS")
	var conflict *taskmanager.AssigneeConflictError
	if err == nil || errors.As(err, &conflict) {
		t.Fatalf("err = %v, want an ordinary error", err)
	}
	if err := p.SetStatus(context.Background(), "PROJ-1", "IN_PROGRESS"); err != nil {
		t.Fatal(err)
	}
	if n := s.count("GET /rest/api/3/myself"); n != 2 {
		t.Errorf("myself requests = %d, want 2", n)
	}
}

func TestOtherStatusesDoNotAssign(t *testing.T) {
	t.Parallel()
	s := newAssignServer(t, "In Progress", nil)
	s.status = "To Do"
	p := assignProvider(t, s.URL, true, func(c *config.JiraConfig) { c.StatusMap["TODO"] = []string{"To Do"} })
	for _, status := range []string{"TODO", "DONE", "BLOCKED", "CANCELLED", "PROPOSED"} {
		_ = p.SetStatus(context.Background(), "PROJ-1", status)
	}
	for _, r := range s.requests() {
		if strings.Contains(r, "/myself") || strings.Contains(r, "/assignee") {
			t.Errorf("unexpected request %s", r)
		}
	}
	if len(s.assigned) != 0 {
		t.Errorf("assigned = %v, want none", s.assigned)
	}
}

func TestAssignPermissionHint(t *testing.T) {
	t.Parallel()
	s := newAssignServer(t, "To Do", nil)
	s.failPath = "/rest/api/3/issue/PROJ-1/assignee"
	err := assignProvider(t, s.URL, true).SetStatus(context.Background(), "PROJ-1", "IN_PROGRESS")
	var conflict *taskmanager.AssigneeConflictError
	if err == nil || errors.As(err, &conflict) {
		t.Fatalf("err = %v, want an ordinary error", err)
	}
	if want := "the token's user has the Assign Issues permission in the project"; !strings.Contains(err.Error(), want) {
		t.Errorf("err = %q, want it to contain %q", err, want)
	}
	if s.moved() {
		t.Error("the card moved after a failed assignment")
	}
}
