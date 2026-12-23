package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/issuetracker"
)

const testToken = "s3cr3t-token"

func lookup(name string) (string, bool) {
	return map[string]string{"GH_TOKEN": testToken}[name], name == "GH_TOKEN"
}

func newTestTracker(t *testing.T, h http.HandlerFunc, timeout time.Duration) *Tracker {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := NewClient("GH_TOKEN", timeout, lookup, srv.Client(), srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	return New(c)
}

var ref12 = issuetracker.Ref{Provider: Name, Namespace: "o", Repository: "r", Number: 12}

func TestParseRefForms(t *testing.T) {
	t.Parallel()
	tr := &Tracker{}
	good := map[string]issuetracker.Ref{
		"https://github.com/o/r/issues/12":         ref12,
		"https://github.com/o/r/issues/12/":        ref12,
		"https://github.com/o/r/issues/12#comment": ref12,
		"https://github.com/o/r/issues/12?x=1":     ref12,
		"o/r#12":                                   ref12,
	}
	for in, want := range good {
		got, err := tr.ParseRef(in)
		if err != nil || got != want {
			t.Errorf("ParseRef(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	bad := map[string]string{
		"https://github.com/o/r/pull/3":    "pull request",
		"https://gitlab.com/o/r/issues/3":  "github.com",
		"o/r#0":                            "positive integer",
		"o/r#-4":                           "positive integer",
		"o/r#abc":                          "positive integer",
		"-o/r#1":                           "owner",
		"o_x/r#1":                          "owner",
		"o/r$x#1":                          "repository",
		"o/../#1":                          "recognized",
		"":                                 "empty",
		"https://github.com/o/r/issues":    "issue URL",
		"https://github.com/o/r/issues/0":  "positive integer",
		"https://github.com/o/r/issues/x/": "positive integer",
	}
	for in, why := range bad {
		_, err := tr.ParseRef(in)
		if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), why) ||
			!strings.Contains(err.Error(), "<owner>/<repo>#<number>") || !strings.Contains(err.Error(), "/issues/<number>") {
			t.Errorf("ParseRef(%q) err = %v; want invalid mentioning %q and both forms", in, err, why)
		}
	}
}

func TestReadMapsIssue(t *testing.T) {
	t.Parallel()
	tr := newTestTracker(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/repos/o/r/issues/12" {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		for k, v := range map[string]string{
			"Authorization":        "Bearer " + testToken,
			"Accept":               "application/vnd.github+json",
			"X-GitHub-Api-Version": "2022-11-28",
		} {
			if r.Header.Get(k) != v {
				t.Errorf("header %s = %q, want %q", k, r.Header.Get(k), v)
			}
		}
		_, _ = fmt.Fprint(w, `{"title":"T","body":"B","state":"open","html_url":"https://github.com/o/r/issues/12","updated_at":"2026-01-02T03:04:05Z"}`)
	}, time.Second)
	got, err := tr.Read(context.Background(), ref12)
	if err != nil {
		t.Fatal(err)
	}
	want := issuetracker.Issue{Ref: ref12, Title: "T", Body: "B", State: issuetracker.StateOpen, URL: "https://github.com/o/r/issues/12", Revision: "2026-01-02T03:04:05Z"}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestReadNullBodyIsEmpty(t *testing.T) {
	t.Parallel()
	tr := newTestTracker(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"title":"T","body":null,"state":"open","pull_request":null}`)
	}, time.Second)
	got, err := tr.Read(context.Background(), ref12)
	if err != nil || got.Body != "" {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestReadPullRequestIsRefused(t *testing.T) {
	t.Parallel()
	tr := newTestTracker(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"title":"T","state":"open","pull_request":{"url":"x"}}`)
	}, time.Second)
	_, err := tr.Read(context.Background(), ref12)
	if err == nil || !strings.Contains(err.Error(), "pull request, not an issue") {
		t.Errorf("err = %v", err)
	}
}

func TestReadClosedState(t *testing.T) {
	t.Parallel()
	tr := newTestTracker(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"title":"T","state":"closed"}`)
	}, time.Second)
	got, err := tr.Read(context.Background(), ref12)
	if err != nil || got.State != issuetracker.StateClosed {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestReadErrors(t *testing.T) {
	t.Parallel()
	const check = "check the token and that it can read issues in the repository"
	const see = "check the reference, and that the token can see the repository"
	tests := []struct {
		status int
		body   string
		want   string
	}{
		{401, `{"message":"Bad credentials"}`, "401 Unauthorized: Bad credentials; " + check},
		{403, `{"message":"Forbidden"}`, "403 Forbidden: Forbidden; " + check},
		{404, `{"message":"Not Found"}`, "404 Not Found: Not Found; " + see},
		{404, ``, "404 Not Found; " + see},
		{500, `{"message":"boom"}`, "500 Internal Server Error: boom"},
		{500, `plain failure`, "500 Internal Server Error: plain failure"},
		{500, ``, "500 Internal Server Error"},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%d %q", tt.status, tt.body), func(t *testing.T) {
			t.Parallel()
			tr := newTestTracker(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = fmt.Fprint(w, tt.body)
			}, time.Second)
			_, err := tr.Read(context.Background(), ref12)
			want := "github: GET /repos/o/r/issues/12: " + tt.want
			if err == nil || err.Error() != want {
				t.Errorf("err = %v, want %q", err, want)
			}
		})
	}
}

func TestMissingTokenIsClearError(t *testing.T) {
	t.Parallel()
	for name, env := range map[string]func(string) (string, bool){
		"unset": func(string) (string, bool) { return "", false },
		"blank": func(string) (string, bool) { return "  ", true },
	} {
		_, err := NewClient("GH_TOKEN", time.Second, env, nil, "")
		if err == nil || err.Error() != "the environment variable named by issue_tracker.github.token_env is not set or is blank" {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestErrorsNeverContainToken(t *testing.T) {
	t.Parallel()
	tr := newTestTracker(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(401)
		_, _ = fmt.Fprint(w, `{"message":"bad `+testToken+`"}`)
	}, time.Second)
	_, err := tr.Read(context.Background(), ref12)
	if err == nil || strings.Contains(err.Error(), testToken) {
		t.Errorf("err = %v", err)
	}
	c, _ := NewClient("GH_TOKEN", time.Second, lookup, nil, "http://127.0.0.1:1/"+testToken)
	_, err = New(c).Read(context.Background(), ref12)
	if err == nil || strings.Contains(err.Error(), testToken) {
		t.Errorf("transport err = %v", err)
	}
}

func TestNoRetry(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	tr := newTestTracker(t, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(500)
	}, time.Second)
	if _, err := tr.Read(context.Background(), ref12); err == nil {
		t.Fatal("want an error")
	}
	if hits.Load() != 1 {
		t.Errorf("server hit %d times", hits.Load())
	}
}

func TestTimeout(t *testing.T) {
	t.Parallel()
	tr := newTestTracker(t, func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}, 50*time.Millisecond)
	_, err := tr.Read(context.Background(), ref12)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want a deadline error", err)
	}
}

func TestRegisteredAsGitHub(t *testing.T) {
	t.Parallel()
	var asked []string
	cfg := &config.Config{IssueTracker: config.IssueTrackerConfig{
		Provider: config.IssueTrackerGitHub,
		Timeout:  time.Second,
		GitHub:   config.IssueTrackerGitHubConfig{TokenEnv: "MY_TOKEN"},
	}}
	tr, err := issuetracker.New(cfg, func(name string) (string, bool) {
		asked = append(asked, name)
		return "tok", true
	})
	if err != nil {
		t.Fatal(err)
	}
	g, ok := tr.(*Tracker)
	if !ok || g.Name() != "github" || g.client.token != "tok" || len(asked) != 1 || asked[0] != "MY_TOKEN" {
		t.Errorf("tracker %#v, asked %v", tr, asked)
	}
}

func TestErrorsSayWhatWentWrong(t *testing.T) {
	t.Parallel()
	sentinels := []error{issuetracker.ErrNotFound, issuetracker.ErrUnavailable, domain.ErrInvalid}
	answer := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = fmt.Fprint(w, body)
		}
	}
	tests := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"missing", 404, `{}`, issuetracker.ErrNotFound},
		{"gone", 410, `{}`, issuetracker.ErrNotFound},
		{"unauthorized", 401, `{}`, issuetracker.ErrUnavailable},
		{"forbidden", 403, `{}`, issuetracker.ErrUnavailable},
		{"rate limited", 429, `{}`, issuetracker.ErrUnavailable},
		{"server error", 502, `{}`, issuetracker.ErrUnavailable},
		{"not JSON", 200, `<html>`, issuetracker.ErrUnavailable},
		{"oversized", 200, strings.Repeat(" ", maxResponseBody+1), issuetracker.ErrUnavailable},
		{"other status", 422, `{}`, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := newTestTracker(t, answer(tt.status, tt.body), 5*time.Second).Read(context.Background(), ref12)
			if err == nil {
				t.Fatal("want an error")
			}
			for _, sentinel := range sentinels {
				if got := errors.Is(err, sentinel); got != errors.Is(tt.want, sentinel) {
					t.Errorf("errors.Is(%v, %v) = %t", err, sentinel, got)
				}
			}
		})
	}

	c, err := NewClient("GH_TOKEN", time.Second, lookup, nil, "http://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(c).Read(context.Background(), ref12); !errors.Is(err, issuetracker.ErrUnavailable) {
		t.Errorf("unreachable: %v", err)
	}
	_, err = NewClient("UNSET", time.Second, lookup, nil, "")
	if !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("missing token: %v", err)
	}
}

func TestShortenedErrorsHoldNoPartOfTheToken(t *testing.T) {
	t.Parallel()
	body := strings.Repeat("x", maxBodySnippet-4) + testToken
	tr := newTestTracker(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(500)
		_, _ = fmt.Fprint(w, body)
	}, time.Second)
	_, err := tr.Read(context.Background(), ref12)
	if err == nil || strings.Contains(err.Error(), testToken[:4]) {
		t.Errorf("err = %v", err)
	}
}
