package jira

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/config"
)

const (
	testEmail = "ada@example.com"
	testToken = "s3cr3t-token"
)

func testConfig(baseURL string) config.JiraConfig {
	return config.JiraConfig{
		BaseURL:    baseURL,
		ProjectKey: "PROJ",
		EmailEnv:   "JIRA_EMAIL",
		TokenEnv:   "JIRA_TOKEN",
		IssueTypes: config.JiraIssueTypes{Initiative: "Epic", Milestone: "Task", Task: "Sub-task"},
	}
}

func envMap(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func goodEnv() func(string) (string, bool) {
	return envMap(map[string]string{"JIRA_EMAIL": testEmail, "JIRA_TOKEN": testToken})
}

func newTestClient(t *testing.T, baseURL string, timeout time.Duration) *Client {
	t.Helper()
	c, err := NewClient(testConfig(baseURL), timeout, goodEnv(), testHTTPClient(t))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

type captured struct {
	method, path, auth, contentType, accept string
	body                                    map[string]any
}

func capture(t *testing.T, r *http.Request) captured {
	t.Helper()
	c := captured{
		method:      r.Method,
		path:        r.URL.Path,
		auth:        r.Header.Get("Authorization"),
		contentType: r.Header.Get("Content-Type"),
		accept:      r.Header.Get("Accept"),
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		t.Error(err)
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &c.body); err != nil {
			t.Errorf("request body is not JSON: %v", err)
		}
	}
	return c
}

func fieldsOf(t *testing.T, c captured) map[string]any {
	t.Helper()
	f, ok := c.body["fields"].(map[string]any)
	if !ok {
		t.Fatalf("body has no fields object: %v", c.body)
	}
	return f
}

func assertNoSecrets(t *testing.T, err error) {
	t.Helper()
	text := err.Error()
	for _, s := range []string{testToken, testEmail, base64.StdEncoding.EncodeToString([]byte(testEmail + ":" + testToken)), "Authorization", "Basic "} {
		if strings.Contains(text, s) {
			t.Errorf("error %q contains %q", text, s)
		}
	}
}

func TestNewClientRequiresEnv(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"missing token", map[string]string{"JIRA_EMAIL": testEmail}, "environment variable JIRA_TOKEN (task_manager.jira.token_env) is not set"},
		{"blank email", map[string]string{"JIRA_EMAIL": "  ", "JIRA_TOKEN": testToken}, "environment variable JIRA_EMAIL (task_manager.jira.email_env) is not set"},
		{"blank token", map[string]string{"JIRA_EMAIL": testEmail, "JIRA_TOKEN": ""}, "environment variable JIRA_TOKEN (task_manager.jira.token_env) is not set"},
	}
	for _, tt := range tests {
		c, err := NewClient(testConfig("https://example.atlassian.net"), time.Second, envMap(tt.env), testHTTPClient(t))
		if err == nil || err.Error() != tt.want {
			t.Errorf("%s: err = %v, want %q", tt.name, err, tt.want)
		}
		if c != nil {
			t.Errorf("%s: client = %v, want nil", tt.name, c)
		}
	}
}

func TestCreateIssueSendsFields(t *testing.T) {
	t.Parallel()
	var got []captured
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, capture(t, r))
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":"10001","key":"PROJ-7","self":"x"}`)
	}))
	defer srv.Close()
	c := newTestClient(t, srv.URL, 5*time.Second)
	desc := json.RawMessage(`{"type":"doc","version":1,"content":[]}`)

	key, err := c.CreateIssue(context.Background(), IssueFields{
		Project: "PROJ", IssueType: "Task", Summary: "A milestone", Description: desc,
		Labels: []string{"ralph", "team"}, ParentKey: "PROJ-1",
	})
	if err != nil || key != "PROJ-7" {
		t.Fatalf("key, err = %q, %v", key, err)
	}
	key, err = c.CreateIssue(context.Background(), IssueFields{Project: "PROJ", IssueType: "Epic", Summary: "An initiative"})
	if err != nil || key != "PROJ-7" {
		t.Fatalf("key, err = %q, %v", key, err)
	}
	if len(got) != 2 {
		t.Fatalf("requests = %d, want 2", len(got))
	}

	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(testEmail+":"+testToken))
	for _, r := range got {
		if r.method != http.MethodPost || r.path != "/rest/api/3/issue" {
			t.Errorf("request = %s %s", r.method, r.path)
		}
		if r.auth != wantAuth {
			t.Errorf("Authorization = %q, want %q", r.auth, wantAuth)
		}
		if r.contentType != "application/json" || r.accept != "application/json" {
			t.Errorf("Content-Type = %q, Accept = %q", r.contentType, r.accept)
		}
	}

	f := fieldsOf(t, got[0])
	if f["project"].(map[string]any)["key"] != "PROJ" || f["issuetype"].(map[string]any)["name"] != "Task" || f["summary"] != "A milestone" {
		t.Errorf("fields = %v", f)
	}
	if f["parent"].(map[string]any)["key"] != "PROJ-1" {
		t.Errorf("parent = %v", f["parent"])
	}
	if labels, _ := f["labels"].([]any); len(labels) != 2 || labels[0] != "ralph" || labels[1] != "team" {
		t.Errorf("labels = %v", f["labels"])
	}
	if d, _ := f["description"].(map[string]any); d["type"] != "doc" {
		t.Errorf("description = %v", f["description"])
	}

	f = fieldsOf(t, got[1])
	if f["issuetype"].(map[string]any)["name"] != "Epic" || f["summary"] != "An initiative" {
		t.Errorf("fields = %v", f)
	}
	if _, ok := f["parent"]; ok {
		t.Errorf("initiative has a parent: %v", f["parent"])
	}
}

func TestCreateIssueOmitsEmptyOptionalFields(t *testing.T) {
	t.Parallel()
	var got captured
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = capture(t, r)
		_, _ = io.WriteString(w, `{"key":"PROJ-2"}`)
	}))
	defer srv.Close()
	c := newTestClient(t, srv.URL, 5*time.Second)

	for _, desc := range []json.RawMessage{nil, json.RawMessage(" \n")} {
		if _, err := c.CreateIssue(context.Background(), IssueFields{Project: "PROJ", IssueType: "Task", Summary: "S", Description: desc, Labels: []string{}}); err != nil {
			t.Fatal(err)
		}
		f := fieldsOf(t, got)
		for _, k := range []string{"description", "labels", "parent"} {
			if _, ok := f[k]; ok {
				t.Errorf("fields has %q: %v", k, f)
			}
		}
	}
}

func TestCreateIssueRejectsResponseWithoutKey(t *testing.T) {
	t.Parallel()
	for _, body := range []string{`{}`, `not json`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, body)
		}))
		_, err := newTestClient(t, srv.URL, 5*time.Second).CreateIssue(context.Background(), IssueFields{Summary: "S"})
		srv.Close()
		if err == nil {
			t.Errorf("%q: want an error", body)
		}
	}
}

func TestUpdateIssueSendsSummaryAndDescriptionOnly(t *testing.T) {
	t.Parallel()
	var got captured
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = capture(t, r)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	c := newTestClient(t, srv.URL, 5*time.Second)

	err := c.UpdateIssue(context.Background(), "PROJ-9", IssueFields{
		Project: "PROJ", IssueType: "Task", Summary: "New title", Description: json.RawMessage(`{"type":"doc","version":1,"content":[]}`),
		Labels: []string{"x"}, ParentKey: "PROJ-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.method != http.MethodPut || got.path != "/rest/api/3/issue/PROJ-9" {
		t.Errorf("request = %s %s", got.method, got.path)
	}
	if len(got.body) != 1 {
		t.Errorf("body keys = %v, want only fields", got.body)
	}
	f := fieldsOf(t, got)
	if len(f) != 2 || f["summary"] != "New title" {
		t.Errorf("fields = %v, want summary and description only", f)
	}
	if d, _ := f["description"].(map[string]any); d["type"] != "doc" {
		t.Errorf("description = %v", f["description"])
	}

	if err := c.UpdateIssue(context.Background(), "PROJ-9", IssueFields{Summary: "No description"}); err != nil {
		t.Fatal(err)
	}
	f = fieldsOf(t, got)
	if v, ok := f["description"]; !ok || v != nil {
		t.Errorf("description = %v (present %v), want an explicit null", v, ok)
	}
}

func TestBaseURLTrailingSlash(t *testing.T) {
	t.Parallel()
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_, _ = io.WriteString(w, `{"key":"PROJ-1"}`)
	}))
	defer srv.Close()
	c := newTestClient(t, srv.URL+"//", 5*time.Second)
	if _, err := c.CreateIssue(context.Background(), IssueFields{Summary: "S"}); err != nil {
		t.Fatal(err)
	}
	if path != "/rest/api/3/issue" {
		t.Errorf("path = %q", path)
	}
}

type errorCase struct {
	name       string
	status     int
	retryAfter string
	body       string
	wantText   string
	wantMsgs   []string
}

func errorCases() []errorCase {
	long := strings.Repeat("é", 150)
	return []errorCase{
		{"parent", 400, "", `{"errorMessages":[],"errors":{"parent":"Given parent work item does not belong to appropriate hierarchy."}}`,
			"jira: POST /rest/api/3/issue: 400 Bad Request: parent: Given parent work item does not belong to appropriate hierarchy.; check that each configured issue type sits exactly one hierarchy level below its parent's type (task_manager.jira.issue_types)",
			[]string{"parent: Given parent work item does not belong to appropriate hierarchy."}},
		{"issuetype", 400, "", `{"errorMessages":[],"errors":{"issuetype":"The issue type selected is invalid."}}`,
			"jira: POST /rest/api/3/issue: 400 Bad Request: issuetype: The issue type selected is invalid.; check task_manager.jira.issue_types against the project's issue types",
			[]string{"issuetype: The issue type selected is invalid."}},
		{"unauthorized", 401, "", ``,
			"jira: POST /rest/api/3/issue: 401 Unauthorized; check the email and API token, and that the token's user can create issues in the project", nil},
		{"forbidden", 403, "", `{"errorMessages":["You do not have permission to create issues in this project."],"errors":{}}`,
			"jira: POST /rest/api/3/issue: 403 Forbidden: You do not have permission to create issues in this project.; check the email and API token, and that the token's user can create issues in the project",
			[]string{"You do not have permission to create issues in this project."}},
		{"not found", 404, "", `{"errorMessages":["No project could be found with key 'NOPE'."],"errors":{}}`,
			"jira: POST /rest/api/3/issue: 404 Not Found: No project could be found with key 'NOPE'.; check task_manager.jira.base_url and project_key",
			[]string{"No project could be found with key 'NOPE'."}},
		{"rate limited with retry-after", 429, "30", ``,
			"jira: POST /rest/api/3/issue: 429 Too Many Requests; rate limited, Retry-After: 30", nil},
		{"rate limited", 429, "", ``,
			"jira: POST /rest/api/3/issue: 429 Too Many Requests; rate limited", nil},
		{"plain text", 500, "", "  x" + long + " tail",
			"jira: POST /rest/api/3/issue: 500 Internal Server Error: x" + strings.Repeat("é", 99) + "…",
			[]string{"x" + strings.Repeat("é", 99) + "…"}},
		{"messages and sorted field errors", 400, "", `{"errorMessages":["Bad request."],"errors":{"summary":"is required","labels":"is bad"}}`,
			"jira: POST /rest/api/3/issue: 400 Bad Request: Bad request.; labels: is bad; summary: is required; check task_manager.jira.issue_types against the project's issue types",
			[]string{"Bad request.", "labels: is bad", "summary: is required"}},
	}
}

func TestAPIErrorMapping(t *testing.T) {
	t.Parallel()
	for _, tt := range errorCases() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if tt.retryAfter != "" {
				w.Header().Set("Retry-After", tt.retryAfter)
			}
			w.WriteHeader(tt.status)
			_, _ = io.WriteString(w, tt.body)
		}))
		_, err := newTestClient(t, srv.URL, 5*time.Second).CreateIssue(context.Background(), IssueFields{Summary: "S"})
		srv.Close()
		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			t.Errorf("%s: err = %v, want an *APIError", tt.name, err)
			continue
		}
		if err.Error() != tt.wantText {
			t.Errorf("%s: text = %q\nwant %q", tt.name, err.Error(), tt.wantText)
		}
		if apiErr.Status != tt.status || apiErr.RetryAfter != tt.retryAfter {
			t.Errorf("%s: status = %d, retry-after = %q", tt.name, apiErr.Status, apiErr.RetryAfter)
		}
		if strings.Join(apiErr.Messages, "|") != strings.Join(tt.wantMsgs, "|") {
			t.Errorf("%s: messages = %q, want %q", tt.name, apiErr.Messages, tt.wantMsgs)
		}
	}
}

func TestNoRetry(t *testing.T) {
	t.Parallel()
	for _, status := range []int{500, 429} {
		var n atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n.Add(1)
			w.WriteHeader(status)
		}))
		_, err := newTestClient(t, srv.URL, 5*time.Second).CreateIssue(context.Background(), IssueFields{Summary: "S"})
		srv.Close()
		if err == nil {
			t.Errorf("%d: want an error", status)
		}
		if got := n.Load(); got != 1 {
			t.Errorf("%d: server reached %d times, want 1", status, got)
		}
	}
}

func TestErrorsNeverContainSecrets(t *testing.T) {
	t.Parallel()
	for _, tt := range errorCases() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tt.status)
			_, _ = io.WriteString(w, tt.body)
		}))
		_, err := newTestClient(t, srv.URL, 5*time.Second).CreateIssue(context.Background(), IssueFields{Summary: "S"})
		srv.Close()
		if err == nil {
			t.Errorf("%s: want an error", tt.name)
			continue
		}
		assertNoSecrets(t, err)
	}
}

func TestTimeout(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	err := newTestClient(t, srv.URL, 50*time.Millisecond).UpdateIssue(context.Background(), "PROJ-1", IssueFields{Summary: "S"})
	if err == nil || !strings.Contains(err.Error(), "jira: PUT /rest/api/3/issue/PROJ-1") {
		t.Fatalf("err = %v, want one naming the request", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want a deadline error", err)
	}
	assertNoSecrets(t, err)
}

// testHTTPClient gives a test its own transport so that httptest.Server.Close
// in a parallel test cannot close this test's idle connections via
// http.DefaultTransport.
func testHTTPClient(t *testing.T) *http.Client {
	t.Helper()
	tr := &http.Transport{}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr}
}
