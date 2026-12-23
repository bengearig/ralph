package cli

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

// indexed is a project's indexable owners, written without an embedder.
type indexed struct {
	project int64
	owners  []store.Owner
}

func (h *hosted) content(st store.Store, slug string) indexed {
	h.t.Helper()
	ctx := h.t.Context()
	p, err := st.GetProjectBySlug(ctx, slug)
	if err != nil {
		h.t.Fatal(err)
	}
	loaded, err := config.Load(config.Sources{Environ: []string{"RALPH_EMBEDDINGS__PROVIDER=none"}})
	if err != nil {
		h.t.Fatal(err)
	}
	svc, err := appservice.NewFactory(st, loaded.Config, nil).Service(p.ID, domain.Principal{})
	if err != nil {
		h.t.Fatal(err)
	}
	owner := func(kind domain.Kind, id string, err error) store.Owner {
		h.t.Helper()
		if err != nil {
			h.t.Fatal(err)
		}
		n, err := domain.ParseID(kind, id)
		if err != nil {
			h.t.Fatal(err)
		}
		return store.Owner{Kind: kind, ID: n}
	}
	in, err := svc.CreateInitiative(ctx, service.InitiativeInput{Title: slug + " initiative"})
	io := owner(domain.KindInitiative, in.ID, err)
	m, err := svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: io.ID, Title: slug + " milestone"})
	mo := owner(domain.KindMilestone, m.ID, err)
	task, err := svc.CreateTask(ctx, service.TaskInput{MilestoneID: mo.ID, Title: slug + " task"})
	to := owner(domain.KindTask, task.ID, err)
	doc, err := svc.CreateDocument(ctx, service.DocumentInput{Title: slug + " document", Kind: domain.DocNote, Body: "words"})
	do := owner(domain.KindDocument, doc.ID, err)
	return indexed{project: p.ID, owners: []store.Owner{io, mo, to, do}}
}

func queueLength(t *testing.T, st store.Store, project int64) int {
	t.Helper()
	n, err := st.CountIndexQueue(t.Context(), project)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func chunks(t *testing.T, st store.Store, o store.Owner) []store.Chunk {
	t.Helper()
	cs, err := st.OwnerChunks(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

func TestServerReindexQueuesForTheServer(t *testing.T) {
	t.Parallel()
	embedder := newEmbedServer(t)
	h := newHosted(t)
	h.project("alpha")
	h.project("beta")
	st := h.open()
	alpha, beta := h.content(st, "alpha"), h.content(st, "beta")
	// A damaged index, which a rebuild repairs.
	if err := st.ReplaceChunks(t.Context(), alpha.owners[3], nil); err != nil {
		t.Fatal(err)
	}
	h.rt.Environ = []string{"RALPH_EMBEDDINGS__PROVIDER=ollama", "RALPH_EMBEDDINGS__OLLAMA__BASE_URL=" + embedder.URL}

	var reports []reindexReport
	h.mustJSON(&reports, "reindex", "alpha")
	want := reindexReport{Project: "alpha", QueueReport: service.QueueReport{Rechunked: 4, Queued: 4}}
	if len(reports) != 1 || reports[0] != want {
		t.Errorf("reindex alpha = %+v, want %+v", reports, want)
	}
	if a, b := queueLength(t, st, alpha.project), queueLength(t, st, beta.project); a != 4 || b != 0 {
		t.Errorf("queued = %d and %d, want 4 and 0", a, b)
	}
	if len(chunks(t, st, alpha.owners[3])) == 0 {
		t.Error("the document's chunks were not rebuilt")
	}

	// A row waiting for a retry is made due.
	items, err := st.ListIndexItems(t.Context(), alpha.project, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FailIndexItem(t.Context(), items[0].ID, "down", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	out := h.mustRun("reindex", "--all")
	for _, row := range []string{"alpha", "beta"} {
		if !strings.Contains(out, row) {
			t.Errorf("reindex --all = %q, want a row for %s", out, row)
		}
	}
	for _, p := range []indexed{alpha, beta} {
		items, err := st.ListIndexItems(t.Context(), p.project, false, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 4 {
			t.Errorf("project %d: %d queued, want 4", p.project, len(items))
		}
		for _, it := range items {
			if it.LastError != "" || it.NextAttemptAt.After(time.Now()) {
				t.Errorf("item %+v is not due afresh", it)
			}
		}
	}
	if n := embedder.requests.Load(); n != 0 {
		t.Errorf("reindex made %d embedding requests, want none", n)
	}

	h.start(nil)
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	deadline := time.After(waitLimit)
	for queueLength(t, st, alpha.project)+queueLength(t, st, beta.project) != 0 {
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatalf("the queue did not drain:\n%s", h.serve.log)
		}
	}
	h.stop()
	for _, p := range []indexed{alpha, beta} {
		for _, o := range p.owners {
			cs := chunks(t, st, o)
			if len(cs) == 0 {
				t.Errorf("%+v has no chunks", o)
			}
			for _, c := range cs {
				if c.Embedding == nil {
					t.Errorf("%+v is not embedded", o)
				}
			}
		}
	}
}

func TestServerReindexWithoutAnEmbedder(t *testing.T) {
	t.Parallel()
	h := newHosted(t)
	h.project("alpha")
	st := h.open()
	alpha := h.content(st, "alpha")
	if err := st.ReplaceChunks(t.Context(), alpha.owners[3], nil); err != nil {
		t.Fatal(err)
	}
	h.mustRun("project", "archive", "alpha")

	var reports []reindexReport
	h.mustJSON(&reports, "reindex", "alpha")
	want := reindexReport{Project: "alpha", QueueReport: service.QueueReport{Rechunked: 4}}
	if len(reports) != 1 || reports[0] != want {
		t.Errorf("reindex = %+v, want %+v", reports, want)
	}
	if !strings.Contains(h.errOut, "embeddings are off") {
		t.Errorf("stderr = %q, want it to say embeddings are off", h.errOut)
	}
	if n := queueLength(t, st, alpha.project); n != 0 {
		t.Errorf("%d queued, want none", n)
	}
	if len(chunks(t, st, alpha.owners[3])) == 0 {
		t.Error("the document's chunks were not rebuilt")
	}
}

func TestServerReindexArguments(t *testing.T) {
	t.Parallel()
	h := newHosted(t)

	var reports []reindexReport
	h.mustJSON(&reports, "reindex", "--all")
	if reports == nil || len(reports) != 0 {
		t.Errorf("reindex of no project = %#v, want an empty list", reports)
	}

	err := h.run("reindex", "nope")
	assertExitOne(t, err)
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown slug: err = %v, want ErrNotFound", err)
	}
	for _, args := range [][]string{{"reindex"}, {"reindex", "nope", "--all"}} {
		err := h.run(args...)
		assertExitOne(t, err)
		if !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%v: err = %v, want ErrInvalid", args, err)
		}
	}
}
