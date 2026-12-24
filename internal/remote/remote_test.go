package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/cards"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/identity"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/version"
)

const testKey = "ralph_abcdefgh_secretsecretsecretsecretsecret"

var testBuild = version.Info{Version: "v1.2.3"}

func testOptions(url string) Options {
	return Options{URL: url, Project: "alpha", Key: testKey, Version: testBuild, PollInterval: time.Millisecond}
}

// serve returns a client, changed by the options, of a server that answers as h.
func serve(t *testing.T, h http.HandlerFunc, change ...func(*Options)) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(version.Header, testBuild.HeaderValue())
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	o := testOptions(srv.URL)
	for _, f := range change {
		f(&o)
	}
	return newClient(t, o)
}

func newClient(t *testing.T, o Options) *Client {
	t.Helper()
	c, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func reply(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func errorReply(status int, code, message string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		data, _ := json.Marshal(errorBody{Error: errorDetail{Code: code, Message: message, RequestID: "req-1"}})
		reply(w, status, string(data))
	}
}

// noKey fails when an error, at any depth or in any format, shows the key.
func noKey(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	for _, text := range []string{err.Error(), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err)} {
		if strings.Contains(text, testKey) {
			t.Errorf("the key is in %q", text)
		}
	}
	noKey(t, errors.Unwrap(err))
	if several, ok := errors.AsType[interface {
		error
		Unwrap() []error
	}](err); ok && several.Error() == err.Error() {
		for _, e := range several.Unwrap() {
			noKey(t, e)
		}
	}
}

func TestNewRefusesUnusableOptions(t *testing.T) {
	t.Parallel()

	for name, change := range map[string]func(*Options){
		"no URL":                 func(o *Options) { o.URL = "" },
		"relative URL":           func(o *Options) { o.URL = "ralph.example/api" },
		"other scheme":           func(o *Options) { o.URL = "ftp://ralph.example" },
		"plain http":             func(o *Options) { o.URL = "http://ralph.example" },
		"credentials":            func(o *Options) { o.URL = "https://user:hunter2@ralph.example" },
		"query":                  func(o *Options) { o.URL = "https://ralph.example?token=hunter2" },
		"fragment":               func(o *Options) { o.URL = "https://ralph.example#hunter2" },
		"unparsable":             func(o *Options) { o.URL = "https://user:hunter2@[" },
		"no project":             func(o *Options) { o.Project = "" },
		"dot project":            func(o *Options) { o.Project = ".." },
		"no key":                 func(o *Options) { o.Key = "" },
		"key with a newline":     func(o *Options) { o.Key = testKey + "\n" },
		"negative timeout":       func(o *Options) { o.Timeout = -1 },
		"negative poll interval": func(o *Options) { o.PollInterval = -1 },
		"negative patience":      func(o *Options) { o.QueuedPatience = -1 },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := testOptions("https://ralph.example")
			change(&o)
			_, err := New(o)
			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("New = %v, want ErrInvalid", err)
			}
			noKey(t, err)
			if strings.Contains(err.Error(), "hunter2") {
				t.Errorf("the URL's secret is in %q", err)
			}
		})
	}
}

func TestPrintingAClientHidesTheKey(t *testing.T) {
	t.Parallel()

	c := newClient(t, testOptions("https://ralph.example"))
	for _, v := range []any{c, *c, c.Claims("h", "host")} {
		for _, format := range []string{"%v", "%+v", "%#v"} {
			if text := fmt.Sprintf(format, v); strings.Contains(text, testKey) {
				t.Errorf("%s shows the key: %s", format, text)
			}
		}
	}
}

func TestRequestHeaders(t *testing.T) {
	t.Parallel()

	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+testKey {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get(version.Header); got != "v1.2.3" {
			t.Errorf("%s = %q", version.Header, got)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q", got)
		}
		if r.URL.Path != "/prefix/v1/projects/alpha/initiatives" {
			t.Errorf("path = %q", r.URL.Path)
		}
		reply(w, http.StatusCreated, `{"id":"I-1","later_field":true}`)
	}, func(o *Options) { o.URL += "/prefix/" })

	v, err := c.CreateInitiative(t.Context(), service.InitiativeInput{Title: "Shop"})
	if err != nil || v.ID != "I-1" {
		t.Fatalf("CreateInitiative = %+v, %v", v, err)
	}
}

func TestErrorCodes(t *testing.T) {
	t.Parallel()

	get := func(c *Client, ctx context.Context) error { _, err := c.GetTask(ctx, 1); return err }
	searching := func(c *Client, ctx context.Context) error {
		_, err := c.Search(ctx, service.SearchInput{Query: "q"})
		return err
	}
	fromIssue := func(c *Client, ctx context.Context) error {
		_, err := c.CreateOneOffFromIssue(ctx, issuetracker.Issue{URL: "https://example.com/o/r/issues/1"})
		return err
	}
	bind := func(c *Client, ctx context.Context) error {
		_, _, err := c.BindRepository(ctx, service.BindInput{Name: "r", RemoteURL: "https://example.com/o/r"})
		return err
	}
	for name, tt := range map[string]struct {
		status        int
		code, message string
		call          func(*Client, context.Context) error
		want, not     []error
		says          string
	}{
		"unauthenticated": {status: 401, code: "unauthenticated", want: []error{ErrUnauthenticated}, says: "remote.key_env"},
		"forbidden": {
			status: 403, code: "forbidden", want: []error{ErrForbidden},
			not: []error{service.ErrBindingNeedsWrite}, says: "administrator",
		},
		"forbidden binding": {status: 403, code: "forbidden", call: bind, want: []error{ErrForbidden, service.ErrBindingNeedsWrite}},
		"not found":         {status: 404, code: "not_found", message: "task 1: not found", want: []error{store.ErrNotFound}},
		"no project": {
			status: 404, code: "not_found", message: `project "alpha": not found`, call: fromIssue,
			want: []error{store.ErrNotFound}, not: []error{issuetracker.ErrNotFound}, says: "remote.project",
		},
		"no issue": {
			status: 404, code: "not_found", message: "github: issue o/r#1: 404 Not Found", call: fromIssue,
			want: []error{issuetracker.ErrNotFound}, not: []error{store.ErrNotFound},
		},
		"no source": {
			status: 404, code: "not_found", message: "not found: I-3 has no source", call: fromIssue,
			want: []error{store.ErrNotFound}, not: []error{issuetracker.ErrNotFound},
		},
		"invalid": {
			status: 400, code: "invalid", message: "invalid input: title is blank",
			want: []error{domain.ErrInvalid}, not: []error{domain.ErrInvalidTransition},
		},
		"missing requirement": {
			status: 400, code: "invalid", message: "invalid input: invalid status transition: T-1 is not articulated",
			want: []error{domain.ErrInvalid, domain.ErrInvalidTransition, domain.ErrMissingRequirement},
		},
		"invalid transition": {
			status: 409, code: "invalid_transition", want: []error{domain.ErrInvalidTransition, domain.ErrInvalid},
			not: []error{domain.ErrMissingRequirement},
		},
		"archived":        {status: 409, code: "archived", want: []error{service.ErrArchived}},
		"needs force":     {status: 409, code: "needs_force", want: []error{service.ErrNeedsForce}},
		"document choice": {status: 409, code: "document_choice_required", want: []error{service.ErrDocumentChoiceRequired}},
		"last admin":      {status: 409, code: "last_admin", want: []error{identity.ErrLastAdmin}},
		"claimed":         {status: 409, code: "claimed", want: []error{service.ErrClaimed, looplock.ErrLoopRunning}},
		"conflict": {
			status: 409, code: "conflict", want: []error{store.ErrConflict}, not: []error{service.ErrClaimed},
		},
		"version mismatch":   {status: 409, code: "version_mismatch", want: []error{ErrVersionMismatch}},
		"too large":          {status: 413, code: "too_large", message: "larger than server.max_body_bytes", says: "max_body_bytes"},
		"method not allowed": {status: 405, code: "method_not_allowed"},
		"busy":               {status: 503, code: "busy", want: []error{store.ErrBusy}},
		"embedder unavailable": {
			status: 503, code: "unavailable", call: searching, want: []error{embed.ErrUnavailable},
			not: []error{search.ErrNotIndexed},
		},
		"not indexed": {
			status: 503, code: "unavailable", message: search.ErrNotIndexed.Error() + ` "m"`, call: searching,
			want: []error{search.ErrNotIndexed},
		},
		"tracker unavailable": {status: 503, code: "unavailable", call: fromIssue, want: []error{issuetracker.ErrUnavailable}},
		"internal":            {status: 500, code: "internal", message: "internal error", says: "req-1"},
		"a later code":        {status: 418, code: "teapot", message: "short and stout", says: "short and stout"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			message := tt.message
			if message == "" {
				message = "the server's message"
			}
			c := serve(t, errorReply(tt.status, tt.code, message))
			call := tt.call
			if call == nil {
				call = get
			}
			err := call(c, t.Context())
			if err == nil {
				t.Fatal("no error")
			}
			for _, want := range tt.want {
				if !errors.Is(err, want) {
					t.Errorf("%q is not %q", err, want)
				}
			}
			for _, not := range append(tt.not, ErrUnreachable) {
				if errors.Is(err, not) {
					t.Errorf("%q is %q", err, not)
				}
			}
			if !strings.Contains(err.Error(), tt.says) {
				t.Errorf("error = %q, want it to say %q", err, tt.says)
			}
			noKey(t, err)
		})
	}
}

func TestDocumentChoiceKeepsItsDetails(t *testing.T) {
	t.Parallel()

	c := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		reply(w, http.StatusConflict, `{"error":{"code":"document_choice_required","message":"m","request_id":"r",
			"document_choice":{"initiative":"I-1","documents":[{"id":"D-1","kind":"design","title":"Design"}],
			"suggested":[{"id":"D-1","kind":"design","title":"Design"}]}}}`)
	})
	_, err := c.ArchiveInitiative(t.Context(), 1, service.DocumentChoice{})
	choice, ok := errors.AsType[*service.DocumentChoiceError](err)
	if !ok || !errors.Is(err, service.ErrDocumentChoiceRequired) {
		t.Fatalf("error = %v", err)
	}
	doc := service.DocumentSummary{ID: "D-1", Kind: "design", Title: "Design"}
	want := &service.DocumentChoiceError{Initiative: "I-1", Documents: []service.DocumentSummary{doc}, Suggested: []service.DocumentSummary{doc}}
	if !reflect.DeepEqual(choice, want) {
		t.Errorf("choice = %+v", choice)
	}
}

func TestPreviewDeleteKeepsItsDetails(t *testing.T) {
	t.Parallel()

	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.RawQuery != "dry_run=true&force=true" {
			t.Errorf("%s %s", r.Method, r.URL)
		}
		reply(w, http.StatusOK, `{"id":"M-2","kind":"milestone","deleted":{"task":3},"dependents":["M-5 depends on M-2"]}`)
	})
	got, err := c.PreviewDelete(t.Context(), domain.KindMilestone, 2, true)
	want := service.DeleteView{ID: "M-2", Kind: "milestone", Deleted: map[string]int{"task": 3}, Dependents: []string{"M-5 depends on M-2"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("PreviewDelete = %+v, %v", got, err)
	}
}

func TestResponsesWithoutTheErrorBody(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		status int
		want   error
	}{
		"unauthorized":    {401, ErrUnauthenticated},
		"forbidden":       {403, ErrForbidden},
		"bad gateway":     {502, ErrUnreachable},
		"unavailable":     {503, ErrUnreachable},
		"gateway timeout": {504, ErrUnreachable},
		"not found":       {404, nil},
		"server error":    {500, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := serve(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, "<html>"+r.Header.Get("Authorization"))
			})
			_, err := c.GetTask(t.Context(), 1)
			if err == nil || tt.want != nil && !errors.Is(err, tt.want) || errors.Is(err, store.ErrNotFound) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
			noKey(t, err)
		})
	}
}

func TestEchoedKeyIsRedacted(t *testing.T) {
	t.Parallel()

	for _, code := range []string{"unauthenticated", "forbidden", "not_found", "invalid", "internal", "later"} {
		c := serve(t, func(w http.ResponseWriter, r *http.Request) {
			errorReply(400, code, "you sent "+r.Header.Get("Authorization"))(w, r)
		})
		_, err := c.GetTask(t.Context(), 1)
		if err == nil {
			t.Fatalf("%s: no error", code)
		}
		noKey(t, err)
	}
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(version.Header, r.Header.Get("Authorization"))
		reply(w, http.StatusOK, `{}`)
	})
	_, err := c.GetTask(t.Context(), 1)
	if !errors.Is(err, ErrVersionMismatch) {
		t.Fatalf("error = %v", err)
	}
	noKey(t, err)
}

func TestRedirectIsRefused(t *testing.T) {
	t.Parallel()

	var followed atomic.Bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed.Store(true) }))
	t.Cleanup(elsewhere.Close)
	for _, status := range []int{301, 302, 303, 307, 308} {
		c := serve(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, elsewhere.URL+"/"+testKey, status)
		}, func(o *Options) { o.HTTPClient = &http.Client{} })
		_, err := c.CreateTask(t.Context(), service.TaskInput{MilestoneID: 1, Title: "t"})
		if err == nil || !strings.Contains(err.Error(), "redirect") {
			t.Errorf("%d: error = %v", status, err)
		}
		noKey(t, err)
	}
	if followed.Load() {
		t.Error("a redirect was followed")
	}
}

func TestTimeout(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	var calls atomic.Int32
	c := serve(t, func(http.ResponseWriter, *http.Request) {
		calls.Add(1)
		<-release
		// Long enough for the request to arrive on a loaded machine.
	}, func(o *Options) { o.Timeout = 2 * time.Second })
	// Runs before serve closes the server, which waits for its handlers.
	t.Cleanup(func() { close(release) })

	_, err := c.GetTask(t.Context(), 1)
	if !errors.Is(err, ErrUnreachable) || !strings.Contains(err.Error(), "remote.timeout") {
		t.Errorf("error = %v", err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("%v reads as the caller's deadline", err)
	}
	noKey(t, err)
	if got := calls.Load(); got != 1 {
		t.Errorf("requests = %d, want 1", got)
	}
}

func TestConnectionRefused(t *testing.T) {
	t.Parallel()

	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, testOptions("http://"+address))

	_, err = c.GetTask(t.Context(), 1)
	if !errors.Is(err, ErrUnreachable) || !strings.Contains(err.Error(), "remote.url") {
		t.Errorf("error = %v", err)
	}
	if strings.Contains(err.Error(), "may or may not") {
		t.Errorf("a read claims it may have changed something: %v", err)
	}
	noKey(t, err)
	err = c.RemoveWebhook(t.Context(), "w")
	if !errors.Is(err, ErrUnreachable) || !strings.Contains(err.Error(), "may or may not") {
		t.Errorf("error = %v", err)
	}
}

type failing func(*http.Request) (*http.Response, error)

func (f failing) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTransportErrorDoesNotCarryTheKey(t *testing.T) {
	t.Parallel()

	o := testOptions("https://ralph.example")
	o.HTTPClient = &http.Client{Transport: failing(func(r *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("refused %v", r.Header)
	})}
	_, err := newClient(t, o).GetTask(t.Context(), 1)
	if !errors.Is(err, ErrUnreachable) {
		t.Fatalf("error = %v", err)
	}
	noKey(t, err)
}

func TestCancelledCallerIsNotUnreachable(t *testing.T) {
	t.Parallel()

	c := serve(t, func(w http.ResponseWriter, _ *http.Request) { reply(w, http.StatusOK, `{}`) })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := c.GetTask(ctx, 1)
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrUnreachable) {
		t.Errorf("error = %v", err)
	}
	noKey(t, err)
}

func TestVersionOfAnAnswer(t *testing.T) {
	t.Parallel()

	for header, says := range map[string]string{
		"":           "states no version",
		"v9.0.0":     "update --version v9.0.0",
		"dev abc123": "same build",
	} {
		c := serve(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set(version.Header, header)
			reply(w, http.StatusOK, `{}`)
		})
		_, err := c.GetTask(t.Context(), 1)
		if !errors.Is(err, ErrVersionMismatch) || !strings.Contains(err.Error(), says) {
			t.Errorf("header %q: error = %v", header, err)
		}
	}
}

func TestUnreadableAnswer(t *testing.T) {
	t.Parallel()

	c := serve(t, func(w http.ResponseWriter, _ *http.Request) { reply(w, http.StatusOK, `{"id":`) })
	if v, err := c.GetTask(t.Context(), 1); err == nil || v.ID != "" {
		t.Errorf("GetTask = %+v, %v", v, err)
	}
}

func TestListFollowsCursors(t *testing.T) {
	t.Parallel()

	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("limit") != "500" || !slices.Equal(q["statuses"], []string{"TODO", "DONE"}) {
			t.Errorf("query = %q", r.URL.RawQuery)
		}
		switch q.Get("cursor") {
		case "":
			reply(w, http.StatusOK, `{"items":[{"id":"T-1"},{"id":"T-2"}],"next_cursor":"a"}`)
		case "a":
			reply(w, http.StatusOK, `{"items":[],"next_cursor":"b"}`)
		case "b":
			reply(w, http.StatusOK, `{"items":[{"id":"T-3"}]}`)
		}
	})
	views, err := c.ListTasks(t.Context(), service.TaskFilter{Statuses: []domain.Status{domain.StatusTodo, domain.StatusDone}})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, v := range views {
		ids = append(ids, v.ID)
	}
	if !slices.Equal(ids, []string{"T-1", "T-2", "T-3"}) {
		t.Errorf("ids = %v", ids)
	}
}

func TestListStopsAtARepeatedCursorOrAnError(t *testing.T) {
	t.Parallel()

	for name, second := range map[string]string{
		"repeated": `{"items":[{"id":"I-2"}],"next_cursor":"a"}`,
		"failed":   "",
	} {
		c := serve(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Query().Get("cursor") == "":
				reply(w, http.StatusOK, `{"items":[{"id":"I-1"}],"next_cursor":"a"}`)
			case second == "":
				errorReply(400, "invalid", "invalid input: the cursor is not one of this list")(w, r)
			default:
				reply(w, http.StatusOK, second)
			}
		})
		views, err := c.ListInitiatives(t.Context(), service.ListOptions{})
		if err == nil || views != nil {
			t.Errorf("%s: ListInitiatives = %v, %v", name, views, err)
		}
	}
}

func TestEmptyListIsNotNil(t *testing.T) {
	t.Parallel()

	c := serve(t, func(w http.ResponseWriter, _ *http.Request) { reply(w, http.StatusOK, `{"items":[]}`) })
	views, err := c.ListWebhooks(t.Context())
	if err != nil || views == nil || len(views) != 0 {
		t.Errorf("ListWebhooks = %#v, %v", views, err)
	}
}

func TestDeliveriesStopAtTheLimit(t *testing.T) {
	t.Parallel()

	var asked []string
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Query().Get("limit"))
		items := strings.TrimSuffix(strings.Repeat(`{"event_id":1},`, 500), ",")
		reply(w, http.StatusOK, fmt.Sprintf(`{"items":[%s],"next_cursor":"c%d"}`, items, len(asked)))
	})
	views, err := c.ListWebhookDeliveries(t.Context(), "w", false, 700)
	if err != nil || len(views) != 700 || !slices.Equal(asked, []string{"500", "200"}) {
		t.Errorf("got %d views, asked %v, %v", len(views), asked, err)
	}
}

func TestNextTask(t *testing.T) {
	t.Parallel()

	for name, exists := range map[string]bool{"none left": true, "no milestone": false} {
		c := serve(t, func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/next-task") || !exists {
				errorReply(404, "not_found", "milestone 1: not found")(w, r)
				return
			}
			reply(w, http.StatusOK, `{"id":"M-1"}`)
		})
		task, err := c.NextTask(t.Context(), 1)
		if task != nil || exists != (err == nil) || !exists && !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: NextTask = %v, %v", name, task, err)
		}
	}
}

func TestImplicitViewReadsTheWorkRoutes(t *testing.T) {
	t.Parallel()

	var paths []string
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, strings.TrimPrefix(r.URL.Path, "/v1/projects/alpha"))
		reply(w, http.StatusOK, `{"items":[]}`)
	})
	for _, view := range []*Client{c, c.WithImplicit()} {
		_, errGet := view.GetInitiative(t.Context(), 1)
		_, errList := view.ListTasks(t.Context(), service.TaskFilter{})
		errWritable := view.CheckMilestoneWritable(t.Context(), 2)
		_, errTask := view.GetTask(t.Context(), 3)
		if err := errors.Join(errGet, errList, errWritable, errTask); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{
		"/initiatives/I-1", "/tasks", "/milestones/M-2/writable", "/tasks/T-3",
		"/work/initiatives/I-1", "/work/tasks", "/work/milestones/M-2/writable", "/tasks/T-3",
	}
	if !slices.Equal(paths, want) {
		t.Errorf("paths = %v", paths)
	}
}

func TestMethodsWithoutARoute(t *testing.T) {
	t.Parallel()

	c := serve(t, func(_ http.ResponseWriter, r *http.Request) { t.Errorf("requested %s", r.URL) })
	_, errMerged := c.IssueFullyMerged(t.Context(), issuetracker.Ref{})
	_, errComment := c.StatusComment(t.Context(), 1)
	_, _, errInitiative := c.InitiativeOf(t.Context(), event.Event{})
	_, errElsewhere := c.InAnotherProject(t.Context(), domain.KindTask, 1)
	_, _, errStore := c.StoreID(t.Context(), true)
	for _, err := range []error{errMerged, errComment, errInitiative, errElsewhere, errStore} {
		if !errors.Is(err, ErrNotServed) {
			t.Errorf("error = %v", err)
		}
	}
}

func TestPathsNoServerRouteCanHold(t *testing.T) {
	t.Parallel()

	c := serve(t, func(_ http.ResponseWriter, r *http.Request) { t.Errorf("requested %s", r.URL) })
	for _, id := range []string{"", ".", ".."} {
		_, errWork := c.ResolveWork(t.Context(), id)
		_, errSource := c.ResolveSource(t.Context(), id)
		if !errors.Is(errWork, domain.ErrInvalid) || !errors.Is(errSource, domain.ErrInvalid) {
			t.Errorf("%q: %v, %v", id, errWork, errSource)
		}
		if err := c.RemoveWebhook(t.Context(), id); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%q: %v", id, err)
		}
	}
}

func TestLoopScopeRefusesBeforeAnyRequest(t *testing.T) {
	t.Parallel()

	c := serve(t, func(_ http.ResponseWriter, r *http.Request) { t.Errorf("requested %s", r.URL) },
		func(o *Options) { o.LoopScope = &service.LoopScope{MilestoneID: 2} })
	ctx := t.Context()
	_, errInitiative := c.CreateInitiative(ctx, service.InitiativeInput{})
	_, errMilestone := c.CreateMilestone(ctx, service.MilestoneInput{})
	_, errTask := c.CreateTask(ctx, service.TaskInput{MilestoneID: 3})
	_, errOneOff := c.CreateOneOff(ctx, service.OneOffInput{})
	_, errConvert := c.ConvertOneOff(ctx, 1, service.ConvertInput{})
	_, errFromIssue := c.CreateInitiativeFromIssue(ctx, issuetracker.Issue{})
	_, errOneOffFromIssue := c.CreateOneOffFromIssue(ctx, issuetracker.Issue{})
	_, errImport := c.ImportTask(ctx, service.ImportTaskInput{MilestoneID: 3})
	for i, err := range []error{
		errInitiative, errMilestone, errTask, errOneOff, errConvert, errFromIssue, errOneOffFromIssue, errImport,
		c.CheckReceive(true), c.WithImplicit().CheckReceive(false),
	} {
		if !errors.Is(err, service.ErrOutsideLoop) {
			t.Errorf("call %d: error = %v", i, err)
		}
	}
}

func TestClaimsReleaseAfterCancel(t *testing.T) {
	t.Parallel()

	var requests []string
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.RequestURI())
		reply(w, http.StatusOK, `{}`)
	})
	ctx, cancel := context.WithCancel(t.Context())
	release, err := c.Claims("clone-1", "laptop").ClaimWork(ctx, service.Work{MilestoneID: 4})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := release(ctx); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"PUT /v1/projects/alpha/work/milestones/M-4/claim",
		"DELETE /v1/projects/alpha/work/milestones/M-4/claim?holder=clone-1",
	}
	if !slices.Equal(requests, want) {
		t.Errorf("requests = %v", requests)
	}
}

func TestCardJobs(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		end     string
		created int
		fails   bool
	}{
		"done":             {end: `{"id":7,"state":"done","report":{"created":2}}`, created: 2},
		"failed items":     {end: `{"id":7,"state":"failed","report":{"created":1,"failed":1},"error":"1 failed"}`, created: 1},
		"could not run":    {end: `{"id":7,"state":"failed","error":"no task manager"}`, fails: true},
		"stopped part-way": {end: `{"id":7,"state":"failed","report":{"created":1},"error":"tracker down"}`, created: 1, fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var reads atomic.Int32
			c := serve(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost:
					reply(w, http.StatusAccepted, `{"id":7,"state":"queued"}`)
				case reads.Add(1) == 1:
					reply(w, http.StatusOK, `{"id":7,"state":"running"}`)
				default:
					reply(w, http.StatusOK, tt.end)
				}
			})
			report, err := c.SyncCards(t.Context(), cards.SyncOptions{})
			if (err != nil) != tt.fails || report.Created != tt.created {
				t.Errorf("SyncCards = %+v, %v", report, err)
			}
		})
	}
}

func TestCardJobWaitCanBeStopped(t *testing.T) {
	t.Parallel()

	c := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		reply(w, http.StatusAccepted, `{"id":7,"state":"queued"}`)
	}, func(o *Options) { o.PollInterval = time.Hour })
	stop := make(chan struct{})
	close(stop)
	if _, err := c.ReconcileCards(t.Context(), cards.ReconcileOptions{Stop: stop}); !errors.Is(err, cards.ErrStopped) {
		t.Errorf("error = %v", err)
	}
}

func TestCardJobStillQueuedIsReportedOnce(t *testing.T) {
	t.Parallel()

	var reads atomic.Int32
	var notices []int64
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost:
			reply(w, http.StatusAccepted, `{"id":7,"state":"queued"}`)
		case reads.Add(1) < 3:
			reply(w, http.StatusOK, `{"id":7,"state":"queued"}`)
		default:
			reply(w, http.StatusOK, `{"id":7,"state":"done","report":{}}`)
		}
	}, func(o *Options) {
		o.QueuedPatience = time.Nanosecond
		o.OnStillQueued = func(job int64) { notices = append(notices, job) }
	})
	if _, err := c.SyncCards(t.Context(), cards.SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(notices, []int64{7}) {
		t.Errorf("notices = %v", notices)
	}
}

func TestCardJobCallbacksAndQueueing(t *testing.T) {
	t.Parallel()

	var bodies []string
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		bodies = append(bodies, r.URL.Path+" "+string(data))
		reply(w, http.StatusAccepted,
			`{"id":7,"state":"done","report":{"items":[{"id":"I-1","outcome":"in sync","key":"K-1"}]}}`)
	})
	var progressed, reconciled int
	if _, err := c.SyncCards(t.Context(), cards.SyncOptions{
		IncludeInSync: true, Progress: func(cards.SyncItem) { progressed++ },
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ReconcileCards(t.Context(), cards.ReconcileOptions{OnItem: func(cards.ReconcileItem) { reconciled++ }}); err != nil {
		t.Fatal(err)
	}
	if id, err := c.QueueCardSync(t.Context(), cards.SyncOptions{InitiativeID: 3}); err != nil || id != 7 {
		t.Errorf("QueueCardSync = %d, %v", id, err)
	}
	if id, err := c.QueueCardReconcile(t.Context(), cards.ReconcileOptions{Apply: true}); err != nil || id != 7 {
		t.Errorf("QueueCardReconcile = %d, %v", id, err)
	}
	if progressed != 1 || reconciled != 1 {
		t.Errorf("progress %d, items %d, want one each", progressed, reconciled)
	}
	want := []string{
		`/v1/projects/alpha/card-jobs/sync {"include_in_sync":true}`,
		`/v1/projects/alpha/card-jobs/reconcile {}`,
		`/v1/projects/alpha/card-jobs/sync {"initiative_id":3}`,
		`/v1/projects/alpha/card-jobs/reconcile {"apply":true}`,
	}
	if !slices.Equal(bodies, want) {
		t.Errorf("requests = %q", bodies)
	}
}

func TestPlanFiles(t *testing.T) {
	t.Parallel()

	for path, ok := range map[string]bool{"ids/abc.md": true, "../../.bashrc": false, "tasks/../../x.md": false} {
		c := serve(t, func(w http.ResponseWriter, r *http.Request) {
			if got := r.URL.Query()["taken"]; !slices.Equal(got, []string{"a", "b"}) {
				t.Errorf("taken = %v", got)
			}
			reply(w, http.StatusOK, fmt.Sprintf(`{"files":[{"path":%q,"content":"x"}]}`, path))
		})
		plan, err := c.PlanFiles(t.Context(), map[string]bool{"b": true, "a": true, "c": false})
		if ok != (err == nil) || ok && (len(plan.Files) != 1 || string(plan.Files[0].Data) != "x" || plan.Files[0].Key != "abc") {
			t.Errorf("%s: PlanFiles = %+v, %v", path, plan, err)
		}
	}
}
