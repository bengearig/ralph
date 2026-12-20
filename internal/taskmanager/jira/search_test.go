package jira

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/taskmanager"
)

type searchServer struct {
	*httptest.Server
	mu     sync.Mutex
	bodies []map[string]any
}

func newSearchServer(t *testing.T, respond func(n int, body map[string]any) string) *searchServer {
	t.Helper()
	s := &searchServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode search body: %v", err)
		}
		if r.Method != http.MethodPost || r.URL.Path != "/rest/api/3/search/jql" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		s.mu.Lock()
		s.bodies = append(s.bodies, body)
		n := len(s.bodies)
		s.mu.Unlock()
		_, _ = w.Write([]byte(respond(n, body)))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *searchServer) requestBodies() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.bodies...)
}

func emptyPage(int, map[string]any) string { return `{"issues":[]}` }

func TestSearchQuery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		labels []string
		after  time.Time
		want   string
	}{
		{"no date", []string{"a", "b"}, time.Time{},
			`project = "PROJ" AND statusCategory != Done AND labels = "a" AND labels = "b" ORDER BY created ASC`},
		{"date only", []string{"a"}, time.Date(2026, 3, 9, 17, 45, 0, 0, time.UTC),
			`project = "PROJ" AND statusCategory != Done AND labels = "a" AND created >= "2026-03-09" ORDER BY created ASC`},
		{"quoting", []string{`say "hi"`, `back\slash`}, time.Time{},
			`project = "PROJ" AND statusCategory != Done AND labels = "say \"hi\"" AND labels = "back\\slash" ORDER BY created ASC`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := newSearchServer(t, emptyPage)
			if _, err := newTestClient(t, srv.URL, 0).SearchOpenCards(t.Context(), "PROJ", tc.labels, tc.after); err != nil {
				t.Fatal(err)
			}
			bodies := srv.requestBodies()
			if len(bodies) != 1 {
				t.Fatalf("%d requests, want 1", len(bodies))
			}
			b := bodies[0]
			if b["jql"] != tc.want {
				t.Errorf("jql = %v\nwant  %s", b["jql"], tc.want)
			}
			if b["maxResults"] != float64(100) {
				t.Errorf("maxResults = %v, want 100", b["maxResults"])
			}
			fields, _ := b["fields"].([]any)
			got := map[string]bool{}
			for _, f := range fields {
				got[f.(string)] = true
			}
			for _, f := range []string{"key", "summary", "status", "created"} {
				if !got[f] {
					t.Errorf("fields = %v, missing %s", fields, f)
				}
			}
		})
	}
}

func TestSearchFollowsPages(t *testing.T) {
	t.Parallel()
	srv := newSearchServer(t, func(n int, body map[string]any) string {
		token, _ := body["nextPageToken"].(string)
		want := map[int]string{1: "", 2: "t2", 3: "t3"}[n]
		if token != want {
			t.Errorf("request %d token = %q, want %q", n, token, want)
		}
		next := map[int]string{1: "t2", 2: "t3", 3: ""}[n]
		return `{"issues":[{"key":"PROJ-` + strconv.Itoa(n) + `","fields":{"summary":"S` + strconv.Itoa(n) + `","status":{"name":"To Do"}}}],"nextPageToken":"` + next + `"}`
	})
	got, err := newTestClient(t, srv.URL, 0).SearchOpenCards(t.Context(), "PROJ", []string{"a"}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Key != "PROJ-1" || got[1].Key != "PROJ-2" || got[2].Key != "PROJ-3" {
		t.Fatalf("found = %+v", got)
	}
	if got[1].Summary != "S2" || got[1].Status != "To Do" {
		t.Errorf("second = %+v", got[1])
	}
	if n := len(srv.requestBodies()); n != 3 {
		t.Errorf("%d requests, want 3", n)
	}
}

func TestSearchPageCapIsAnError(t *testing.T) {
	t.Parallel()
	srv := newSearchServer(t, func(n int, _ map[string]any) string {
		return `{"issues":[],"nextPageToken":"t` + strconv.Itoa(n) + `"}`
	})
	_, err := newTestClient(t, srv.URL, 0).SearchOpenCards(t.Context(), "PROJ", []string{"a"}, time.Time{})
	if err == nil || !strings.Contains(err.Error(), "more than "+strconv.Itoa(maxSearchPages)+" result pages") {
		t.Fatalf("err = %v, want it to name the page cap", err)
	}
	if n := len(srv.requestBodies()); n != maxSearchPages {
		t.Errorf("%d requests, want %d", n, maxSearchPages)
	}
}

func TestSearchParsesCreated(t *testing.T) {
	t.Parallel()
	srv := newSearchServer(t, func(int, map[string]any) string {
		return `{"issues":[
			{"key":"PROJ-1","fields":{"summary":"ok","status":{"name":"To Do"},"created":"2026-03-09T17:45:12.345+0100"}},
			{"key":"PROJ-2","fields":{"summary":"bad","status":{"name":"To Do"},"created":"yesterday"}},
			{"key":"PROJ-3","fields":{"summary":"none","status":{"name":"To Do"}}}]}`
	})
	got, err := newTestClient(t, srv.URL, 0).SearchOpenCards(t.Context(), "PROJ", []string{"a"}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("found = %+v", got)
	}
	want := time.Date(2026, 3, 9, 16, 45, 12, 345_000_000, time.UTC)
	if !got[0].Created.Equal(want) {
		t.Errorf("created = %v, want %v", got[0].Created, want)
	}
	if !got[1].Created.IsZero() || !got[2].Created.IsZero() {
		t.Errorf("unparseable created = %v, %v, want zero", got[1].Created, got[2].Created)
	}
}

func TestFindOpenCardsRefusesWithoutLabels(t *testing.T) {
	t.Parallel()
	srv := newSearchServer(t, emptyPage)
	cfg := testConfig(srv.URL)
	cfg.Labels = []string{" "}
	_, err := NewProvider(cfg, 0, goodEnv(), testHTTPClient(t)).FindOpenCards(t.Context(), taskmanager.CardSearch{})
	want := "task_manager.jira.labels must name at least one label: without labels the search would match every open card in the project"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if n := len(srv.requestBodies()); n != 0 {
		t.Errorf("%d requests sent", n)
	}
}

func TestFindOpenCardsBuildsURLs(t *testing.T) {
	t.Parallel()
	srv := newSearchServer(t, func(int, map[string]any) string {
		return `{"issues":[{"key":"PROJ-7","fields":{"summary":"Seven","status":{"name":"In Progress"},"created":"2026-03-09T17:45:12.345+0000"}}]}`
	})
	cfg := testConfig(srv.URL + "/")
	cfg.Labels = []string{"ralph"}
	got, err := NewProvider(cfg, 0, goodEnv(), testHTTPClient(t)).FindOpenCards(t.Context(), taskmanager.CardSearch{})
	if err != nil {
		t.Fatal(err)
	}
	want := taskmanager.CardCandidate{
		Key: "PROJ-7", URL: srv.URL + "/browse/PROJ-7", Summary: "Seven", Status: "In Progress",
		Created: time.Date(2026, 3, 9, 17, 45, 12, 345_000_000, time.UTC),
	}
	if len(got) != 1 || got[0].Key != want.Key || got[0].URL != want.URL || got[0].Summary != want.Summary ||
		got[0].Status != want.Status || !got[0].Created.Equal(want.Created) {
		t.Fatalf("got = %+v, want %+v", got, want)
	}
}
