package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/cards"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
	faketasks "github.com/bengearig/ralph/internal/taskmanager/fake"
)

// heldTasks holds the calls of one operation of a fake task manager.
type heldTasks struct {
	*faketasks.Provider
	op   string
	held *gate
}

func (p heldTasks) hold(ctx context.Context, op string) error {
	if op == p.op {
		p.held.hold(ctx)
	}
	return ctx.Err()
}

func (p heldTasks) Preflight(ctx context.Context) error {
	if err := p.hold(ctx, faketasks.OpPreflight); err != nil {
		return err
	}
	return p.Provider.Preflight(ctx)
}

func (p heldTasks) Create(ctx context.Context, req taskmanager.CardRequest) (taskmanager.Card, error) {
	if err := p.hold(ctx, faketasks.OpCreate); err != nil {
		return taskmanager.Card{}, err
	}
	return p.Provider.Create(ctx, req)
}

// cardHost is a hosted server configured for a fake task manager, with the
// project alpha.
type cardHost struct {
	*hosted
	provider *faketasks.Provider
	use      taskmanager.Provider
}

func newCardHost(t *testing.T) *cardHost {
	t.Helper()
	h := &cardHost{hosted: newHosted(t), provider: faketasks.New()}
	h.use = h.provider
	h.rt.Environ = append(h.rt.Environ,
		"RALPH_TASK_MANAGER__PROVIDER=jira",
		"RALPH_TASK_MANAGER__JIRA__BASE_URL=https://example.atlassian.net",
		"RALPH_TASK_MANAGER__JIRA__PROJECT_KEY=PROJ",
		"RALPH_TASK_MANAGER__JIRA__CANCELED_STATUS=Cancelled",
	)
	h.project("alpha")
	return h
}

// hold makes the server's task manager hold each call of op.
func (h *cardHost) hold(op string) *gate {
	g := newGate()
	h.t.Cleanup(g.open)
	h.use = heldTasks{Provider: h.provider, op: op, held: g}
	return g
}

func (h *cardHost) serveCards(mod func(*builder), environ ...string) {
	h.t.Helper()
	use := h.use
	h.start(func(b *builder) {
		b.cardProvider = func() (taskmanager.Provider, error) { return use, nil }
		if mod != nil {
			mod(b)
		}
	}, environ...)
}

// seed creates initiatives before the server starts, so that no event of theirs
// is delivered and only a job makes their cards.
func (h *cardHost) seed(slug string, titles ...string) []string {
	h.t.Helper()
	st := h.open()
	p, err := st.GetProjectBySlug(h.t.Context(), slug)
	if err != nil {
		h.t.Fatal(err)
	}
	loaded, err := config.Load(config.Sources{Environ: h.rt.Environ})
	if err != nil {
		h.t.Fatal(err)
	}
	svc, err := appservice.NewFactory(st, loaded.Config, nil).Service(p.ID, domain.Principal{})
	if err != nil {
		h.t.Fatal(err)
	}
	if err := st.SetConsumerMark(h.t.Context(), p.ID, cards.NotifierName, 1<<40); err != nil {
		h.t.Fatal(err)
	}
	var ids []string
	for _, title := range titles {
		v, err := svc.CreateInitiative(h.t.Context(), service.InitiativeInput{Title: title})
		if err != nil {
			h.t.Fatal(err)
		}
		ids = append(ids, v.ID)
	}
	return ids
}

func (h *cardHost) job(method, path, body string, status int) service.CardJobView {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(h.t.Context(), waitLimit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method,
		"http://"+h.serve.address+"/v1/projects/alpha/card-jobs"+path, strings.NewReader(body))
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+h.key)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != status {
		h.t.Fatalf("%s card-jobs%s = %d %s, %v", method, path, res.StatusCode, data, err)
	}
	var v service.CardJobView
	if err := json.Unmarshal(data, &v); err != nil {
		h.t.Fatal(err)
	}
	return v
}

func (h *cardHost) queue(kind, body string) service.CardJobView {
	h.t.Helper()
	return h.job(http.MethodPost, "/"+kind, body, http.StatusAccepted)
}

// await polls the job until it has finished.
func (h *cardHost) await(j service.CardJobView) service.CardJobView {
	h.t.Helper()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	deadline := time.After(waitLimit)
	for {
		got := h.job(http.MethodGet, "/"+strconv.FormatInt(j.ID, 10), "", http.StatusOK)
		if got.State == "done" || got.State == "failed" {
			return got
		}
		select {
		case <-tick.C:
		case <-deadline:
			h.t.Fatalf("job still %+v:\n%s", got, h.serve.log)
		}
	}
}

// stored reads a job of alpha from the database.
func (h *cardHost) stored(id int64) taskmanager.Job {
	h.t.Helper()
	st, p := h.alpha()
	j, err := st.GetCardJob(h.t.Context(), p.ID, id)
	if err != nil {
		h.t.Fatal(err)
	}
	return j
}

func (h *cardHost) alpha() (store.Store, domain.Project) {
	h.t.Helper()
	st := h.open()
	p, err := st.GetProjectBySlug(h.t.Context(), "alpha")
	if err != nil {
		h.t.Fatal(err)
	}
	return st, p
}

func report[T any](t *testing.T, j service.CardJobView) T {
	t.Helper()
	var r T
	if err := json.Unmarshal(j.Report, &r); err != nil {
		t.Fatalf("report %q of job %+v: %v", j.Report, j, err)
	}
	return r
}

func created(p *faketasks.Provider) []string {
	var ids []string
	for _, c := range p.Calls() {
		if c.Op == faketasks.OpCreate {
			ids = append(ids, c.Request.ID)
		}
	}
	return ids
}

func TestServeRunsACardSync(t *testing.T) {
	t.Parallel()
	h := newCardHost(t)
	ids := h.seed("alpha", "one", "two")
	h.serveCards(nil)

	got := h.await(h.queue("sync", `{}`))
	if got.State != "done" || got.Error != "" || got.StartedAt == "" || got.FinishedAt == "" || got.RequestedBy != "root" {
		t.Errorf("job = %+v, want it done", got)
	}
	if r := report[cards.SyncReport](t, got); r.Created != 2 || r.Failed != 0 || len(r.Items) != 2 {
		t.Errorf("report = %+v, want two created", r)
	}
	if c := created(h.provider); !slices.Equal(c, ids) {
		t.Errorf("cards created for %v, want %v", c, ids)
	}

	// A finished job is not returned for the same request.
	again := h.await(h.queue("sync", `{}`))
	if r := report[cards.SyncReport](t, again); again.ID == got.ID || r.InSync != 2 || len(r.Items) != 0 {
		t.Errorf("second job = %+v, want a new one that finds both in sync", again)
	}
	h.stop()
}

func TestServeRecordsCardJobFailures(t *testing.T) {
	t.Parallel()
	h := newCardHost(t)
	h.seed("alpha", "one", "two")
	h.serveCards(nil)

	h.provider.FailNext(faketasks.OpPreflight, errors.New("no such project"))
	got := h.await(h.queue("sync", `{}`))
	if got.State != "failed" || !strings.Contains(got.Error, "no such project") || got.Report != nil {
		t.Errorf("job = %+v, want it failed with no report", got)
	}

	h.provider.FailNext(faketasks.OpCreate, errors.New("card refused"))
	got = h.await(h.queue("sync", `{}`))
	r := report[cards.SyncReport](t, got)
	if got.State != "failed" || got.Error != "1 card(s) failed to sync" || r.Failed != 1 || r.Created != 1 ||
		!strings.Contains(r.Items[0].Reason, "card refused") {
		t.Errorf("job = %+v with report %+v, want one of two failed", got, r)
	}

	h.provider.SetOpenCards([]taskmanager.CardCandidate{{Key: "PROJ-9", Summary: "I-999: gone"}})
	h.provider.FailNext(faketasks.OpSetStatus, errors.New("no transition"))
	got = h.await(h.queue("reconcile", `{"apply":true,"created_after":"2030-01-02"}`))
	rr := report[cards.ReconcileReport](t, got)
	if got.State != "failed" || got.Error != "1 card(s) failed to cancel" || rr.Failed != 1 {
		t.Errorf("job = %+v with report %+v, want the cancel failed", got, rr)
	}
	h.stop()
}

// textStore refuses a card job's error as PostgreSQL would.
type textStore struct{ store.Store }

func (s textStore) FinishCardJob(ctx context.Context, j taskmanager.Job) error {
	if !utf8.ValidString(j.Error) || strings.ContainsRune(j.Error, 0) {
		return fmt.Errorf("finish card job: %w", domain.ErrInvalid)
	}
	return s.Store.FinishCardJob(ctx, j)
}

func TestCardJobErrorIsRecordedAsStorableText(t *testing.T) {
	t.Parallel()
	h := newCardHost(t)
	st, p := h.alpha()
	loaded, err := config.Load(config.Sources{Environ: h.rt.Environ})
	if err != nil {
		t.Fatal(err)
	}
	b := newBuilder(h.rt)
	b.cardProvider = func() (taskmanager.Provider, error) { return h.provider, nil }
	server := b.newServerProcessor(textStore{st}, loaded.Config, slog.New(slog.DiscardHandler),
		appservice.NewFactory(st, loaded.Config, nil))
	project, err := server.build(p)
	if err != nil {
		t.Fatal(err)
	}
	job := taskmanager.Job{ProjectID: p.ID, Kind: taskmanager.JobSync, CreatedAt: time.Now().UTC()}
	if err := st.CreateCardJob(t.Context(), &job); err != nil {
		t.Fatal(err)
	}
	h.provider.FailNext(faketasks.OpPreflight, errors.New("bad \x00gateway \xff"))

	server.jobSlots <- struct{}{}
	server.runCardJob(t.Context(), t.Context(), p, project.app)

	got := h.stored(job.ID)
	if got.State != taskmanager.JobFailed || !strings.Contains(got.Error, "bad gateway \uFFFD") {
		t.Errorf("job = %+v, want it failed with cleaned text", got)
	}
}

func TestServeRunsAReconcile(t *testing.T) {
	t.Parallel()
	h := newCardHost(t)
	h.project("beta")
	own := h.seed("alpha", "mine")[0]
	other := h.seed("beta", "theirs", "theirs too")
	st, _ := h.alpha()
	beta, err := st.GetProjectBySlug(t.Context(), "beta")
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := st.ListInitiatives(t.Context(), store.InitiativeFilter{ProjectID: beta.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveCard(t.Context(), taskmanager.Record{
		Kind: domain.KindInitiative, EntityID: theirs[0].ID, Provider: "jira", Key: "PROJ-2",
	}); err != nil {
		t.Fatal(err)
	}
	h.provider.SetOpenCards([]taskmanager.CardCandidate{
		{Key: "PROJ-1", Summary: own + ": mine"},
		{Key: "PROJ-2", Summary: other[0] + ": recorded for beta"},
		{Key: "PROJ-3", Summary: other[1] + ": of beta, with no record"},
		{Key: "PROJ-4", Summary: "I-999: nobody's"},
	})
	h.serveCards(nil)

	outcomes := func(j service.CardJobView) []string {
		var out []string
		for _, it := range report[cards.ReconcileReport](t, j).Items {
			out = append(out, it.Key+" "+it.Outcome)
		}
		return out
	}
	cancelled := func() []string {
		var keys []string
		for _, c := range h.provider.Calls() {
			if c.Op == faketasks.OpSetStatus {
				keys = append(keys, c.Key)
			}
		}
		return keys
	}

	dry := h.await(h.queue("reconcile", `{}`))
	if got, want := outcomes(dry), []string{"PROJ-1 skipped", "PROJ-4 orphan"}; dry.State != "done" || !slices.Equal(got, want) {
		t.Errorf("dry run = %+v with %v, want %v", dry, got, want)
	}
	if c := cancelled(); len(c) != 0 {
		t.Errorf("a dry run cancelled %v", c)
	}

	applied := h.await(h.queue("reconcile", `{"apply":true,"created_after":"2030-01-02"}`))
	if got, want := outcomes(applied), []string{"PROJ-1 skipped", "PROJ-4 cancelled"}; applied.State != "done" || !slices.Equal(got, want) {
		t.Errorf("apply = %+v with %v, want %v", applied, got, want)
	}
	if c := cancelled(); !slices.Equal(c, []string{"PROJ-4"}) {
		t.Errorf("cancelled %v, want the orphan only", c)
	}
	want := time.Date(2030, 1, 2, 0, 0, 0, 0, time.UTC)
	if s := h.provider.Searches(); len(s) != 2 || !s[0].CreatedAfter.IsZero() || !s[1].CreatedAfter.Equal(want) {
		t.Errorf("searches = %+v", s)
	}
	h.stop()
}

func TestServeDeliversWhileACardJobBlocks(t *testing.T) {
	t.Parallel()
	h := newCardHost(t)
	h.seed("alpha", "one")
	held := h.hold(faketasks.OpPreflight)
	receiver := newHookReceiver(t, nil)
	h.serveCards(nil)
	first := h.queue("sync", `{}`)
	held.awaitEntry(t)

	h.webhook("alpha", "hook", receiver.URL)
	h.initiative("alpha", "during the job")
	if got := receiver.next(t); got.Title != "during the job" {
		t.Errorf("got %+v", got)
	}

	// The next job of the project waits its turn.
	second := h.queue("reconcile", `{}`)
	h.initiative("alpha", "and again")
	receiver.next(t)
	if got := h.stored(second.ID); got.State != taskmanager.JobQueued {
		t.Errorf("second job is %s while the first runs", got.State)
	}
	held.open()
	for _, j := range []service.CardJobView{first, second} {
		if got := h.await(j); got.State != "done" {
			t.Errorf("job = %+v", got)
		}
	}
	h.stop()
}

func TestServeWithoutAProcessorKeepsCardJobsQueued(t *testing.T) {
	t.Parallel()
	h := newCardHost(t)
	h.seed("alpha", "one")
	h.serveCards(nil, "RALPH_SERVER__PROCESSOR=false")
	j := h.queue("sync", `{}`)
	// Many intervals, in which a running processor would have run it.
	select {
	case <-time.After(200 * time.Millisecond):
	case <-h.serve.done:
		t.Fatal(h.serve.err)
	}
	h.stop()
	if got := h.stored(j.ID); got.State != taskmanager.JobQueued || got.Attempts != 0 {
		t.Errorf("job = %+v, want it never claimed", got)
	}
	if c := h.provider.Calls(); len(c) != 0 {
		t.Errorf("the task manager was called: %+v", c)
	}
}

func TestServeStopsACardSyncBetweenItemsAndRetriesIt(t *testing.T) {
	t.Parallel()
	h := newCardHost(t)
	ids := h.seed("alpha", "one", "two")
	held := h.hold(faketasks.OpCreate)
	h.serveCards(nil)
	j := h.queue("sync", `{}`)
	held.awaitEntry(t)
	h.serve.cancel()
	held.open()
	if err := h.serve.wait(); err != nil {
		t.Errorf("err = %v, want nil", err)
	}
	if got := h.stored(j.ID); got.State != taskmanager.JobQueued || !got.StartedAt.IsZero() || got.Report != nil {
		t.Errorf("job = %+v, want it queued again", got)
	}
	if c := created(h.provider); !slices.Equal(c, ids[:1]) {
		t.Errorf("cards created for %v, want only the one in hand", c)
	}

	h.use = h.provider
	h.serveCards(nil)
	got := h.await(j)
	if r := report[cards.SyncReport](t, got); got.State != "done" || r.Created != 1 || r.InSync != 1 {
		t.Errorf("job = %+v with report %+v", got, r)
	}
	h.stop()
}

func TestServeCutsOffACardJobAndRetriesItAfterARestart(t *testing.T) {
	t.Parallel()
	h := newCardHost(t)
	h.seed("alpha", "one")
	held := h.hold(faketasks.OpPreflight)
	h.serveCards(nil, "RALPH_SERVER__SHUTDOWN_TIMEOUT=10ms")
	j := h.queue("sync", `{}`)
	held.awaitEntry(t)
	err := h.serve.stop()
	assertExitOne(t, err)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want the job cut off", err)
	}
	if got := h.stored(j.ID); got.State != taskmanager.JobQueued || got.Error != "" {
		t.Errorf("job = %+v, want it queued again", got)
	}

	h.use = h.provider
	h.serveCards(nil)
	if got := h.await(j); got.State != "done" {
		t.Errorf("job = %+v", got)
	}
	h.stop()
}

// A server that dies leaves its job running, to be taken over once the claim
// expires.
func TestServeRetriesTheCardJobOfADeadServer(t *testing.T) {
	t.Parallel()
	h := newCardHost(t)
	h.seed("alpha", "one")
	st, p := h.alpha()
	j := taskmanager.Job{ProjectID: p.ID, Kind: taskmanager.JobSync}
	if err := st.CreateCardJob(t.Context(), &j); err != nil {
		t.Fatal(err)
	}
	past := time.Now().UTC().Add(-time.Hour)
	if _, ok, err := st.ClaimCardJob(t.Context(), p.ID, past, time.Minute); err != nil || !ok {
		t.Fatalf("claim = %t, %v", ok, err)
	}
	h.serveCards(nil)
	if got := h.await(service.CardJobView{ID: j.ID}); got.State != "done" {
		t.Errorf("job = %+v", got)
	}
	h.stop()
}

func TestServeKeepsARunningCardJobClaimed(t *testing.T) {
	t.Parallel()
	h := newCardHost(t)
	h.seed("alpha", "one")
	held := h.hold(faketasks.OpPreflight)
	h.serveCards(func(b *builder) { b.cardJobLease = 300 * time.Millisecond })
	j := h.queue("sync", `{}`)
	held.awaitEntry(t)

	first := h.stored(j.ID).ClaimedUntil
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	deadline := time.After(waitLimit)
	// Past the first claim, and so renewed.
	for !time.Now().After(first) {
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatal("the first claim did not end")
		}
	}
	if got := h.stored(j.ID); !got.ClaimedUntil.After(first) || got.Attempts != 1 {
		t.Errorf("job = %+v, want its claim renewed", got)
	}
	held.open()
	if got := h.await(j); got.State != "done" {
		t.Errorf("job = %+v", got)
	}
	h.stop()
}

// Deleting the project cancels its running job.
func TestServeCancelsTheCardJobOfADeletedProject(t *testing.T) {
	t.Parallel()
	h := newCardHost(t)
	h.seed("alpha", "one")
	held := h.hold(faketasks.OpPreflight)
	h.serveCards(func(b *builder) { b.cardJobLease = 30 * time.Millisecond }, "RALPH_LOG__LEVEL=debug")
	h.queue("sync", `{}`)
	held.awaitEntry(t)
	h.mustRun("project", "archive", "alpha")
	h.mustRun("project", "delete", "alpha", "--confirm", "alpha")
	h.awaitLog("card job gone or claimed elsewhere", `"project":"alpha"`)
	h.stop()
	if c := created(h.provider); len(c) != 0 {
		t.Errorf("cards created for %v after the delete", c)
	}
}
