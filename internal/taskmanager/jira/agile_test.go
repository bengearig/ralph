package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/taskmanager"
)

const agileBoard = 7

type agileSprint struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
	Start string `json:"startDate,omitempty"`
}

type agileServer struct {
	*httptest.Server
	mu       sync.Mutex
	reqs     []string
	sprints  []agileSprint
	cardIn   *agileSprint
	added    map[int64][]string
	failPath string
}

func newAgileServer(t *testing.T, sprints ...agileSprint) *agileServer {
	t.Helper()
	s := &agileServer{sprints: sprints, added: map[int64][]string{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.Close)
	return s
}

func (s *agileServer) handle(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = append(s.reqs, r.Method+" "+r.URL.Path)
	switch {
	case s.failPath != "" && strings.HasPrefix(r.URL.Path, s.failPath):
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"errorMessages":["no"]}`))
	case r.Method == http.MethodGet && r.URL.Path == fmt.Sprintf("/rest/agile/1.0/board/%d/sprint", agileBoard):
		q := r.URL.Query()
		states := strings.Split(q.Get("state"), ",")
		var all []agileSprint
		for _, sp := range s.sprints {
			for _, st := range states {
				if sp.State == st {
					all = append(all, sp)
				}
			}
		}
		start, _ := strconv.Atoi(q.Get("startAt"))
		size, _ := strconv.Atoi(q.Get("maxResults"))
		end := min(start+size, len(all))
		start = min(start, end)
		_ = json.NewEncoder(w).Encode(map[string]any{"values": all[start:end], "isLast": end == len(all)})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/rest/agile/1.0/issue/"):
		_ = json.NewEncoder(w).Encode(map[string]any{"fields": map[string]any{"sprint": s.cardIn}})
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/rest/agile/1.0/sprint/") && strings.HasSuffix(r.URL.Path, "/issue"):
		id, _ := strconv.ParseInt(strings.Split(r.URL.Path, "/")[5], 10, 64)
		var body struct {
			Issues []string `json:"issues"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		s.added[id] = append(s.added[id], body.Issues...)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *agileServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

func (s *agileServer) addedTo(t *testing.T) (int64, []string) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.added) != 1 {
		t.Fatalf("cards were added to %d sprints (%v), want 1", len(s.added), s.added)
	}
	for id, keys := range s.added {
		return id, keys
	}
	return 0, nil
}

func (s *agileServer) nothingAdded(t *testing.T) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.added) != 0 {
		t.Errorf("cards were added: %v", s.added)
	}
}

func sprintProvider(t *testing.T, srv *agileServer, when string) *Provider {
	t.Helper()
	cfg := testConfig(srv.URL)
	cfg.Sprint = config.JiraSprint{Board: agileBoard, When: when}
	return NewProvider(cfg, 0, goodEnv(), testHTTPClient(t))
}

func milestoneSprint(name string) taskmanager.SprintRequest {
	return taskmanager.SprintRequest{Kind: domain.KindMilestone, Moment: taskmanager.SprintMomentCreated, Sprint: name}
}

func ts(day int) string {
	return time.Date(2031, 1, day, 9, 0, 0, 0, time.UTC).Format("2006-01-02T15:04:05.000Z07:00")
}

func TestBoardSprintsPages(t *testing.T) {
	t.Parallel()
	var many []agileSprint
	for i := 1; i <= sprintPageSize+1; i++ {
		many = append(many, agileSprint{ID: int64(i), Name: "S" + strconv.Itoa(i), State: "future"})
	}
	srv := newAgileServer(t, many...)
	got, err := newTestClient(t, srv.URL, 0).BoardSprints(context.Background(), agileBoard, "future")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(many) || got[len(got)-1].ID != int64(len(many)) {
		t.Errorf("got %d sprints, want %d", len(got), len(many))
	}
	if reqs := srv.requests(); len(reqs) != 2 {
		t.Errorf("requests = %v, want one per page", reqs)
	}
}

func TestCardSprintAndStartDate(t *testing.T) {
	t.Parallel()
	srv := newAgileServer(t)
	c := newTestClient(t, srv.URL, 0)
	got, err := c.CardSprint(context.Background(), "PROJ-1")
	if err != nil || got != nil {
		t.Fatalf("CardSprint = %v, %v, want nil, nil", got, err)
	}
	srv.cardIn = &agileSprint{ID: 4, Name: "S4", State: "active", Start: ts(3)}
	got, err = c.CardSprint(context.Background(), "PROJ-1")
	if err != nil || got == nil || got.ID != 4 || got.State != "active" || got.StartDate.Day() != 3 {
		t.Fatalf("CardSprint = %+v, %v", got, err)
	}
}

func TestAgileErrorHints(t *testing.T) {
	t.Parallel()
	srv := newAgileServer(t)
	srv.failPath = "/rest/agile/1.0/"
	c := newTestClient(t, srv.URL, 0)
	_, err := c.BoardSprints(context.Background(), agileBoard, "active")
	if err == nil || !strings.Contains(err.Error(), "task_manager.jira.sprint.board") || !strings.Contains(err.Error(), "permission to schedule issues") {
		t.Errorf("err = %v, want the sprint board and schedule permission hint", err)
	}
	if err := c.AddToSprint(context.Background(), 1, "PROJ-1"); err == nil || !strings.Contains(err.Error(), "permission to schedule issues") {
		t.Errorf("err = %v, want the schedule permission hint", err)
	}
}

func TestAddToSprintOffWithoutBoard(t *testing.T) {
	t.Parallel()
	srv := newAgileServer(t, agileSprint{ID: 1, Name: "S1", State: "active"})
	p := NewProvider(testConfig(srv.URL), 0, goodEnv(), testHTTPClient(t))
	note, err := p.AddToSprint(context.Background(), "PROJ-1", milestoneSprint(""))
	if note != "" || err != nil {
		t.Errorf("AddToSprint = %q, %v, want nothing", note, err)
	}
	if reqs := srv.requests(); len(reqs) != 0 {
		t.Errorf("requests = %v, want none", reqs)
	}
}

func TestAddToSprintActive(t *testing.T) {
	t.Parallel()
	srv := newAgileServer(t,
		agileSprint{ID: 1, Name: "Old", State: "closed"},
		agileSprint{ID: 2, Name: "Now", State: "active", Start: ts(2)},
		agileSprint{ID: 3, Name: "Next", State: "future"},
	)
	note, err := sprintProvider(t, srv, "created").AddToSprint(context.Background(), "PROJ-1", milestoneSprint(""))
	if note != "" || err != nil {
		t.Fatalf("AddToSprint = %q, %v", note, err)
	}
	if id, keys := srv.addedTo(t); id != 2 || len(keys) != 1 || keys[0] != "PROJ-1" {
		t.Errorf("added %v to %d, want PROJ-1 to 2", keys, id)
	}
}

func TestAddToSprintMostRecentActive(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		sprints []agileSprint
		want    int64
	}{
		{"later start wins", []agileSprint{{ID: 9, State: "active", Start: ts(2)}, {ID: 3, State: "active", Start: ts(5)}}, 3},
		{"tie goes to the higher ID", []agileSprint{{ID: 3, State: "active", Start: ts(5)}, {ID: 9, State: "active", Start: ts(5)}}, 9},
		{"missing dates go to the higher ID", []agileSprint{{ID: 9, State: "active"}, {ID: 3, State: "active"}}, 9},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := newAgileServer(t, tt.sprints...)
			if _, err := sprintProvider(t, srv, "created").AddToSprint(context.Background(), "PROJ-1", milestoneSprint("")); err != nil {
				t.Fatal(err)
			}
			if id, _ := srv.addedTo(t); id != tt.want {
				t.Errorf("added to %d, want %d", id, tt.want)
			}
		})
	}
}

func TestAddToSprintLeavesCardInOpenSprint(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"active", "future"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			srv := newAgileServer(t, agileSprint{ID: 2, Name: "Now", State: "active"})
			srv.cardIn = &agileSprint{ID: 5, Name: "Other", State: state}
			note, err := sprintProvider(t, srv, "created").AddToSprint(context.Background(), "PROJ-1", milestoneSprint(""))
			if note != "" || err != nil {
				t.Fatalf("AddToSprint = %q, %v", note, err)
			}
			srv.nothingAdded(t)
		})
	}
	t.Run("closed", func(t *testing.T) {
		t.Parallel()
		srv := newAgileServer(t, agileSprint{ID: 2, Name: "Now", State: "active"})
		srv.cardIn = &agileSprint{ID: 1, Name: "Old", State: "closed"}
		if _, err := sprintProvider(t, srv, "created").AddToSprint(context.Background(), "PROJ-1", milestoneSprint("")); err != nil {
			t.Fatal(err)
		}
		if id, _ := srv.addedTo(t); id != 2 {
			t.Errorf("added to %d, want 2", id)
		}
	})
}

func TestAddToSprintNamed(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"active", "future"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			other := map[string]string{"active": "future", "future": "active"}[state]
			srv := newAgileServer(t,
				agileSprint{ID: 1, Name: "Other", State: other},
				agileSprint{ID: 4, Name: "  Sprint 42 ", State: state},
				agileSprint{ID: 5, Name: "Sprint 42", State: "closed"},
			)
			note, err := sprintProvider(t, srv, "created").AddToSprint(context.Background(), "PROJ-1", milestoneSprint(" sPRINT 42"))
			if note != "" || err != nil {
				t.Fatalf("AddToSprint = %q, %v", note, err)
			}
			if id, _ := srv.addedTo(t); id != 4 {
				t.Errorf("added to %d, want 4", id)
			}
		})
	}
}

func TestAddToSprintNamedMissingFallsBackWithNote(t *testing.T) {
	t.Parallel()
	srv := newAgileServer(t, agileSprint{ID: 2, Name: "Now", State: "active"})
	note, err := sprintProvider(t, srv, "created").AddToSprint(context.Background(), "PROJ-1", milestoneSprint("Sprint 42"))
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf(`sprint "Sprint 42" is not an open sprint on board %d; the card was added to the active sprint instead`, agileBoard)
	if note != want {
		t.Errorf("note = %q, want %q", note, want)
	}
	if id, _ := srv.addedTo(t); id != 2 {
		t.Errorf("added to %d, want 2", id)
	}
}

func TestAddToSprintNamedAmbiguousFallsBack(t *testing.T) {
	t.Parallel()
	srv := newAgileServer(t,
		agileSprint{ID: 2, Name: "Sprint 42", State: "active"},
		agileSprint{ID: 3, Name: "sprint 42", State: "future"},
	)
	note, err := sprintProvider(t, srv, "created").AddToSprint(context.Background(), "PROJ-1", milestoneSprint("Sprint 42"))
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf(`sprint "Sprint 42" matches more than one open sprint on board %d; the card was added to the active sprint instead`, agileBoard)
	if note != want {
		t.Errorf("note = %q, want %q", note, want)
	}
	if id, _ := srv.addedTo(t); id != 2 {
		t.Errorf("added to %d, want 2", id)
	}
}

func TestAddToSprintNoActiveSprintIsError(t *testing.T) {
	t.Parallel()
	srv := newAgileServer(t, agileSprint{ID: 3, Name: "Next", State: "future"})
	p := sprintProvider(t, srv, "created")
	_, err := p.AddToSprint(context.Background(), "PROJ-1", milestoneSprint(""))
	want := fmt.Sprintf("board %d has no active sprint; the card stays in the backlog", agileBoard)
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
	_, err = p.AddToSprint(context.Background(), "PROJ-1", milestoneSprint("Sprint 42"))
	if err == nil || !strings.HasPrefix(err.Error(), fmt.Sprintf(`sprint "Sprint 42" is not an open sprint on board %d`, agileBoard)) || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("err = %v, want the fallback reason before %q", err, want)
	}
	srv.nothingAdded(t)
}

func TestAddToSprintMomentMismatchDoesNothing(t *testing.T) {
	t.Parallel()
	srv := newAgileServer(t, agileSprint{ID: 2, Name: "Now", State: "active"})
	note, err := sprintProvider(t, srv, "started").AddToSprint(context.Background(), "PROJ-1", milestoneSprint(""))
	if note != "" || err != nil {
		t.Errorf("AddToSprint = %q, %v", note, err)
	}
	if reqs := srv.requests(); len(reqs) != 0 {
		t.Errorf("requests = %v, want none", reqs)
	}
}

func TestTaskAndInitiativeCardsNeverAdded(t *testing.T) {
	t.Parallel()
	srv := newAgileServer(t, agileSprint{ID: 2, Name: "Now", State: "active"})
	for _, kind := range []domain.Kind{domain.KindTask, domain.KindInitiative} {
		r := milestoneSprint("")
		r.Kind = kind
		note, err := sprintProvider(t, srv, "created").AddToSprint(context.Background(), "PROJ-1", r)
		if note != "" || err != nil {
			t.Errorf("%s: AddToSprint = %q, %v", kind, note, err)
		}
	}
	if reqs := srv.requests(); len(reqs) != 0 {
		t.Errorf("requests = %v, want none", reqs)
	}
}
