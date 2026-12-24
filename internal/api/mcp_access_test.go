package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

type answer struct {
	status    int
	challenge string
	body      string
}

// answers records what a client's POST requests were answered with.
type answers struct {
	next http.RoundTripper
	mu   sync.Mutex
	got  []answer
}

func (a *answers) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := a.next.RoundTrip(r)
	if err != nil || r.Method != http.MethodPost {
		return res, err
	}
	body, err := io.ReadAll(res.Body)
	if err := errors.Join(err, res.Body.Close()); err != nil {
		return nil, err
	}
	res.Body = io.NopCloser(bytes.NewReader(body))
	a.mu.Lock()
	defer a.mu.Unlock()
	a.got = append(a.got, answer{res.StatusCode, res.Header.Get("WWW-Authenticate"), string(body)})
	return res, nil
}

// take returns the answers since the last take.
func (a *answers) take() []answer {
	a.mu.Lock()
	defer a.mu.Unlock()
	got := a.got
	a.got = nil
	return got
}

// written is what the projects hold.
type written struct {
	events []event.Event
	tasks  []domain.Task
}

func (f *mcpFixture) written() []written {
	f.t.Helper()
	var all []written
	for _, project := range []domain.Project{f.alpha, f.beta} {
		tasks, err := f.store.ListTasks(f.t.Context(), store.TaskFilter{ProjectID: project.ID})
		if err != nil {
			f.t.Fatal(err)
		}
		all = append(all, written{f.events(project), tasks})
	}
	return all
}

func wantNoSecret(t *testing.T, where, text, key string) {
	t.Helper()
	if secret := key[strings.LastIndex(key, "_")+1:]; strings.Contains(text, secret) {
		t.Errorf("%s holds the key:\n%s", where, text)
	}
}

func TestMCPAccessChangesApplyToTheNextRequest(t *testing.T) {
	t.Parallel()
	type target struct {
		f         *mcpFixture
		principal domain.Principal
		key       domain.APIKey
	}
	calls := map[string]func(context.Context, *mcp.ClientSession) error{
		"a write": func(ctx context.Context, cs *mcp.ClientSession) error {
			text, failed, err := callTool(ctx, cs, "task_quick", map[string]any{"title": "Fix"})
			if err == nil && failed {
				t.Errorf("the request reached the tool: %s", text)
			}
			return err
		},
		// A client may cache a list, which would answer without asking the server.
		"a listing": func(ctx context.Context, cs *mcp.ClientSession) error {
			_, err := cs.ListTools(ctx, nil)
			return err
		},
	}

	for name, tt := range map[string]struct {
		change func(target) error
		status int
		code   string
		// reason is the logged one of a failed authentication.
		reason string
	}{
		"the key is revoked": {
			change: func(c target) error {
				return c.f.store.RevokeAPIKey(c.f.t.Context(), c.key.ID, c.f.clock.Now(), nil)
			},
			status: http.StatusUnauthorized, code: codeUnauthenticated, reason: "key revoked",
		},
		"the key expires": {
			change: func(c target) error {
				c.f.clock.advance(time.Hour)
				return nil
			},
			status: http.StatusUnauthorized, code: codeUnauthenticated, reason: "key expired",
		},
		"the principal is disabled": {
			change: func(c target) error {
				now := c.f.clock.Now()
				return c.f.store.SetPrincipalDisabled(c.f.t.Context(), c.principal.ID, &now)
			},
			status: http.StatusUnauthorized, code: codeUnauthenticated, reason: "principal disabled",
		},
		"the grant is removed": {
			change: func(c target) error {
				return c.f.store.DeleteGrant(c.f.t.Context(), c.principal.ID, c.f.alpha.ID)
			},
			status: http.StatusNotFound, code: codeNotFound,
		},
		"the project is deleted": {
			change: func(c target) error {
				_, err := c.f.store.DeleteProject(c.f.t.Context(), c.f.alpha.ID)
				return err
			},
			status: http.StatusNotFound, code: codeNotFound,
		},
	} {
		for callName, call := range calls {
			for protocolName, protocol := range mcpProtocols {
				t.Run(name+"/"+callName+"/"+protocolName, func(t *testing.T) {
					t.Parallel()
					log := &lockedBuffer{}
					f := newMCPFixture(t, func(o *Options, _ *sqlite.Store) {
						o.Logger = slog.New(slog.NewJSONHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))
					})
					p := f.principal("alice")
					expires := f.clock.Now().Add(time.Hour)
					key, stored := f.key(p, &expires)
					f.grant(p, f.alpha, domain.RoleWrite)

					seen := &answers{next: bearer(key)}
					cs, err := f.dialThrough(t.Context(), "alpha", seen, protocol, nil)
					if err != nil {
						t.Fatal(err)
					}
					defer func() { _ = cs.Close() }()
					mustCallTool(t, cs, "task_quick", map[string]any{"title": "Before"})
					if _, err := cs.ListTools(t.Context(), nil); err != nil {
						t.Fatal(err)
					}

					if err := tt.change(target{f, p, stored}); err != nil {
						t.Fatal(err)
					}
					before := f.written()
					seen.take()

					err = call(t.Context(), cs)
					if err == nil || !strings.Contains(err.Error(), http.StatusText(tt.status)) {
						t.Fatalf("error = %v, want %s", err, http.StatusText(tt.status))
					}
					wantNoSecret(t, "the client's error", err.Error(), key)
					got := seen.take()
					if len(got) == 0 {
						t.Fatal("the server was not asked")
					}
					challenge := ""
					if tt.status == http.StatusUnauthorized {
						challenge = "Bearer"
					}
					if a := got[0]; a.status != tt.status || a.challenge != challenge ||
						!strings.Contains(a.body, `"code":"`+tt.code+`"`) {
						t.Errorf("answer = %+v, want %d %q %s", a, tt.status, challenge, tt.code)
					}
					for _, a := range got {
						wantNoSecret(t, "an answer", a.body, key)
					}
					if after := f.written(); !reflect.DeepEqual(after, before) {
						t.Errorf("written after the change: %+v, want %+v", after, before)
					}

					_ = cs.Close()
					f.http.Close()
					logged := log.String()
					wantNoSecret(t, "the log", logged, key)
					lines := logLines(t, bytes.NewBufferString(logged), "request unauthenticated")
					if unauthenticated := func(l map[string]any) bool { return l["reason"] == tt.reason }; tt.reason != "" &&
						!slices.ContainsFunc(lines, unauthenticated) {
						t.Errorf("no refusal for %q is logged:\n%s", tt.reason, logged)
					}
					if len(logLines(t, bytes.NewBufferString(logged), "request")) == 0 {
						t.Errorf("no access log:\n%s", logged)
					}
				})
			}
		}
	}
}

func TestMCPDoesNotRepeatAKeyInThePath(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	_, key := f.member("alice", domain.RoleWrite, f.alpha)
	for name, tt := range map[string]struct {
		method, path string
		status       int
	}{
		"as the slug":     {http.MethodPost, "/projects/" + key + "/mcp", http.StatusNotFound},
		"with a GET":      {http.MethodGet, "/projects/" + key + "/mcp", http.StatusMethodNotAllowed},
		"past the route":  {http.MethodPost, "/projects/alpha/mcp/" + key, http.StatusNotFound},
		"in an API route": {http.MethodGet, "/v1/projects/" + key, http.StatusNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), tt.method, f.http.URL+tt.path, strings.NewReader(""))
			if err != nil {
				t.Fatal(err)
			}
			res, err := (&http.Client{Transport: bearer(key)}).Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = res.Body.Close() }()
			body, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatal(err)
			}
			if res.StatusCode != tt.status || !strings.Contains(string(body), "_REDACTED") {
				t.Errorf("got %d %s, want %d and a redacted key", res.StatusCode, body, tt.status)
			}
			wantNoSecret(t, "the answer", string(body), key)
		})
	}
	f.http.Close()
	wantNoSecret(t, "the log", f.log.String(), key)
}
