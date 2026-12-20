package github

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
)

type fakeComment struct {
	ID   int64  `json:"id"`
	Body string `json:"body"`
}

type fakeGitHub struct {
	mu       sync.Mutex
	comments []fakeComment
	nextID   int64
	state    string
	reason   string
	perPage  int
	writes   int
	lists    int
	srv      *httptest.Server
}

func newFakeGitHub(t *testing.T, perPage int) (*fakeGitHub, *Tracker) {
	t.Helper()
	f := &fakeGitHub{nextID: 100, state: "open", perPage: perPage}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	c, err := NewClient("GH_TOKEN", time.Second, lookup, f.srv.Client(), f.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return f, New(c)
}

func (f *fakeGitHub) seed(body string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	f.comments = append(f.comments, fakeComment{ID: f.nextID, Body: body})
	return f.nextID
}

func (f *fakeGitHub) bodies() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.comments))
	for i, c := range f.comments {
		out[i] = c.Body
	}
	return out
}

func (f *fakeGitHub) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var in struct {
		Body        string `json:"body"`
		State       string `json:"state"`
		StateReason string `json:"state_reason"`
	}
	if r.Method != http.MethodGet {
		f.writes++
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/repos/o/r/issues/12/comments":
		f.lists++
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if page == 0 {
			page = 1
		}
		per := f.perPage
		if per == 0 {
			per = len(f.comments) + 1
		}
		lo := min((page-1)*per, len(f.comments))
		hi := min(lo+per, len(f.comments))
		if hi < len(f.comments) {
			w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/issues/12/comments?per_page=100&page=%d>; rel="next", <%s/x>; rel="last"`, f.srv.URL, page+1, f.srv.URL))
		}
		_ = json.NewEncoder(w).Encode(f.comments[lo:hi])
	case r.Method == http.MethodPost && r.URL.Path == "/repos/o/r/issues/12/comments":
		f.nextID++
		f.comments = append(f.comments, fakeComment{ID: f.nextID, Body: in.Body})
		w.WriteHeader(http.StatusCreated)
		_, _ = fmt.Fprint(w, `{}`)
	case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/repos/o/r/issues/comments/"):
		id, _ := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/repos/o/r/issues/comments/"), 10, 64)
		for i := range f.comments {
			if f.comments[i].ID == id {
				f.comments[i].Body = in.Body
				_, _ = fmt.Fprint(w, `{}`)
				return
			}
		}
		http.NotFound(w, r)
	case r.Method == http.MethodPatch && r.URL.Path == "/repos/o/r/issues/12":
		f.state, f.reason = in.State, in.StateReason
		_, _ = fmt.Fprint(w, `{}`)
	default:
		http.NotFound(w, r)
	}
}

func mark(id, body string) string { return "<!-- ralph:initiative:" + id + " -->\n" + body }

func TestUpsertCreatesWhenAbsent(t *testing.T) {
	t.Parallel()
	f, tr := newFakeGitHub(t, 0)
	f.seed("unrelated")
	if err := tr.UpsertStatusComment(context.Background(), ref12, "I-1", "status\nlines"); err != nil {
		t.Fatal(err)
	}
	got := f.bodies()
	if len(got) != 2 || got[1] != mark("I-1", "status\nlines") {
		t.Errorf("comments = %q", got)
	}
}

func TestUpsertReplacesExisting(t *testing.T) {
	t.Parallel()
	f, tr := newFakeGitHub(t, 0)
	f.seed("unrelated")
	f.seed(mark("I-1", "old"))
	if err := tr.UpsertStatusComment(context.Background(), ref12, "I-1", "new"); err != nil {
		t.Fatal(err)
	}
	got := f.bodies()
	if len(got) != 2 || got[0] != "unrelated" || got[1] != mark("I-1", "new") {
		t.Errorf("comments = %q", got)
	}
}

func TestUpsertUnchangedMakesNoWrite(t *testing.T) {
	t.Parallel()
	f, tr := newFakeGitHub(t, 0)
	f.seed(mark("I-1", "same"))
	if err := tr.UpsertStatusComment(context.Background(), ref12, "I-1", "same"); err != nil {
		t.Fatal(err)
	}
	if f.writes != 0 {
		t.Errorf("writes = %d, want 0", f.writes)
	}
}

func TestUpsertTwoMarkersTwoComments(t *testing.T) {
	t.Parallel()
	f, tr := newFakeGitHub(t, 0)
	ctx := context.Background()
	for _, step := range []struct{ id, body string }{{"I-1", "a1"}, {"I-10", "b1"}, {"I-1", "a2"}, {"I-10", "b2"}} {
		if err := tr.UpsertStatusComment(ctx, ref12, step.id, step.body); err != nil {
			t.Fatal(err)
		}
	}
	got := f.bodies()
	if len(got) != 2 || got[0] != mark("I-1", "a2") || got[1] != mark("I-10", "b2") {
		t.Errorf("comments = %q", got)
	}
}

func TestUpsertFindsMarkerOnLaterPage(t *testing.T) {
	t.Parallel()
	f, tr := newFakeGitHub(t, 2)
	for i := range 4 {
		f.seed(fmt.Sprintf("c%d", i))
	}
	f.seed(mark("I-1", "old"))
	if err := tr.UpsertStatusComment(context.Background(), ref12, "I-1", "new"); err != nil {
		t.Fatal(err)
	}
	got := f.bodies()
	if len(got) != 5 || got[4] != mark("I-1", "new") || f.lists != 3 {
		t.Errorf("comments = %q, lists = %d", got, f.lists)
	}
}

func TestUpsertPageCapIsAnError(t *testing.T) {
	t.Parallel()
	var lists int
	tr := newTestTracker(t, func(w http.ResponseWriter, r *http.Request) {
		lists++
		w.Header().Set("Link", `</repos/o/r/issues/12/comments?page=9>; rel="next"`)
		_, _ = fmt.Fprint(w, `[]`)
	}, time.Second)
	err := tr.UpsertStatusComment(context.Background(), ref12, "I-1", "b")
	if err == nil || !strings.Contains(err.Error(), "pages of comments") || lists != maxCommentPages {
		t.Errorf("err = %v, lists = %d", err, lists)
	}
}

func TestUpsertMarkerFromOtherAuthorIsUsed(t *testing.T) {
	t.Parallel()
	f, tr := newFakeGitHub(t, 0)
	f.seed("someone else said:\n" + mark("I-1", "their text"))
	if err := tr.UpsertStatusComment(context.Background(), ref12, "I-1", "mine"); err != nil {
		t.Fatal(err)
	}
	got := f.bodies()
	if len(got) != 1 || got[0] != mark("I-1", "mine") {
		t.Errorf("comments = %q", got)
	}
}

func TestCloseSendsClosedCompleted(t *testing.T) {
	t.Parallel()
	f, tr := newFakeGitHub(t, 0)
	if err := tr.Close(context.Background(), ref12); err != nil {
		t.Fatal(err)
	}
	if f.state != "closed" || f.reason != "completed" {
		t.Errorf("state = %q, reason = %q", f.state, f.reason)
	}
}

func TestCloseAlreadyClosedSucceeds(t *testing.T) {
	t.Parallel()
	f, tr := newFakeGitHub(t, 0)
	f.state = "closed"
	if err := tr.Close(context.Background(), ref12); err != nil {
		t.Fatal(err)
	}
	if f.state != "closed" {
		t.Errorf("state = %q", f.state)
	}
}

func TestWriteErrorHints(t *testing.T) {
	t.Parallel()
	const perm = "check that the token can write issues and comments in the repository"
	tests := []struct {
		status int
		body   string
		want   string
	}{
		{403, `{"message":"Resource not accessible"}`, perm},
		{404, `{"message":"Not Found"}`, perm},
		{410, `{"message":"Gone"}`, "issues are disabled for the repository"},
		{422, `{"message":"Validation Failed: body is too long"}`, "422 Unprocessable Entity: Validation Failed: body is too long"},
	}
	for _, tt := range tests {
		for name, op := range map[string]func(*Tracker) error{
			"close":  func(tr *Tracker) error { return tr.Close(context.Background(), ref12) },
			"upsert": func(tr *Tracker) error { return tr.UpsertStatusComment(context.Background(), ref12, "I-1", "b") },
		} {
			t.Run(fmt.Sprintf("%d %s", tt.status, name), func(t *testing.T) {
				t.Parallel()
				tr := newTestTracker(t, func(w http.ResponseWriter, r *http.Request) {
					if name == "upsert" && r.Method == http.MethodGet {
						_, _ = fmt.Fprint(w, `[]`)
						return
					}
					w.WriteHeader(tt.status)
					_, _ = fmt.Fprint(w, tt.body)
				}, time.Second)
				err := op(tr)
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Errorf("err = %v, want it to contain %q", err, tt.want)
				}
			})
		}
	}
}

func TestTokenNeverInWriteErrors(t *testing.T) {
	t.Parallel()
	tr := newTestTracker(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(422)
		_, _ = fmt.Fprint(w, `{"message":"bad `+testToken+`"}`)
	}, time.Second)
	if err := tr.Close(context.Background(), ref12); err == nil || strings.Contains(err.Error(), testToken) {
		t.Errorf("close err = %v", err)
	}
	c, _ := NewClient("GH_TOKEN", time.Second, lookup, nil, "http://127.0.0.1:1/"+testToken)
	err := New(c).UpsertStatusComment(context.Background(), ref12, "I-1", "b")
	if err == nil || strings.Contains(err.Error(), testToken) {
		t.Errorf("transport err = %v", err)
	}
	err = New(c).Close(context.Background(), ref12)
	if err == nil || strings.Contains(err.Error(), testToken) {
		t.Errorf("close transport err = %v", err)
	}
}
