package cli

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
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/cards"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/issuetracker"
	fakeissues "github.com/bengearig/ralph/internal/issuetracker/fake"
	"github.com/bengearig/ralph/internal/notifier"
	"github.com/bengearig/ralph/internal/processor"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
	faketasks "github.com/bengearig/ralph/internal/taskmanager/fake"
	"github.com/bengearig/ralph/internal/webhook"
	"github.com/bengearig/ralph/internal/writeback"
)

type hookCall struct{ Type, Actor, Title string }

// hookReceiver records the events posted to it.
type hookReceiver struct {
	*httptest.Server
	calls chan hookCall
}

// newHookReceiver answers each call with the status answer returns, after it
// returns.
func newHookReceiver(t *testing.T, answer func(r *http.Request, c hookCall) int) *hookReceiver {
	t.Helper()
	h := &hookReceiver{calls: make(chan hookCall, 512)}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Type, Actor string
			Payload     struct{ Resource struct{ Title string } }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("webhook body: %v", err)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		c := hookCall{Type: body.Type, Actor: body.Actor, Title: body.Payload.Resource.Title}
		h.calls <- c
		if answer != nil {
			w.WriteHeader(answer(r, c))
		}
	}))
	t.Cleanup(h.Close)
	return h
}

func (h *hookReceiver) next(t *testing.T) hookCall {
	t.Helper()
	select {
	case c := <-h.calls:
		return c
	case <-time.After(waitLimit):
		t.Fatal("no webhook call")
		return hookCall{}
	}
}

// gate holds calls until it is opened.
type gate struct {
	entered chan struct{}
	opened  chan struct{}
	open    func()
}

func newGate() *gate {
	g := &gate{entered: make(chan struct{}, 16), opened: make(chan struct{})}
	g.open = sync.OnceFunc(func() { close(g.opened) })
	return g
}

func (g *gate) hold(ctx context.Context) {
	g.entered <- struct{}{}
	select {
	case <-g.opened:
	case <-ctx.Done():
	}
}

func (g *gate) awaitEntry(t *testing.T) {
	t.Helper()
	select {
	case <-g.entered:
	case <-time.After(waitLimit):
		t.Fatal("the gate was not reached")
	}
}

// hosted is a server database with an administrator who has a key.
type hosted struct {
	*serverEnv
	key   string
	serve *runningServe
}

func newHosted(t *testing.T) *hosted {
	t.Helper()
	e := newServerEnv(t)
	e.rt.Environ = []string{"RALPH_EMBEDDINGS__PROVIDER=none"}
	e.mustRun("principal", "add", "root", "--admin")
	return &hosted{serverEnv: e, key: e.createKey("root").Secret}
}

func (h *hosted) project(slug string) {
	h.t.Helper()
	h.mustRun("project", "create", slug)
	h.mustRun("grant", "set", "root", slug, "write")
}

func (h *hosted) start(mod func(*builder), environ ...string) {
	h.t.Helper()
	rt, _, _ := testRuntime(h.t)
	rt.Environ = slices.Concat(h.rt.Environ, []string{"HOOK_SECRET=s3cret", "RALPH_PROCESSOR__INTERVAL=10ms"}, environ)
	rt.PostgresOptions, rt.DetectFileSystem = h.rt.PostgresOptions, h.rt.DetectFileSystem
	if h.db != "" {
		rt = withDatabase(rt, h.db)
	}
	h.serve = startServe(h.t, rt, mod)
	// Nothing else reads the log's signals, and a full channel would block serve.
	go func(s *runningServe) {
		for {
			select {
			case <-s.log.writes:
			case <-s.done:
				return
			}
		}
	}(h.serve)
}

func (h *hosted) post(slug, path string, body map[string]any) []byte {
	h.t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		h.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(h.t.Context(), waitLimit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"http://"+h.serve.address+"/v1/projects/"+slug+path, bytes.NewReader(data))
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+h.key)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	got, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != http.StatusCreated {
		h.t.Fatalf("POST %s in %s = %d %s, %v", path, slug, res.StatusCode, got, err)
	}
	return got
}

func (h *hosted) webhook(slug, name, url string) {
	h.t.Helper()
	h.post(slug, "/webhooks", map[string]any{
		"name": name, "url": url, "secret_env": "HOOK_SECRET", "events": []string{"initiative.created"},
	})
}

func (h *hosted) initiative(slug, title string) {
	h.t.Helper()
	h.post(slug, "/initiatives", map[string]any{"title": title})
}

// awaitLog waits for a log line that holds every part.
func (h *hosted) awaitLog(parts ...string) {
	h.t.Helper()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	deadline := time.After(waitLimit)
	for {
		for line := range strings.Lines(h.serve.log.String()) {
			if !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(line, p) }) {
				return
			}
		}
		select {
		case <-tick.C:
		case <-deadline:
			h.t.Fatalf("no log line with %q:\n%s", parts, h.serve.log)
		}
	}
}

// awaitDelivered waits until no delivery of the projects is left to record, so
// that stopping cuts none off.
func (h *hosted) awaitDelivered(slugs ...string) {
	h.t.Helper()
	st := h.open()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	deadline := time.After(waitLimit)
	for _, slug := range slugs {
		p, err := st.GetProjectBySlug(h.t.Context(), slug)
		if err != nil {
			h.t.Fatal(err)
		}
		for {
			n, err := st.CountDeliveries(h.t.Context(), p.ID)
			if err != nil {
				h.t.Fatal(err)
			}
			if n.Queued == 0 {
				break
			}
			select {
			case <-tick.C:
			case <-deadline:
				h.t.Fatalf("%s still has %d deliveries:\n%s", slug, n.Queued, h.serve.log)
			}
		}
	}
}

func (h *hosted) stop() {
	h.t.Helper()
	if err := h.serve.stop(); err != nil {
		h.t.Errorf("serve: %v", err)
	}
}

func TestServeProcessesEveryProject(t *testing.T) {
	t.Parallel()
	h := newHosted(t)
	h.project("alpha")
	h.project("beta")
	held := newGate()
	t.Cleanup(held.open)
	alpha := newHookReceiver(t, nil)
	beta := newHookReceiver(t, func(r *http.Request, c hookCall) int {
		if c.Title == "held" {
			held.hold(r.Context())
		}
		return http.StatusOK
	})
	h.start(nil, "RALPH_LOG__LEVEL=debug")
	h.webhook("alpha", "hook", alpha.URL)
	h.webhook("beta", "hook", beta.URL)

	h.initiative("alpha", "in alpha")
	h.initiative("beta", "in beta")
	want := hookCall{Type: "initiative.created", Actor: "root", Title: "in alpha"}
	if got := alpha.next(t); got != want {
		t.Errorf("alpha got %+v, want %+v", got, want)
	}
	want.Title = "in beta"
	if got := beta.next(t); got != want {
		t.Errorf("beta got %+v, want %+v", got, want)
	}

	// Written at once, before a pass may have seen the project.
	h.project("gamma")
	gamma := newHookReceiver(t, nil)
	h.webhook("gamma", "hook", gamma.URL)
	h.initiative("gamma", "in gamma")
	if got := gamma.next(t); got.Title != "in gamma" {
		t.Errorf("gamma got %+v", got)
	}

	// Deleted with a delivery in hand.
	h.initiative("beta", "held")
	held.awaitEntry(t)
	h.mustRun("project", "archive", "beta")
	h.mustRun("project", "delete", "beta", "--confirm", "beta")
	held.open()
	h.awaitLog("project deleted during its processing pass", `"project":"beta"`)
	h.initiative("alpha", "after the delete")
	if got := alpha.next(t); got.Title != "after the delete" {
		t.Errorf("alpha got %+v", got)
	}

	h.awaitDelivered("alpha", "gamma")
	h.stop()
	for name, r := range map[string]*hookReceiver{"alpha": alpha, "gamma": gamma} {
		if n := len(r.calls); n != 0 {
			t.Errorf("%s got %d more calls, the first %+v", name, n, <-r.calls)
		}
	}
	for _, level := range []string{`"level":"WARN"`, `"level":"ERROR"`} {
		if strings.Contains(h.serve.log.String(), level) {
			t.Errorf("the log holds %s:\n%s", level, h.serve.log)
		}
	}
}

func TestServeKeepsProjectsApart(t *testing.T) {
	t.Parallel()
	h := newHosted(t)
	h.project("alpha")
	h.project("beta")
	hung := newGate()
	t.Cleanup(hung.open)
	failing := newHookReceiver(t, func(*http.Request, hookCall) int { return http.StatusInternalServerError })
	hanging := newHookReceiver(t, func(r *http.Request, _ hookCall) int {
		hung.hold(r.Context())
		return http.StatusOK
	})
	beta := newHookReceiver(t, nil)
	// The hanging delivery never times out, so only running apart lets beta on.
	sender := webhook.NewSender()
	sender.Timeout = time.Hour
	h.start(func(b *builder) { b.sender = sender })
	h.webhook("alpha", "failing", failing.URL)
	h.webhook("alpha", "hanging", hanging.URL)
	h.webhook("beta", "hook", beta.URL)

	h.initiative("alpha", "stuck")
	hung.awaitEntry(t)
	for i := range 3 {
		title := "beta " + strconv.Itoa(i)
		h.initiative("beta", title)
		if got := beta.next(t); got.Title != title {
			t.Errorf("beta got %+v, want %q", got, title)
		}
	}
	if got := getHealth(h.serve.address); got.err != nil || got.status != http.StatusOK {
		t.Errorf("health = %+v, want 200", got)
	}
	hung.open()
	h.awaitLog(`"event delivery failed"`, `"project":"alpha"`, "failing")
	h.stop()
}

// panickingNotifier panics on the events of one project.
type panickingNotifier struct{ project int64 }

func (panickingNotifier) Name() string        { return "panicking" }
func (panickingNotifier) Types() []event.Type { return nil }
func (n panickingNotifier) Notify(_ context.Context, e event.Event) error {
	if e.ProjectID == n.project {
		panic("boom")
	}
	return nil
}

func TestServeSurvivesAPanickingNotifier(t *testing.T) {
	t.Parallel()
	h := newHosted(t)
	h.project("alpha")
	h.project("beta")
	st := h.open()
	alpha, err := st.GetProjectBySlug(t.Context(), "alpha")
	if err != nil {
		t.Fatal(err)
	}
	receiver := newHookReceiver(t, nil)
	h.start(func(b *builder) { b.notifiers = []notifier.Notifier{panickingNotifier{alpha.ID}} })
	h.webhook("beta", "hook", receiver.URL)
	h.initiative("alpha", "boom")
	h.awaitLog(`"event delivery failed"`, `"project":"alpha"`, "panicked")
	h.initiative("beta", "fine")
	if got := receiver.next(t); got.Title != "fine" {
		t.Errorf("beta got %+v", got)
	}
	h.stop()
}

// A backlog larger than a batch drains without waiting for the interval, and an
// archived project's does too.
func TestServeDrainsAnArchivedProjectsBacklog(t *testing.T) {
	t.Parallel()
	const events = 120
	h := newHosted(t)
	h.project("alpha")
	receiver := newHookReceiver(t, nil)

	st := h.open()
	p, err := st.GetProjectBySlug(t.Context(), "alpha")
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load(config.Sources{Environ: h.rt.Environ})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := appservice.NewFactory(st, loaded.Config, nil).Service(p.ID, domain.Principal{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddWebhook(t.Context(), service.AddWebhookInput{
		Name: "hook", URL: receiver.URL, SecretEnv: "HOOK_SECRET",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetConsumerMark(t.Context(), p.ID, webhook.NotifierName, 0); err != nil {
		t.Fatal(err)
	}
	for i := range events {
		if _, err := svc.CreateInitiative(t.Context(), service.InitiativeInput{Title: "number " + strconv.Itoa(i)}); err != nil {
			t.Fatal(err)
		}
	}
	h.mustRun("project", "archive", "alpha")

	h.start(nil, "RALPH_PROCESSOR__INTERVAL=1h")
	seen := map[string]bool{}
	for range events {
		seen[receiver.next(t).Title] = true
	}
	if len(seen) != events {
		t.Errorf("%d distinct events delivered, want %d", len(seen), events)
	}
	h.awaitDelivered("alpha")
	h.stop()
}

func TestServeBindsNotifiersToEachProject(t *testing.T) {
	t.Parallel()
	h := newHosted(t)
	h.project("alpha")
	h.project("beta")
	h.rt.Environ = append(h.rt.Environ,
		"RALPH_TASK_MANAGER__PROVIDER=jira",
		"RALPH_TASK_MANAGER__JIRA__BASE_URL=https://example.atlassian.net",
		"RALPH_TASK_MANAGER__JIRA__PROJECT_KEY=PROJ",
		"RALPH_ISSUE_TRACKER__PROVIDER=github",
	)
	loaded, err := config.Load(config.Sources{Environ: h.rt.Environ})
	if err != nil {
		t.Fatal(err)
	}
	st := h.open()
	issues := fakeissues.New()
	refs := map[string]issuetracker.Ref{}
	var ids []string
	for i, slug := range []string{"alpha", "beta"} {
		p, err := st.GetProjectBySlug(t.Context(), slug)
		if err != nil {
			t.Fatal(err)
		}
		for _, consumer := range []string{cards.NotifierName, writeback.NotifierName} {
			if err := st.SetConsumerMark(t.Context(), p.ID, consumer, 0); err != nil {
				t.Fatal(err)
			}
		}
		svc, err := appservice.NewFactory(st, loaded.Config, nil).Service(p.ID, domain.Principal{})
		if err != nil {
			t.Fatal(err)
		}
		ref := receiveRef
		ref.Number += i
		issue := receiveIssue(issuetracker.StateOpen)
		issue.Ref = ref
		issues.Set(ref, issue)
		v, err := svc.CreateInitiativeFromIssue(t.Context(), issue)
		if err != nil {
			t.Fatal(err)
		}
		refs[v.ID] = ref
		ids = append(ids, v.ID)
	}

	provider := faketasks.New()
	h.start(func(b *builder) {
		b.cardProvider = func() (taskmanager.Provider, error) { return provider, nil }
		b.writeBackTracker = func() (issuetracker.Tracker, error) { return issues, nil }
	})
	carded := func() []string {
		var out []string
		for _, c := range provider.Calls() {
			if c.Op == faketasks.OpCreate {
				out = append(out, c.Request.ID)
			}
		}
		slices.Sort(out)
		return out
	}
	commented := func() bool {
		for id, ref := range refs {
			if _, ok := issues.Comment(ref, id); !ok {
				return false
			}
		}
		return true
	}
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	deadline := time.After(waitLimit)
	for !slices.Equal(carded(), ids) || !commented() {
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatalf("cards created for %v, want %v, and each commented:\n%s", carded(), ids, h.serve.log)
		}
	}
	h.awaitDelivered("alpha", "beta")
	h.stop()
}

func TestServeRecordsNoOllamaDetailsForClients(t *testing.T) {
	t.Parallel()
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	address := strings.TrimPrefix(closed.URL, "http://")
	h := newHosted(t)
	h.project("alpha")
	h.start(nil, "RALPH_EMBEDDINGS__PROVIDER=ollama", "RALPH_EMBEDDINGS__OLLAMA__BASE_URL="+closed.URL)
	h.initiative("alpha", "Zebra")
	h.awaitLog("indexing failed", address)

	// The failure is logged once it is recorded.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
		"http://"+h.serve.address+"/v1/projects/alpha/index", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+h.key)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var got service.IndexStatusView
	if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	want := "embedding provider unavailable: ollama: could not reach the server; the log has the details"
	if len(got.Failed) != 1 || got.Failed[0].LastError != want {
		t.Errorf("failures = %+v, want %q", got.Failed, want)
	}
	h.stop()
}

// chunkFailStore fails to load the chunks to embed.
type chunkFailStore struct {
	store.Store
	err error
}

func (s chunkFailStore) OwnerChunks(context.Context, store.Owner) ([]store.Chunk, error) {
	return nil, s.err
}

type privateError struct{}

func (privateError) Error() string         { return "private detail" }
func (privateError) PublicMessage() string { return "public text" }

func TestServeRecordsOnlyPublicIndexErrors(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		err  error
		want string
	}{
		"unmapped":         {errors.New("private detail"), "internal error"},
		"wrapped unmapped": {fmt.Errorf("query: %w", errors.New("private detail")), "internal error"},
		"mapped":           {embed.ErrUnavailable, "load chunks: embedding provider unavailable"},
		"public message":   {fmt.Errorf("%w: %w", embed.ErrUnavailable, privateError{}), "load chunks: embedding provider unavailable: public text"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHosted(t)
			h.project("alpha")
			st := h.open()
			p, err := st.GetProjectBySlug(t.Context(), "alpha")
			if err != nil {
				t.Fatal(err)
			}
			loaded, err := config.Load(config.Sources{})
			if err != nil {
				t.Fatal(err)
			}
			var log bytes.Buffer
			server := newBuilder(h.rt).newServerProcessor(chunkFailStore{st, tt.err}, loaded.Config,
				slog.New(slog.NewTextHandler(&log, nil)), appservice.NewFactory(st, loaded.Config, nil))
			project, err := server.build(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := st.EnqueueIndex(t.Context(), p.ID, store.Owner{Kind: domain.KindInitiative, ID: 1}, time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
			if _, err := project.proc.Once(t.Context(), processor.PassOptions{}); err != nil {
				t.Fatal(err)
			}

			items, err := st.ListIndexItems(t.Context(), p.ID, true, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(items) != 1 || items[0].LastError != tt.want {
				t.Errorf("failures = %+v, want %q", items, tt.want)
			}
			if !strings.Contains(log.String(), "indexing failed") || !strings.Contains(log.String(), tt.err.Error()) {
				t.Errorf("log = %s, want the whole cause %q", log.String(), tt.err)
			}
		})
	}
}
