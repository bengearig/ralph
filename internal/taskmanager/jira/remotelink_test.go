package jira

import (
	"net/http"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/taskmanager"
)

var testLink = taskmanager.PullRequestLink{
	ID:    "github:org/repo#7",
	Title: "Pull request repo#7",
	URL:   "https://github.com/org/repo/pull/7",
}

func TestAddRemoteLinkBody(t *testing.T) {
	t.Parallel()
	srv := newJiraServer(t)
	if err := newTestClient(t, srv.URL, 0).AddRemoteLink(t.Context(), "PROJ-3", testLink); err != nil {
		t.Fatal(err)
	}
	c := srv.only(t)
	if c.method != http.MethodPost || c.path != "/rest/api/3/issue/PROJ-3/remotelink" {
		t.Errorf("request = %s %s", c.method, c.path)
	}
	if c.body["globalId"] != testLink.ID || c.body["relationship"] != "pull request" {
		t.Errorf("body = %v", c.body)
	}
	if app, _ := c.body["application"].(map[string]any); app["name"] != "ralph" {
		t.Errorf("application = %v", c.body["application"])
	}
	obj, _ := c.body["object"].(map[string]any)
	if obj["url"] != testLink.URL || obj["title"] != testLink.Title {
		t.Errorf("object = %v", obj)
	}
}

func TestLinkPullRequestRefusesEmptyFields(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, key, field string
		mutate           func(*taskmanager.PullRequestLink)
	}{
		{"key", "", "key", func(*taskmanager.PullRequestLink) {}},
		{"ID", "PROJ-3", "ID", func(l *taskmanager.PullRequestLink) { l.ID = " " }},
		{"URL", "PROJ-3", "URL", func(l *taskmanager.PullRequestLink) { l.URL = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := newJiraServer(t)
			l := testLink
			tc.mutate(&l)
			err := NewProvider(testConfig(srv.URL), 0, goodEnv(), testHTTPClient(t)).LinkPullRequest(t.Context(), tc.key, l)
			if err == nil || !strings.Contains(err.Error(), tc.field+" is empty") {
				t.Fatalf("err = %v, want it to name %s", err, tc.field)
			}
			if n := len(srv.requests()); n != 0 {
				t.Errorf("%d requests sent", n)
			}
		})
	}
}

func TestRepeatedLinkUsesSameGlobalID(t *testing.T) {
	t.Parallel()
	srv := newJiraServer(t)
	p := NewProvider(testConfig(srv.URL), 0, goodEnv(), testHTTPClient(t))
	for range 2 {
		if err := p.LinkPullRequest(t.Context(), "PROJ-3", testLink); err != nil {
			t.Fatal(err)
		}
	}
	reqs := srv.requests()
	if len(reqs) != 2 {
		t.Fatalf("got %d requests, want 2", len(reqs))
	}
	if reqs[0].body["globalId"] != testLink.ID || reqs[1].body["globalId"] != testLink.ID {
		t.Errorf("globalIds = %v, %v", reqs[0].body["globalId"], reqs[1].body["globalId"])
	}
}
