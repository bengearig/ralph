package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/embed/fake"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

const (
	mcpMaxBody = 1 << 16
	// mcpWait bounds what should happen at once.
	mcpWait = 10 * time.Second
)

var mcpProtocols = map[string]string{"newest": "", "2025-11-25": "2025-11-25", "2025-03-26": "2025-03-26"}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// mcpFixture is the API, served over HTTP, with the projects alpha and beta.
type mcpFixture struct {
	*accessFixture
	log         *lockedBuffer
	http        *httptest.Server
	alpha, beta domain.Project
}

func newMCPFixture(t *testing.T, change ...func(*Options, *sqlite.Store)) *mcpFixture {
	t.Helper()
	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "server.db"), sqlite.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	f := &mcpFixture{
		accessFixture: &accessFixture{authFixture: &authFixture{
			t: t, store: st, clock: &testClock{now: time.Date(2030, 1, 2, 3, 4, 5, 6, time.UTC)},
		}},
		log: &lockedBuffer{},
	}
	opts := Options{
		Logger:       slog.New(slog.NewJSONHandler(f.log, nil)),
		MaxBodyBytes: mcpMaxBody,
		Healthy:      healthy,
		Identity:     st,
		Projects:     st,
		Services:     appservice.NewFactory(st, defaultConfig(t), nil),
		Now:          f.clock.Now,
	}
	for _, c := range change {
		c(&opts, st)
	}
	f.http = httptest.NewServer(New(opts))
	t.Cleanup(f.http.Close)
	f.alpha, f.beta = f.project("alpha"), f.project("beta")
	return f
}

// member returns a principal with the role on the projects, and its key.
func (f *mcpFixture) member(name string, role domain.Role, projects ...domain.Project) (domain.Principal, string) {
	f.t.Helper()
	p, authorization := f.user(name, false)
	for _, project := range projects {
		f.grant(p, project, role)
	}
	return p, strings.TrimPrefix(authorization, "Bearer ")
}

func (f *mcpFixture) url(slug string) string { return f.http.URL + "/projects/" + slug + "/mcp" }

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if b != "" {
		r.Header.Set("Authorization", "Bearer "+string(b))
	}
	return http.DefaultTransport.RoundTrip(r)
}

func (f *mcpFixture) dial(ctx context.Context, slug, key, protocol string, opts *mcp.ClientOptions) (*mcp.ClientSession, error) {
	return f.dialThrough(ctx, slug, bearer(key), protocol, opts)
}

func (f *mcpFixture) dialThrough(ctx context.Context, slug string, transport http.RoundTripper, protocol string,
	opts *mcp.ClientOptions,
) (*mcp.ClientSession, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, opts)
	return client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   f.url(slug),
		HTTPClient: &http.Client{Transport: transport},
		MaxRetries: -1,
	}, &mcp.ClientSessionOptions{ProtocolVersion: protocol})
}

func (f *mcpFixture) connect(slug, key, protocol string) *mcp.ClientSession {
	f.t.Helper()
	cs, err := f.dial(f.t.Context(), slug, key, protocol, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// callTool returns the text of the result, and whether it is an error.
func callTool(ctx context.Context, cs *mcp.ClientSession, name string, args map[string]any) (string, bool, error) {
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return "", false, err
	}
	var text strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	return text.String(), res.IsError, nil
}

func mustCallTool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) string {
	t.Helper()
	text, failed, err := callTool(t.Context(), cs, name, args)
	if err != nil || failed {
		t.Fatalf("%s: %q, %v", name, text, err)
	}
	return text
}

func (f *mcpFixture) events(project domain.Project) []event.Event {
	f.t.Helper()
	events, err := f.store.ListEvents(f.t.Context(), project.ID, event.Filter{})
	if err != nil {
		f.t.Fatal(err)
	}
	return events
}

// post sends a JSON-RPC body as an MCP client of an older protocol does.
func (f *mcpFixture) post(slug, key string, body io.Reader, header ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequestWithContext(f.t.Context(), http.MethodPost, "/projects/"+slug+"/mcp", body)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for i := 0; i < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	f.http.Config.Handler.ServeHTTP(w, req)
	return w
}

const initializeBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":` +
	`{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`

func TestMCPWithAWriteKey(t *testing.T) {
	t.Parallel()
	for name, protocol := range mcpProtocols {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newMCPFixture(t)
			p, key := f.member("alice", domain.RoleWrite, f.alpha)
			cs := f.connect("alpha", key, protocol)

			init := cs.InitializeResult()
			if protocol != "" && init.ProtocolVersion != protocol {
				t.Errorf("protocol %q, want %q", init.ProtocolVersion, protocol)
			}
			if !strings.Contains(init.Instructions, "--project alpha") {
				t.Errorf("instructions do not name the project:\n%s", init.Instructions)
			}
			if c := init.Capabilities; c.Tools == nil || c.Tools.ListChanged || c.Prompts == nil || c.Prompts.ListChanged {
				t.Errorf("capabilities = %+v, want tools and prompts that announce no change", c)
			}

			tools, err := cs.ListTools(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, tool := range tools.Tools {
				names = append(names, tool.Name)
			}
			for _, want := range []string{"status", "search", "initiative_create", "task_quick", "task_import"} {
				if !slices.Contains(names, want) {
					t.Errorf("%s is not listed in %v", want, names)
				}
			}
			for _, checkout := range []string{"import_queue", "milestone_drift", "milestone_reconcile"} {
				if slices.Contains(names, checkout) {
					t.Errorf("%s is listed", checkout)
				}
			}
			prompts, err := cs.ListPrompts(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(prompts.Prompts) == 0 {
				t.Error("no prompts")
			}

			created := mustCallTool(t, cs, "initiative_create", map[string]any{"title": "Shop", "brief": "Sell"})
			if !strings.Contains(created, `"I-1"`) || !strings.Contains(created, `"confirm_outline":false`) {
				t.Errorf("created %s", created)
			}
			if got := mustCallTool(t, cs, "status", nil); !strings.Contains(got, "Shop") {
				t.Errorf("status = %s", got)
			}
			events := f.events(f.alpha)
			if len(events) != 1 || events[0].ActorID != p.ID || events[0].Actor != "alice" {
				t.Errorf("events = %+v, want one by alice", events)
			}
			if got := f.events(f.beta); len(got) != 0 {
				t.Errorf("events of beta = %+v", got)
			}
		})
	}
}

func TestMCPTakesConfirmOutlineFromTheServer(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t, func(o *Options, _ *sqlite.Store) { o.ConfirmOutline = true })
	_, key := f.member("alice", domain.RoleWrite, f.alpha)
	got := mustCallTool(t, f.connect("alpha", key, ""), "initiative_create", map[string]any{"title": "Shop", "brief": "Sell"})
	if !strings.Contains(got, `"confirm_outline":true`) {
		t.Errorf("created %s", got)
	}
}

func TestMCPLogs(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	_, key := f.member("alice", domain.RoleWrite, f.alpha)
	mustCallTool(t, f.connect("alpha", key, "2025-11-25"), "status", nil)
	f.http.Close()

	log := f.log.String()
	if strings.Contains(log, key) {
		t.Errorf("the log holds the key:\n%s", log)
	}
	var requests []map[string]any
	for line := range strings.Lines(log) {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if entry["msg"] != "request" {
			t.Errorf("logged besides the access log: %s", line)
			continue
		}
		requests = append(requests, entry)
	}
	if !slices.ContainsFunc(requests, func(e map[string]any) bool {
		return e["method"] == http.MethodPost && e["path"] == "/projects/alpha/mcp" &&
			e["status"] == float64(http.StatusOK) && e["request_id"] != ""
	}) {
		t.Errorf("no access log of an MCP request:\n%s", log)
	}
}

func TestMCPRefusals(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	_, writer := f.member("alice", domain.RoleWrite, f.alpha)
	_, other := f.member("bob", domain.RoleWrite, f.beta)
	_, reader := f.member("carol", domain.RoleRead, f.alpha)
	unknown, _, _ := newStubKey()

	for name, tt := range map[string]struct {
		slug, key string
		status    int
		code      string
	}{
		"no key":                {"alpha", "", http.StatusUnauthorized, codeUnauthenticated},
		"a malformed key":       {"alpha", "nonsense", http.StatusUnauthorized, codeUnauthenticated},
		"an unknown key":        {"alpha", unknown, http.StatusUnauthorized, codeUnauthenticated},
		"another project's key": {"alpha", other, http.StatusNotFound, codeNotFound},
		"an unknown slug":       {"nowhere", writer, http.StatusNotFound, codeNotFound},
		"a read key":            {"alpha", reader, http.StatusForbidden, codeForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := f.post(tt.slug, tt.key, strings.NewReader(initializeBody))
			if tt.status == http.StatusUnauthorized {
				wantUnauthenticated(t, w)
			} else {
				wantError(t, w, tt.status, tt.code)
			}
			if cs, err := f.dial(t.Context(), tt.slug, tt.key, "", nil); err == nil {
				_ = cs.Close()
				t.Error("an MCP client connected")
			}
		})
	}
}

func TestMCPAnswersOnlyPost(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	_, key := f.member("alice", domain.RoleWrite, f.alpha)
	for _, method := range []string{http.MethodGet, http.MethodDelete, http.MethodPut, http.MethodPatch, http.MethodOptions} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequestWithContext(t.Context(), method, "/projects/alpha/mcp", nil)
			req.Header.Set("Authorization", "Bearer "+key)
			req.Header.Set("Accept", "application/json, text/event-stream")
			req.Header.Set("Mcp-Session-Id", "some-session")
			w := httptest.NewRecorder()
			f.http.Config.Handler.ServeHTTP(w, req)
			wantError(t, w, http.StatusMethodNotAllowed, codeMethodNotAllowed)
			if got := w.Header().Get("Allow"); got != http.MethodPost {
				t.Errorf("Allow = %q", got)
			}
		})
	}
}

func TestMCPRefusesAnOversizedBody(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	_, key := f.member("alice", domain.RoleWrite, f.alpha)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"task_quick","arguments":{"title":"` +
		strings.Repeat("x", mcpMaxBody) + `"}}}`

	for name, reader := range map[string]io.Reader{
		"of a stated length": strings.NewReader(body),
		// A reader of no known type leaves the length unstated.
		"of no stated length": io.MultiReader(strings.NewReader(body)),
	} {
		t.Run(name, func(t *testing.T) {
			w := f.post("alpha", key, reader)
			if w.Code != http.StatusRequestEntityTooLarge {
				t.Errorf("got %d %s, want 413", w.Code, w.Body)
			}
		})
	}
	cs := f.connect("alpha", key, "")
	if _, _, err := callTool(t.Context(), cs, "task_quick", map[string]any{"title": strings.Repeat("x", mcpMaxBody)}); err == nil {
		t.Error("the client's oversized call succeeded")
	}
	if got := f.events(f.alpha); len(got) != 0 {
		t.Errorf("events = %+v, want nothing written", got)
	}
}

func TestMCPShutdownWithConnectedClients(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	_, key := f.member("alice", domain.RoleWrite, f.alpha)
	ctx, cancel := context.WithTimeout(t.Context(), mcpWait)
	defer cancel()
	// A client that asks to be told of changes subscribes when the server offers it.
	listening := &mcp.ClientOptions{
		ToolListChangedHandler:   func(context.Context, *mcp.ToolListChangedRequest) {},
		PromptListChangedHandler: func(context.Context, *mcp.PromptListChangedRequest) {},
	}
	for _, protocol := range mcpProtocols {
		cs, err := f.dial(ctx, "alpha", key, protocol, listening)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = cs.Close() }()
		if _, err := cs.ListTools(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.http.Config.Shutdown(ctx); err != nil {
		t.Errorf("shutdown: %v", err)
	}
}

func TestMCPAnswersASubscriptionAtOnce(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	_, key := f.member("alice", domain.RoleWrite, f.alpha)
	const protocol = "2026-07-28"
	body := `{"jsonrpc":"2.0","id":1,"method":"subscriptions/listen","params":{` +
		`"notifications":{"toolsListChanged":true,"promptsListChanged":true},"_meta":{` +
		`"io.modelcontextprotocol/protocolVersion":"` + protocol + `",` +
		`"io.modelcontextprotocol/clientInfo":{"name":"test","version":"0"},` +
		`"io.modelcontextprotocol/clientCapabilities":{}}}}`

	ctx, cancel := context.WithTimeout(t.Context(), mcpWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.url("alpha"), strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", protocol)
	req.Header.Set("Mcp-Method", "subscriptions/listen")
	res, err := (&http.Client{Transport: bearer(key)}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	got, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("the subscription was not answered: %v", err)
	}
	if res.StatusCode != http.StatusOK || !strings.Contains(string(got), `"result"`) {
		t.Errorf("got %d %s", res.StatusCode, got)
	}
}

func TestMCPProjectsDoNotCross(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	_, alphaKey := f.member("alice", domain.RoleWrite, f.alpha)
	_, betaKey := f.member("bob", domain.RoleWrite, f.beta)
	_, bothKey := f.member("dana", domain.RoleWrite, f.alpha, f.beta)

	const calls = 8
	clients := []struct {
		slug, key, actor string
		project          domain.Project
	}{
		{"alpha", alphaKey, "alice", f.alpha},
		{"beta", betaKey, "bob", f.beta},
		{"alpha", bothKey, "dana", f.alpha},
		{"beta", bothKey, "dana", f.beta},
	}
	var wg sync.WaitGroup
	for _, c := range clients {
		cs := f.connect(c.slug, c.key, "")
		if !strings.Contains(cs.InitializeResult().Instructions, "--project "+c.slug) {
			t.Errorf("%s as %s: instructions of another project", c.slug, c.actor)
		}
		for i := range calls {
			wg.Go(func() {
				title := fmt.Sprintf("%s by %s %d", c.slug, c.actor, i)
				if text, failed, err := callTool(t.Context(), cs, "task_quick", map[string]any{"title": title}); err != nil || failed {
					t.Errorf("task_quick: %q, %v", text, err)
				}
				text, failed, err := callTool(t.Context(), cs, "project_get", nil)
				var view service.ProjectView
				if err == nil {
					err = json.Unmarshal([]byte(text), &view)
				}
				if err != nil || failed || view.Slug != c.slug {
					t.Errorf("project_get on %s: %q, %v", c.slug, text, err)
				}
			})
		}
	}
	wg.Wait()

	for _, project := range []domain.Project{f.alpha, f.beta} {
		tasks, err := f.store.ListTasks(t.Context(), store.TaskFilter{ProjectID: project.ID})
		if err != nil {
			t.Fatal(err)
		}
		if len(tasks) != 2*calls {
			t.Errorf("%s has %d tasks, want %d", project.Slug, len(tasks), 2*calls)
		}
		titles := map[int64]string{}
		for _, task := range tasks {
			titles[task.ID] = task.Title
			if !strings.HasPrefix(task.Title, project.Slug+" by ") {
				t.Errorf("%s holds %q", project.Slug, task.Title)
			}
		}
		for _, e := range f.events(project) {
			if title, ok := titles[e.ResourceID]; ok && e.Kind == domain.KindTask &&
				!strings.HasPrefix(title, project.Slug+" by "+e.Actor+" ") {
				t.Errorf("%q was recorded as by %s", title, e.Actor)
			}
		}
	}
}

func TestMCPOnAnArchivedProject(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	_, key := f.member("alice", domain.RoleWrite, f.alpha)
	cs := f.connect("alpha", key, "")
	if err := f.store.SetProjectArchived(t.Context(), f.alpha.ID, f.clock.Now()); err != nil {
		t.Fatal(err)
	}

	mustCallTool(t, cs, "status", nil)
	text, failed, err := callTool(t.Context(), cs, "task_quick", map[string]any{"title": "Fix"})
	if err != nil || !failed || !strings.Contains(text, "is archived") {
		t.Errorf("task_quick = %q, %v, %v", text, failed, err)
	}
	if got := f.events(f.alpha); slices.ContainsFunc(got, func(e event.Event) bool { return e.Kind == domain.KindTask }) {
		t.Errorf("events = %+v, want no task", got)
	}
}

type failingLists struct{ store.Store }

func (failingLists) ListInitiatives(context.Context, store.InitiativeFilter) ([]domain.Initiative, error) {
	return nil, errors.New("disk /secret/path is gone")
}

type factoryFunc func(projectID int64, by domain.Principal) (*service.Service, error)

func (f factoryFunc) Service(projectID int64, by domain.Principal) (*service.Service, error) {
	return f(projectID, by)
}

func TestMCPHidesAnUnexpectedError(t *testing.T) {
	t.Parallel()
	cfg := defaultConfig(t)
	f := newMCPFixture(t, func(o *Options, st *sqlite.Store) {
		o.Services = factoryFunc(func(projectID int64, _ domain.Principal) (*service.Service, error) {
			opts := appservice.Options(cfg, nil)
			opts.ProjectID = projectID
			return service.New(failingLists{st}, opts)
		})
	})
	_, key := f.member("alice", domain.RoleWrite, f.alpha)

	w := f.post("alpha", key, strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"status","arguments":{}}}`))
	id := w.Header().Get(requestIDHeader)
	if w.Code != http.StatusOK || id == "" || !strings.Contains(w.Body.String(), "internal error (request ID "+id+")") ||
		strings.Contains(w.Body.String(), "secret") {
		t.Errorf("got %d %s", w.Code, w.Body)
	}
	log := f.log.String()
	if !strings.Contains(log, "/secret/path") || !strings.Contains(log, `"project":"alpha","request_id":"`+id+`"`) {
		t.Errorf("log:\n%s", log)
	}
}

// stuckQueries embeds documents, and holds a query until its context ends.
type stuckQueries struct {
	embed.Embedder
	asked, released chan struct{}
}

func (e stuckQueries) Embed(ctx context.Context, p embed.Purpose, texts []string) ([][]float32, error) {
	if p != embed.Query {
		return e.Embedder.Embed(ctx, p, texts)
	}
	e.asked <- struct{}{}
	<-ctx.Done()
	e.released <- struct{}{}
	return nil, ctx.Err()
}

func TestMCPCancelsTheWorkOfAClientThatLeaves(t *testing.T) {
	t.Parallel()
	embedder := stuckQueries{fake.New(), make(chan struct{}, 1), make(chan struct{}, 1)}
	var factory *appservice.Factory
	f := newMCPFixture(t, func(o *Options, st *sqlite.Store) {
		factory = appservice.NewFactory(st, defaultConfig(t), nil)
		factory.Index().Embedder = embedder
		o.Services = factory
	})
	_, key := f.member("alice", domain.RoleWrite, f.alpha)
	cs := f.connect("alpha", key, "")
	mustCallTool(t, cs, "doc_create", map[string]any{"title": "Design", "kind": "design", "body": "Words"})
	n, err := factory.Index().EmbedOwner(t.Context(), f.store, store.Owner{Kind: domain.KindDocument, ID: 1})
	if err != nil || n == 0 {
		t.Fatalf("embedded %d, %v", n, err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	called := make(chan error, 1)
	go func() {
		_, _, err := callTool(ctx, cs, "search", map[string]any{"query": "words"})
		called <- err
	}()
	wait := func(c <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-c:
		case err := <-called:
			t.Fatalf("the call ended before %s: %v", what, err)
		case <-time.After(mcpWait):
			t.Fatalf("waiting for %s", what)
		}
	}
	wait(embedder.asked, "the query was embedded")
	cancel()
	select {
	case <-embedder.released:
	case <-time.After(mcpWait):
		t.Fatal("the search was not cancelled")
	}
}
