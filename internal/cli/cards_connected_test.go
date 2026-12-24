package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/api"
	"github.com/bengearig/ralph/internal/cards"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/remote"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/taskmanager"
	faketasks "github.com/bengearig/ralph/internal/taskmanager/fake"
)

// serveVersioned serves the card host as the build a clone is connected with.
func (h *cardHost) serveVersioned(environ ...string) {
	h.t.Helper()
	h.serveCards(func(b *builder) {
		b.rt.NewAPIHandler = func(o api.Options) http.Handler {
			o.Version = connectBuild
			return api.New(o)
		}
	}, environ...)
}

// cardClone connects a fresh clone to the serving card host with key. Its
// commands poll a card job at once.
func cardClone(h *cardHost, key string) *connectEnv {
	t := h.t
	t.Helper()
	e := &connectEnv{t: t, key: key, build: connectBuild, server: h.hosted, url: "http://" + h.serve.address, configDir: t.TempDir()}
	e.rt, _, _ = testRuntime(t)
	e.dir = e.rt.WorkDir
	e.rt.ConfigDir = func() (string, error) { return e.configDir, nil }
	e.rt.Environ = []string{"RALPH_API_KEY=" + key}
	gitIn(t, e.dir, "init", "-q", "-b", "main")
	gitIn(t, e.dir, "remote", "add", "origin", cloneURL)
	e.mustJoin()
	e.configure = func(b *builder) { b.cardPoll = time.Millisecond }
	return e
}

// cancelOn cancels once what is written to it holds text.
type cancelOn struct {
	text    string
	cancel  context.CancelFunc
	written strings.Builder
}

func (w *cancelOn) Write(p []byte) (int, error) {
	w.written.Write(p)
	if strings.Contains(w.written.String(), w.text) {
		w.cancel()
	}
	return len(p), nil
}

func decoded[T any](t *testing.T, out string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	return v
}

func TestConnectedCloneCardsSync(t *testing.T) {
	t.Parallel()
	h := newCardHost(t)
	ids := h.seed("alpha", "one", "two")
	h.serveVersioned()
	e := cardClone(h, h.key)

	out := e.ok("cards", "sync")
	wantOutput(t, out, "created 2, updated 0, in sync 0, skipped 0, failed 0\n",
		"created "+ids[0]+" -> ", "created "+ids[1]+" -> ")
	if e.errOut != "" {
		t.Errorf("stderr = %q", e.errOut)
	}

	got := decoded[cards.SyncReport](t, e.ok("cards", "sync", "--json"))
	if want := (cards.SyncReport{InSync: 2, Items: []cards.SyncItem{}}); !reflect.DeepEqual(got, want) {
		t.Errorf("report = %+v, want %+v", got, want)
	}

	out = e.ok("cards", "sync", "--verbose", "--initiative", ids[1])
	wantOutput(t, out, "in sync 1,", "in sync "+ids[1]+" -> ")
	wantOutput(t, e.errOut, "in sync "+ids[1]+" -> ")
	if strings.Contains(out, ids[0]+" ->") {
		t.Errorf("another initiative is listed:\n%s", out)
	}

	if _, err := e.command("cards", "sync", "--initiative", "I-99"); err == nil || !strings.Contains(err.Error(), "I-99 does not exist") {
		t.Errorf("missing initiative: %v", err)
	}
	wantOutput(t, e.ok("cards", "id"), "(generated, kept in the store)")
	e.noDatabase()
	h.stop()
}

func TestConnectedCloneCardsReconcile(t *testing.T) {
	t.Parallel()
	h := newCardHost(t)
	h.serveVersioned()
	e := cardClone(h, h.key)
	h.provider.SetOpenCards([]taskmanager.CardCandidate{{Key: "PROJ-9", Summary: "I-999: gone"}})

	out := e.ok("cards", "reconcile")
	wantOutput(t, out, "orphans 1, cancelled 0, skipped 0, failed 0\n", "orphan PROJ-9: I-999: gone\n")

	out = e.ok("cards", "reconcile", "--apply", "--created-after", "2030-01-02")
	wantOutput(t, out, "orphans 0, cancelled 1, skipped 0, failed 0\n", "cancelled PROJ-9: I-999: gone\n")
	wantOutput(t, e.errOut, "cancelled PROJ-9: I-999: gone\n")

	got := decoded[cards.ReconcileReport](t, e.ok("cards", "reconcile", "--json"))
	if got.Orphans != 1 || len(got.Items) != 1 || got.Items[0].Key != "PROJ-9" {
		t.Errorf("report = %+v", got)
	}

	if _, err := e.command("cards", "reconcile", "--created-after", "yesterday"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("bad date: %v", err)
	}
	h.stop()
}

func TestConnectedCloneCardJobFailures(t *testing.T) {
	t.Parallel()
	h := newCardHost(t)
	h.seed("alpha", "one", "two")
	h.serveVersioned()
	e := cardClone(h, h.key)

	h.provider.FailNext(faketasks.OpPreflight, errors.New("no such project"))
	out, err := e.command("cards", "sync")
	if err == nil || errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "no such project") || out != "" {
		t.Errorf("a sync that could not run = %q, %v", out, err)
	}

	h.provider.FailNext(faketasks.OpCreate, errors.New("card refused"))
	out, err = e.command("cards", "sync")
	// ErrNeedsHuman exits 3.
	if !errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "1 card(s) failed to sync") {
		t.Errorf("sync: %v", err)
	}
	wantOutput(t, out, "created 1, updated 0, in sync 0, skipped 0, failed 1\n", "card refused")

	h.provider.SetOpenCards([]taskmanager.CardCandidate{{Key: "PROJ-9", Summary: "I-999: gone"}})
	h.provider.FailNext(faketasks.OpSetStatus, errors.New("no transition"))
	out, err = e.command("cards", "reconcile", "--apply", "--created-after", "2030-01-02", "--json")
	if !errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "1 card(s) failed to cancel") {
		t.Errorf("reconcile: %v", err)
	}
	if got := decoded[cards.ReconcileReport](t, out); got.Failed != 1 {
		t.Errorf("report = %+v", got)
	}
	h.stop()
}

func TestConnectedCloneCardsNoWait(t *testing.T) {
	t.Parallel()
	h := newCardHost(t)
	h.seed("alpha", "one")
	held := h.hold(faketasks.OpCreate)
	h.serveVersioned()
	e := cardClone(h, h.key)

	if out := e.ok("cards", "sync", "--no-wait"); out != "queued card job 1\n" {
		t.Errorf("output = %q", out)
	}
	held.awaitEntry(t)
	got := decoded[map[string]int64](t, e.ok("cards", "reconcile", "--no-wait", "--json"))
	if !reflect.DeepEqual(got, map[string]int64{"job_id": 2}) {
		t.Errorf("output = %v", got)
	}
	held.open()
	for _, id := range []int64{1, 2} {
		if j := h.await(service.CardJobView{ID: id}); j.State != "done" {
			t.Errorf("job = %+v", j)
		}
	}
	h.stop()
}

func TestConnectedCloneCardWaitIsInterrupted(t *testing.T) {
	t.Parallel()
	h := newCardHost(t)
	ids := h.seed("alpha", "one")
	held := h.hold(faketasks.OpCreate)
	h.serveVersioned()
	e := cardClone(h, h.key)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ended := make(chan error, 1)
	go func() {
		_, err := e.commandContext(ctx, nil, "cards", "sync")
		ended <- err
	}()
	held.awaitEntry(t)
	cancel()
	select {
	case err := <-ended:
		// ErrInterrupted exits 130.
		if !errors.Is(err, errs.ErrInterrupted) {
			t.Errorf("err = %v", err)
		}
	case <-time.After(waitLimit):
		t.Fatal("the command did not stop waiting")
	}

	held.open()
	j := h.await(service.CardJobView{ID: 1})
	if r := report[cards.SyncReport](t, j); j.State != "done" || r.Created != 1 || r.Items[0].ID != ids[0] {
		t.Errorf("job = %+v, want it finished all the same", j)
	}
	h.stop()
}

func TestConnectedCloneCardsWithTheProcessorOff(t *testing.T) {
	t.Parallel()
	h := newCardHost(t)
	h.seed("alpha", "one")
	h.serveVersioned("RALPH_SERVER__PROCESSOR=false")
	e := cardClone(h, h.key)
	e.configure = func(b *builder) { b.cardPoll, b.cardPatience = time.Millisecond, time.Millisecond }

	ctx, cancel := context.WithTimeout(t.Context(), waitLimit)
	defer cancel()
	watch := &cancelOn{text: "processor may be off", cancel: cancel}
	_, err := e.commandContext(ctx, watch, "cards", "sync")
	if !errors.Is(err, errs.ErrInterrupted) {
		t.Errorf("err = %v", err)
	}
	if n := strings.Count(e.errOut, "card job 1 is still queued; the server's processor may be off"); n != 1 {
		t.Errorf("stderr has the notice %d times:\n%s", n, e.errOut)
	}
	h.stop()
	if j := h.stored(1); j.State != taskmanager.JobQueued {
		t.Errorf("job = %+v, want it still queued", j)
	}
}

func TestConnectedCloneWebhooks(t *testing.T) {
	t.Parallel()
	h := newCardHost(t)
	h.mustRun("principal", "add", "writer")
	h.mustRun("grant", "set", "writer", "alpha", "write")
	writer := h.createKey("writer").Secret
	hook := newHookReceiver(t, nil)
	h.serveVersioned()

	admin := cardClone(h, h.key)
	admin.ok("webhook", "add", "ci", hook.URL, "--secret-env", "HOOK_SECRET")
	// Only the server has the secret.
	wantOutput(t, admin.ok("webhook", "test", "ci"), "ok: HTTP 200")
	if c := hook.next(t); c.Type != "webhook.ping" {
		t.Errorf("call = %+v", c)
	}

	e := cardClone(h, writer)
	wantOutput(t, e.ok("webhook", "list"), "ci")
	wantOutput(t, e.ok("webhook", "deliveries"), "no deliveries")
	for _, args := range [][]string{
		{"webhook", "add", "more", hook.URL, "--secret-env", "HOOK_SECRET"},
		{"webhook", "disable", "ci"},
		{"webhook", "enable", "ci"},
		{"webhook", "test", "ci"},
		{"webhook", "remove", "ci", "--yes"},
	} {
		_, err := e.command(args...)
		if !errors.Is(err, remote.ErrForbidden) || !strings.Contains(err.Error(), "admin principal with write access") {
			t.Errorf("%v: %v", args, err)
		}
	}
	wantOutput(t, admin.ok("webhook", "list"), "ci")
	h.stop()
}

func TestNoWaitNeedsAConnectedClone(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"sync", "reconcile"} {
		rt, _, _ := testRuntime(t)
		if err := Execute(t.Context(), rt, []string{"init"}); err != nil {
			t.Fatal(err)
		}
		err := Execute(t.Context(), rt, []string{"cards", command, "--no-wait"})
		if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "--no-wait needs a connected clone") {
			t.Errorf("cards %s: %v", command, err)
		}
	}
}
