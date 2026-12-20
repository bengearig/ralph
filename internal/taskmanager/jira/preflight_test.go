package jira

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func projectServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/rest/api/3/project/PROJ" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"errorMessages":["No project could be found."]}`))
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

const standardProject = `{"issueTypes":[
	{"name":"Epic","hierarchyLevel":1},
	{"name":"Task","hierarchyLevel":0},
	{"name":"Sub-task","hierarchyLevel":-1}]}`

func preflight(t *testing.T, body string) error {
	t.Helper()
	srv := projectServer(t, body)
	return NewProvider(testConfig(srv.URL), 0, goodEnv(), testHTTPClient(t)).Preflight(context.Background())
}

func requireContains(t *testing.T, err error, want ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("Preflight succeeded, want an error containing %q", want)
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("error %q does not contain %q", err, w)
		}
	}
}

func TestProjectIssueTypesParsesLevels(t *testing.T) {
	t.Parallel()
	srv := projectServer(t, `{"issueTypes":[{"name":"Epic","hierarchyLevel":1},{"name":"Task","hierarchyLevel":0},{"name":"Bug"}]}`)
	got, err := newTestClient(t, srv.URL, 0).ProjectIssueTypes(context.Background(), "PROJ")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d issue types, want 3", len(got))
	}
	for i, want := range []struct {
		name  string
		level int
	}{{"Epic", 1}, {"Task", 0}} {
		if got[i].Name != want.name || got[i].Level == nil || *got[i].Level != want.level {
			t.Errorf("issue type %d = %+v, want %s at level %d", i, got[i], want.name, want.level)
		}
	}
	if got[2].Name != "Bug" || got[2].Level != nil {
		t.Errorf("issue type without a level = %+v, want Bug with a nil Level", got[2])
	}
}

func TestPreflightPassesForStandardProject(t *testing.T) {
	t.Parallel()
	if err := preflight(t, standardProject); err != nil {
		t.Fatal(err)
	}
}

func TestPreflightMissingTypeNamesSettingAndAvailable(t *testing.T) {
	t.Parallel()
	err := preflight(t, `{"issueTypes":[{"name":"Epic","hierarchyLevel":1},{"name":"Story","hierarchyLevel":0}]}`)
	requireContains(t, err, "issue_types.task", `"Sub-task"`, "Epic, Story")
}

func TestPreflightMatchesTypeNamesExactly(t *testing.T) {
	t.Parallel()
	err := preflight(t, strings.Replace(standardProject, `"Epic"`, `"epic"`, 1))
	requireContains(t, err, "issue_types.initiative", `"Epic"`)
}

func TestPreflightWrongLevelNamesBothTypes(t *testing.T) {
	t.Parallel()
	err := preflight(t, `{"issueTypes":[
		{"name":"Epic","hierarchyLevel":2},
		{"name":"Story","hierarchyLevel":1},
		{"name":"Task","hierarchyLevel":0},
		{"name":"Sub-task","hierarchyLevel":-1}]}`)
	requireContains(t, err,
		"issue_types.initiative", `"Epic"`, "level 2",
		"issue_types.milestone", `"Task"`, "level 0",
		"level 1", "Story", "adjust")
}

func TestPreflightReportsAllProblems(t *testing.T) {
	t.Parallel()
	err := preflight(t, `{"issueTypes":[
		{"name":"Epic","hierarchyLevel":2},
		{"name":"Task","hierarchyLevel":0}]}`)
	requireContains(t, err, "issue_types.task", `"Sub-task"`, "issue_types.initiative", "issue_types.milestone", "level 2")
}

func TestPreflightSkipsPairWithoutLevels(t *testing.T) {
	t.Parallel()
	err := preflight(t, `{"issueTypes":[{"name":"Epic","hierarchyLevel":5},{"name":"Task"},{"name":"Sub-task","hierarchyLevel":-1}]}`)
	if err != nil {
		t.Fatal(err)
	}
}

func TestPreflightRequestFailureIsReturned(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	err := NewProvider(testConfig(srv.URL), 0, goodEnv(), testHTTPClient(t)).Preflight(context.Background())
	requireContains(t, err, "404", "base_url", "project_key")
}
