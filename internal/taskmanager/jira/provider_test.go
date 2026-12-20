package jira

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/taskmanager/jira/adf"
)

type jiraServer struct {
	*httptest.Server
	mu   sync.Mutex
	reqs []captured
	n    atomic.Int32
}

func newJiraServer(t *testing.T) *jiraServer {
	t.Helper()
	s := &jiraServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := capture(t, r)
		s.mu.Lock()
		s.reqs = append(s.reqs, c)
		s.mu.Unlock()
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"key":"PROJ-` + strconv.Itoa(int(s.n.Add(1))) + `"}`))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *jiraServer) requests() []captured {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]captured(nil), s.reqs...)
}

func (s *jiraServer) only(t *testing.T) captured {
	t.Helper()
	r := s.requests()
	if len(r) != 1 {
		t.Fatalf("server saw %d requests, want 1", len(r))
	}
	return r[0]
}

func adfText(n any) string {
	m, _ := n.(map[string]any)
	var b strings.Builder
	if s, ok := m["text"].(string); ok {
		b.WriteString(s)
	}
	if c, ok := m["content"].([]any); ok {
		for _, x := range c {
			b.WriteString(adfText(x))
			b.WriteString("\n")
		}
	}
	return b.String()
}

func descriptionText(t *testing.T, c captured) string {
	t.Helper()
	d := fieldsOf(t, c)["description"]
	if d == nil {
		t.Fatal("no description")
	}
	return adfText(d)
}

func req(kind domain.Kind, parent string) taskmanager.CardRequest {
	return taskmanager.CardRequest{Kind: kind, ID: "T-3", Title: "Title", Description: "Body", ParentKey: parent}
}

func TestCreateMapsEachKind(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		kind       domain.Kind
		parent     string
		issueType  string
		wantParent bool
	}{
		{domain.KindInitiative, "", "Epic", false},
		{domain.KindMilestone, "PROJ-9", "Task", true},
		{domain.KindTask, "PROJ-8", "Sub-task", true},
	} {
		t.Run(string(tt.kind), func(t *testing.T) {
			t.Parallel()
			srv := newJiraServer(t)
			cfg := testConfig(srv.URL + "/")
			cfg.Labels = []string{" ralph ", "ralph", "x"}
			p := NewProvider(cfg, 0, goodEnv(), testHTTPClient(t))
			card, err := p.Create(context.Background(), req(tt.kind, tt.parent))
			if err != nil {
				t.Fatal(err)
			}
			if want := srv.URL + "/browse/" + card.Key; card.URL != want || card.Key == "" {
				t.Errorf("card = %+v, want URL %s", card, want)
			}
			f := fieldsOf(t, srv.only(t))
			if got := f["issuetype"].(map[string]any)["name"]; got != tt.issueType {
				t.Errorf("issue type = %v, want %s", got, tt.issueType)
			}
			if f["summary"] != "T-3: Title" {
				t.Errorf("summary = %v", f["summary"])
			}
			if f["project"].(map[string]any)["key"] != "PROJ" {
				t.Errorf("project = %v", f["project"])
			}
			labels, _ := json.Marshal(f["labels"])
			if string(labels) != `["ralph","x"]` {
				t.Errorf("labels = %s", labels)
			}
			parent, has := f["parent"].(map[string]any)
			if has != tt.wantParent || (has && parent["key"] != tt.parent) {
				t.Errorf("parent = %v", f["parent"])
			}
		})
	}
}

func TestCreateWithoutParentKeyFailsWithoutRequest(t *testing.T) {
	t.Parallel()
	for _, kind := range []domain.Kind{domain.KindMilestone, domain.KindTask} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			srv := newJiraServer(t)
			p := NewProvider(testConfig(srv.URL), 0, goodEnv(), testHTTPClient(t))
			_, err := p.Create(context.Background(), req(kind, ""))
			if err == nil || err.Error() != "jira: T-3 needs its parent card; create the parent first" {
				t.Fatalf("err = %v", err)
			}
			if n := len(srv.requests()); n != 0 {
				t.Errorf("server saw %d requests", n)
			}
		})
	}
}

func TestSummaryTruncation(t *testing.T) {
	t.Parallel()
	srv := newJiraServer(t)
	p := NewProvider(testConfig(srv.URL), 0, goodEnv(), testHTTPClient(t))
	r := req(domain.KindInitiative, "")
	r.Title = strings.Repeat("é世", 150)
	if _, err := p.Create(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	s := fieldsOf(t, srv.only(t))["summary"].(string)
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) != 255 || !strings.HasSuffix(s, "…") {
		t.Errorf("summary has %d runes, valid=%v, ends %q", utf8.RuneCountInString(s), utf8.ValidString(s), s[len(s)-3:])
	}
	if !strings.HasPrefix(s, "T-3: é世") {
		t.Errorf("summary = %q", s)
	}
}

func TestDescriptionTruncationAndFooter(t *testing.T) {
	t.Parallel()
	const footer = "Managed by ralph (T-3). The summary and description are overwritten when ralph pushes changes; edit them in ralph."
	run := func(t *testing.T, desc string) captured {
		t.Helper()
		srv := newJiraServer(t)
		p := NewProvider(testConfig(srv.URL), 0, goodEnv(), testHTTPClient(t))
		r := req(domain.KindInitiative, "")
		r.Description = desc
		if _, err := p.Create(context.Background(), r); err != nil {
			t.Fatal(err)
		}
		return srv.only(t)
	}
	t.Run("long", func(t *testing.T) {
		t.Parallel()
		text := descriptionText(t, run(t, strings.Repeat("世", 30001)))
		if !strings.Contains(text, strings.Repeat("世", 30000)) {
			t.Error("first 30000 runes missing")
		}
		if strings.Contains(text, strings.Repeat("世", 30001)) {
			t.Error("description not cut")
		}
		if !strings.Contains(text, "(truncated, see ralph)") || !strings.Contains(text, footer) {
			t.Errorf("note or footer missing")
		}
	})
	t.Run("short", func(t *testing.T) {
		t.Parallel()
		text := descriptionText(t, run(t, "Body"))
		if !strings.Contains(text, "Body") || !strings.Contains(text, footer) || strings.Contains(text, "truncated") {
			t.Errorf("text = %q", text)
		}
	})
	t.Run("empty", func(t *testing.T) {
		t.Parallel()
		got := run(t, "")
		want, _ := json.Marshal(adf.FromMarkdown("---\n\n" + footer).JSON())
		have, _ := json.Marshal(fieldsOf(t, got)["description"])
		var a, b any
		_ = json.Unmarshal(want, &a)
		_ = json.Unmarshal(have, &b)
		wa, _ := json.Marshal(a)
		wb, _ := json.Marshal(b)
		if string(wa) != string(wb) {
			t.Errorf("description = %s, want %s", wb, wa)
		}
		if !strings.Contains(descriptionText(t, got), footer) {
			t.Error("footer missing")
		}
	})
}

func TestUpdateSendsSummaryAndDescription(t *testing.T) {
	t.Parallel()
	srv := newJiraServer(t)
	p := NewProvider(testConfig(srv.URL), 0, goodEnv(), testHTTPClient(t))
	if err := p.Update(context.Background(), "PROJ-7", req(domain.KindTask, "PROJ-1")); err != nil {
		t.Fatal(err)
	}
	c := srv.only(t)
	if c.method != http.MethodPut || c.path != "/rest/api/3/issue/PROJ-7" {
		t.Errorf("request = %s %s", c.method, c.path)
	}
	f := fieldsOf(t, c)
	if f["summary"] != "T-3: Title" || !strings.Contains(descriptionText(t, c), "Body") {
		t.Errorf("fields = %v", f)
	}
}

func TestValidateReportsAllProblems(t *testing.T) {
	t.Parallel()
	t.Run("bad", func(t *testing.T) {
		t.Parallel()
		cfg := config.JiraConfig{BaseURL: "ftp://x", Labels: []string{"has space"}, EmailEnv: "JIRA_EMAIL", TokenEnv: "JIRA_TOKEN"}
		err := NewProvider(cfg, 0, envMap(map[string]string{"JIRA_EMAIL": "a@b"}), testHTTPClient(t)).Validate()
		if err == nil {
			t.Fatal("no error")
		}
		for _, want := range []string{"base_url", "project_key", "issue_types.initiative", "issue_types.milestone", "issue_types.task", "labels", "environment variable JIRA_TOKEN (task_manager.jira.token_env) is not set"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error lacks %q: %v", want, err)
			}
		}
		if strings.Contains(err.Error(), "JIRA_EMAIL") {
			t.Errorf("email variable reported: %v", err)
		}
	})
	t.Run("good", func(t *testing.T) {
		t.Parallel()
		srv := newJiraServer(t)
		if err := NewProvider(testConfig(srv.URL), 0, goodEnv(), testHTTPClient(t)).Validate(); err != nil {
			t.Fatal(err)
		}
		if n := len(srv.requests()); n != 0 {
			t.Errorf("server saw %d requests", n)
		}
	})
}

func TestRegisteredAsJira(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{TaskManager: config.TaskManagerConfig{Provider: config.TaskManagerJira, Jira: testConfig("https://example.atlassian.net")}}
	p, err := taskmanager.New(cfg, goodEnv())
	if err != nil {
		t.Fatal(err)
	}
	jp, ok := p.(*Provider)
	if !ok || p.Name() != "jira" {
		t.Fatalf("provider = %T %q", p, p.Name())
	}
	if err := jp.Validate(); err != nil {
		t.Errorf("env lookup not passed through: %v", err)
	}
}

func TestClientBuildFailureIsRetried(t *testing.T) {
	t.Parallel()
	srv := newJiraServer(t)
	var mu sync.Mutex
	env := map[string]string{"JIRA_EMAIL": testEmail}
	lookup := func(k string) (string, bool) {
		mu.Lock()
		defer mu.Unlock()
		v, ok := env[k]
		return v, ok
	}
	p := NewProvider(testConfig(srv.URL), 0, lookup, testHTTPClient(t))
	r := req(domain.KindInitiative, "")
	if _, err := p.Create(context.Background(), r); err == nil || !strings.Contains(err.Error(), "environment variable JIRA_TOKEN (task_manager.jira.token_env) is not set") {
		t.Fatalf("err = %v", err)
	}
	mu.Lock()
	env["JIRA_TOKEN"] = testToken
	mu.Unlock()
	if _, err := p.Create(context.Background(), r); err != nil {
		t.Fatal(err)
	}
}

func updateParent(t *testing.T, kind domain.Kind, parent, previous string) (map[string]any, bool) {
	t.Helper()
	srv := newJiraServer(t)
	p := NewProvider(testConfig(srv.URL), 0, goodEnv(), testHTTPClient(t))
	r := req(kind, parent)
	r.PreviousParentKey = previous
	if err := p.Update(context.Background(), "PROJ-7", r); err != nil {
		t.Fatal(err)
	}
	f := fieldsOf(t, srv.only(t))
	v, ok := f["parent"]
	m, _ := v.(map[string]any)
	if ok && v != nil && m == nil {
		t.Fatalf("parent = %v", v)
	}
	return m, ok
}

func TestUpdateSetsParent(t *testing.T) {
	t.Parallel()
	m, ok := updateParent(t, domain.KindInitiative, "PROJ-2", "PROJ-1")
	if !ok || m["key"] != "PROJ-2" {
		t.Errorf("parent = %v (present %v), want key PROJ-2", m, ok)
	}
	m, ok = updateParent(t, domain.KindInitiative, "PROJ-2", "")
	if !ok || m["key"] != "PROJ-2" {
		t.Errorf("first parent = %v (present %v), want key PROJ-2", m, ok)
	}
}

func TestUpdateClearsParent(t *testing.T) {
	t.Parallel()
	m, ok := updateParent(t, domain.KindInitiative, "", "PROJ-1")
	if !ok || m != nil {
		t.Errorf("parent = %v (present %v), want an explicit null", m, ok)
	}
}

func TestUpdateWithoutParentChangeSendsNoParent(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		kind             domain.Kind
		parent, previous string
	}{
		"initiative unchanged": {domain.KindInitiative, "PROJ-1", "PROJ-1"},
		"initiative none":      {domain.KindInitiative, "", ""},
		"task":                 {domain.KindTask, "PROJ-1", "PROJ-1"},
		"task new parent":      {domain.KindTask, "PROJ-2", "PROJ-1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if m, ok := updateParent(t, tt.kind, tt.parent, tt.previous); ok {
				t.Errorf("parent = %v, want none", m)
			}
		})
	}
}

func storeReq(kind domain.Kind, parent string) taskmanager.CardRequest {
	r := req(kind, parent)
	r.StoreID = "ab"
	return r
}

func TestSummaryHasStorePrefixWithinLimit(t *testing.T) {
	t.Parallel()
	srv := newJiraServer(t)
	p := NewProvider(testConfig(srv.URL), 0, goodEnv(), testHTTPClient(t))
	if _, err := p.Create(context.Background(), storeReq(domain.KindInitiative, "")); err != nil {
		t.Fatal(err)
	}
	r := storeReq(domain.KindInitiative, "")
	r.Title = strings.Repeat("é世", 150)
	if _, err := p.Create(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	reqs := srv.requests()
	if len(reqs) != 2 {
		t.Fatalf("server saw %d requests, want 2", len(reqs))
	}
	if got := fieldsOf(t, reqs[0])["summary"]; got != "[ab] T-3: Title" {
		t.Errorf("summary = %v", got)
	}
	s := fieldsOf(t, reqs[1])["summary"].(string)
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) != 255 || !strings.HasSuffix(s, "…") || !strings.HasPrefix(s, "[ab] T-3: é世") {
		t.Errorf("summary has %d runes, valid=%v: %q", utf8.RuneCountInString(s), utf8.ValidString(s), s)
	}
}

func TestCreateSendsStoreLabelWithConfiguredLabels(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		configured []string
		want       string
	}{
		"added":       {[]string{"ralph", "x"}, `["ralph","x","ralph-store-ab"]`},
		"no repeat":   {[]string{"ralph-store-ab", "ralph"}, `["ralph-store-ab","ralph"]`},
		"no labels":   {nil, `["ralph-store-ab"]`},
		"unstamped":   {[]string{"ralph"}, `["ralph"]`},
		"store label": {[]string{"ralph-store-ab", "ralph-store-ab"}, `["ralph-store-ab"]`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := newJiraServer(t)
			cfg := testConfig(srv.URL)
			cfg.Labels = tt.configured
			p := NewProvider(cfg, 0, goodEnv(), testHTTPClient(t))
			r := storeReq(domain.KindInitiative, "")
			if name == "unstamped" {
				r.StoreID = ""
			}
			if _, err := p.Create(context.Background(), r); err != nil {
				t.Fatal(err)
			}
			labels, _ := json.Marshal(fieldsOf(t, srv.only(t))["labels"])
			if string(labels) != tt.want {
				t.Errorf("labels = %s, want %s", labels, tt.want)
			}
		})
	}
}

func TestUpdateAddsStoreLabelOnly(t *testing.T) {
	t.Parallel()
	srv := newJiraServer(t)
	cfg := testConfig(srv.URL)
	cfg.Labels = []string{"ralph"}
	p := NewProvider(cfg, 0, goodEnv(), testHTTPClient(t))
	if err := p.Update(context.Background(), "PROJ-7", storeReq(domain.KindTask, "PROJ-1")); err != nil {
		t.Fatal(err)
	}
	c := srv.only(t)
	if _, has := fieldsOf(t, c)["labels"]; has {
		t.Errorf("fields = %v, want no full label list", fieldsOf(t, c))
	}
	update, _ := json.Marshal(c.body["update"])
	if string(update) != `{"labels":[{"add":"ralph-store-ab"}]}` {
		t.Errorf("update = %s", update)
	}
	if fieldsOf(t, c)["summary"] != "[ab] T-3: Title" {
		t.Errorf("summary = %v", fieldsOf(t, c)["summary"])
	}

	srv2 := newJiraServer(t)
	p = NewProvider(testConfig(srv2.URL), 0, goodEnv(), testHTTPClient(t))
	if err := p.Update(context.Background(), "PROJ-7", req(domain.KindTask, "PROJ-1")); err != nil {
		t.Fatal(err)
	}
	if _, has := srv2.only(t).body["update"]; has {
		t.Error("an unstamped update sent an update operation")
	}
}
