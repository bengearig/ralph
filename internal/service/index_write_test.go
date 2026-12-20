package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

var errEmbed = errors.New("embedder down")

func idOf(t *testing.T, kind domain.Kind, display string) int64 {
	t.Helper()
	id, err := domain.ParseID(kind, display)
	if err != nil {
		t.Fatalf("ParseID(%q): %v", display, err)
	}
	return id
}

func chunksOf(t *testing.T, st store.Store, kind domain.Kind, id int64) []store.Chunk {
	t.Helper()
	cs, err := st.OwnerChunks(t.Context(), store.Owner{Kind: kind, ID: id})
	if err != nil {
		t.Fatalf("OwnerChunks: %v", err)
	}
	return cs
}

func chunkText(cs []store.Chunk) string {
	var parts []string
	for _, c := range cs {
		parts = append(parts, c.Text)
	}
	return strings.Join(parts, "\n")
}

func requireEmbedded(t *testing.T, what string, cs []store.Chunk, initiativeID int64) {
	t.Helper()
	if len(cs) == 0 {
		t.Fatalf("%s has no chunks", what)
	}
	for _, c := range cs {
		if c.Embedding == nil || c.Model != "fake/bow" {
			t.Errorf("%s chunk %d: model %q, embedded %v; want embedded with fake/bow", what, c.Seq, c.Model, c.Embedding != nil)
		}
		if c.InitiativeID != initiativeID {
			t.Errorf("%s chunk %d InitiativeID = %d, want %d", what, c.Seq, c.InitiativeID, initiativeID)
		}
	}
}

type fixture struct {
	initiative InitiativeView
	milestone  MilestoneView
	task       TaskView
	initDoc    DocumentView
	projectDoc DocumentView
}

func (f fixture) ids(t *testing.T) (initiative, milestone, task, initDoc, projectDoc int64) {
	t.Helper()
	return idOf(t, domain.KindInitiative, f.initiative.ID), idOf(t, domain.KindMilestone, f.milestone.ID),
		idOf(t, domain.KindTask, f.task.ID), idOf(t, domain.KindDocument, f.initDoc.ID), idOf(t, domain.KindDocument, f.projectDoc.ID)
}

func createAll(t *testing.T, svc *Service) fixture {
	t.Helper()
	ctx := t.Context()
	var f fixture
	var err error
	f.initiative, err = svc.CreateInitiative(ctx, InitiativeInput{Title: "Search", Brief: "Build semantic search"})
	mustCreate(t, err)
	iid := idOf(t, domain.KindInitiative, f.initiative.ID)
	f.milestone, err = svc.CreateMilestone(ctx, MilestoneInput{InitiativeID: iid, Title: "Index", Description: "Chunk and embed text"})
	mustCreate(t, err)
	f.task, err = svc.CreateTask(ctx, TaskInput{
		MilestoneID: idOf(t, domain.KindMilestone, f.milestone.ID), Title: "Chunk writes",
		Description: "Index every resource", AcceptanceCriteria: "Chunks exist after a write",
	})
	mustCreate(t, err)
	f.initDoc, err = svc.CreateDocument(ctx, DocumentInput{InitiativeID: iid, Kind: domain.DocDesign, Title: "Design", Body: "How the index works"})
	mustCreate(t, err)
	f.projectDoc, err = svc.CreateDocument(ctx, DocumentInput{Kind: domain.DocReference, Title: "Reference", Body: "Project wide notes"})
	mustCreate(t, err)
	return f
}

func TestWritesChunkAndEmbed(t *testing.T) {
	t.Parallel()
	env := newIndexedService(t)
	f := createAll(t, env.svc)
	iid, mid, tid, did, pid := f.ids(t)
	env.drain(t)
	requireEmbedded(t, "initiative", chunksOf(t, env.st, domain.KindInitiative, iid), iid)
	requireEmbedded(t, "milestone", chunksOf(t, env.st, domain.KindMilestone, mid), iid)
	taskChunks := chunksOf(t, env.st, domain.KindTask, tid)
	requireEmbedded(t, "task", taskChunks, iid)
	if !strings.Contains(chunkText(taskChunks), "Acceptance criteria") {
		t.Errorf("task chunks %q lack the Acceptance criteria heading", chunkText(taskChunks))
	}
	requireEmbedded(t, "initiative document", chunksOf(t, env.st, domain.KindDocument, did), iid)
	requireEmbedded(t, "project document", chunksOf(t, env.st, domain.KindDocument, pid), 0)
}

func TestUpdatesRechunk(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := newIndexedService(t)
	f := createAll(t, env.svc)
	iid, mid, tid, did, _ := f.ids(t)

	str := func(s string) *string { return &s }
	_, err := env.svc.UpdateInitiative(ctx, iid, InitiativePatch{Brief: str("A wholly new brief about zebras")})
	mustCreate(t, err)
	_, err = env.svc.UpdateMilestone(ctx, mid, MilestonePatch{Description: str("A wholly new description about giraffes")})
	mustCreate(t, err)
	_, err = env.svc.UpdateTask(ctx, tid, TaskPatch{AcceptanceCriteria: str("Criteria about hippos")})
	mustCreate(t, err)
	_, err = env.svc.UpdateDocument(ctx, did, DocumentPatch{Body: str("A body about rhinos")})
	mustCreate(t, err)
	env.drain(t)

	for _, c := range []struct {
		kind domain.Kind
		id   int64
		want string
	}{
		{domain.KindInitiative, iid, "zebras"}, {domain.KindMilestone, mid, "giraffes"},
		{domain.KindTask, tid, "hippos"}, {domain.KindDocument, did, "rhinos"},
	} {
		cs := chunksOf(t, env.st, c.kind, c.id)
		if !strings.Contains(chunkText(cs), c.want) {
			t.Errorf("%s chunks %q lack %q", c.kind, chunkText(cs), c.want)
		}
		requireEmbedded(t, string(c.kind), cs, iid)
	}

	before := chunksOf(t, env.st, domain.KindTask, tid)
	calls := env.fake.Calls()
	pos := 5
	_, err = env.svc.UpdateTask(ctx, tid, TaskPatch{Position: &pos})
	mustCreate(t, err)
	_, err = env.svc.SetTaskStatus(ctx, tid, domain.StatusProposed, "")
	if err != nil && !errors.Is(err, domain.ErrInvalid) {
		t.Fatal(err)
	}
	after := chunksOf(t, env.st, domain.KindTask, tid)
	if env.fake.Calls() != calls {
		t.Errorf("embedder calls = %d, want %d unchanged", env.fake.Calls(), calls)
	}
	if chunkText(before) != chunkText(after) || len(before) != len(after) {
		t.Errorf("task chunks changed: %q -> %q", chunkText(before), chunkText(after))
	}
}

func TestUnchangedChunksKeepEmbeddings(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := newIndexedService(t)
	section := func(name, word string) string {
		return "## " + name + "\n\n" + strings.Repeat(word+" ", 22)
	}
	body := strings.Join([]string{section("One", "alpha"), section("Two", "beta"), section("Three", "gamma")}, "\n\n")
	d, err := env.svc.CreateDocument(ctx, DocumentInput{Kind: domain.DocDesign, Title: "Doc", Body: body})
	mustCreate(t, err)
	env.drain(t)
	id := idOf(t, domain.KindDocument, d.ID)
	before := chunksOf(t, env.st, domain.KindDocument, id)
	if len(before) < 3 {
		t.Fatalf("got %d chunks, want at least 3 for the test to mean something", len(before))
	}
	seen := map[string]bool{}
	for _, c := range before {
		seen[c.Text] = true
	}

	env.fake.FailWith(errEmbed)
	changed := strings.Join([]string{section("One", "alpha"), section("Two", "delta"), section("Three", "gamma")}, "\n\n")
	if _, err := env.svc.UpdateDocument(ctx, id, DocumentPatch{Body: &changed}); err != nil {
		t.Fatalf("UpdateDocument with a failing embedder: %v", err)
	}
	want := 0
	for _, c := range chunksOf(t, env.st, domain.KindDocument, id) {
		if !seen[c.Text] {
			want++
		}
	}
	if want == 0 {
		t.Fatal("the update changed no chunk")
	}
	got, err := env.st.CountStaleChunks(ctx, env.svc.projectID, "fake/bow")
	mustCreate(t, err)
	if got != want {
		t.Errorf("CountStaleChunks = %d, want %d", got, want)
	}
}

func TestWriteSucceedsWhenEmbedderDown(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := newIndexedService(t)
	env.fake.FailWith(errEmbed)
	str := func(s string) *string { return &s }

	f := createAll(t, env.svc)
	iid, mid, tid, did, _ := f.ids(t)
	_, err := env.svc.UpdateInitiative(ctx, iid, InitiativePatch{Brief: str("changed brief")})
	mustCreate(t, err)
	_, err = env.svc.UpdateMilestone(ctx, mid, MilestonePatch{Description: str("changed description")})
	mustCreate(t, err)
	_, err = env.svc.UpdateTask(ctx, tid, TaskPatch{Description: str("changed description")})
	mustCreate(t, err)
	_, err = env.svc.UpdateDocument(ctx, did, DocumentPatch{Body: str("changed body")})
	mustCreate(t, err)

	if got := env.fake.Calls(); got != 0 {
		t.Errorf("embedder calls during the writes = %d, want 0", got)
	}
	if strings.Contains(env.log.String(), "embedding failed") {
		t.Errorf("a write logged an embedding failure:\n%s", env.log.String())
	}
	owners := map[store.Owner]bool{}
	for _, it := range queuedItems(t, env) {
		owners[it.Owner] = true
	}
	for _, c := range []struct {
		kind domain.Kind
		id   int64
	}{{domain.KindInitiative, iid}, {domain.KindMilestone, mid}, {domain.KindTask, tid}, {domain.KindDocument, did}} {
		cs := chunksOf(t, env.st, c.kind, c.id)
		if len(cs) == 0 {
			t.Errorf("%s has no chunks", c.kind)
		}
		for _, ch := range cs {
			if ch.Embedding != nil {
				t.Errorf("%s chunk %d is embedded", c.kind, ch.Seq)
			}
		}
		if !owners[store.Owner{Kind: c.kind, ID: c.id}] {
			t.Errorf("%s is not queued in the inbox", c.kind)
		}
	}

	for _, v := range []any{f.initiative, f.milestone, f.task, f.initDoc} {
		raw, err := json.Marshal(v)
		mustCreate(t, err)
		if strings.Contains(string(raw), "warning") {
			t.Errorf("view JSON %s carries a warning", raw)
		}
	}
}

type failChunks struct {
	store.Store
	fail *atomic.Bool
}

var errChunks = errors.New("chunk store down")

func (f failChunks) ReplaceChunks(ctx context.Context, o store.Owner, cs []store.Chunk) error {
	if f.fail.Load() {
		return errChunks
	}
	return f.Store.ReplaceChunks(ctx, o, cs)
}

func (f failChunks) InTx(ctx context.Context, fn func(store.Store) error) error {
	return f.Store.InTx(ctx, func(st store.Store) error { return fn(failChunks{st, f.fail}) })
}

func TestChunkFailureRollsBack(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var fail atomic.Bool
	env := newIndexedServiceOver(t, failChunks{Store: openTestStore(t), fail: &fail})
	f := createAll(t, env.svc)
	_, mid, _, did, _ := f.ids(t)

	fail.Store(true)
	_, err := env.svc.CreateTask(ctx, TaskInput{MilestoneID: mid, Title: "Doomed"})
	if !errors.Is(err, errChunks) {
		t.Fatalf("CreateTask error = %v, want errChunks", err)
	}
	tasks, err := env.svc.ListTasks(ctx, TaskFilter{MilestoneID: mid})
	mustCreate(t, err)
	if len(tasks) != 1 {
		t.Errorf("milestone has %d tasks, want only the first", len(tasks))
	}

	body := "changed body"
	if _, err := env.svc.UpdateDocument(ctx, did, DocumentPatch{Body: &body}); !errors.Is(err, errChunks) {
		t.Fatalf("UpdateDocument error = %v, want errChunks", err)
	}
	got, err := env.svc.GetDocument(ctx, did)
	mustCreate(t, err)
	if got.Body != "How the index works" {
		t.Errorf("body = %q, want it unchanged", got.Body)
	}
}

func TestPromoteReturnReindex(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := newIndexedService(t)
	f := createAll(t, env.svc)
	iid, _, _, did, _ := f.ids(t)

	env.drain(t)
	if _, err := env.svc.PromoteDocument(ctx, did, ""); err != nil {
		t.Fatal(err)
	}
	env.drain(t)
	requireEmbedded(t, "promoted document", chunksOf(t, env.st, domain.KindDocument, did), 0)
	if _, err := env.svc.ReturnDocument(ctx, did, ""); err != nil {
		t.Fatal(err)
	}
	env.drain(t)
	requireEmbedded(t, "returned document", chunksOf(t, env.st, domain.KindDocument, did), iid)
}

func TestArchiveKeepsEmbeddingsOfPromotedDocuments(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := newIndexedService(t)
	ini, err := env.svc.CreateInitiative(ctx, InitiativeInput{Title: "Archive me"})
	mustCreate(t, err)
	iid := idOf(t, domain.KindInitiative, ini.ID)
	var docs []int64
	for _, title := range []string{"First", "Second"} {
		d, err := env.svc.CreateDocument(ctx, DocumentInput{InitiativeID: iid, Kind: domain.DocDesign, Title: title, Body: title + " body"})
		mustCreate(t, err)
		docs = append(docs, idOf(t, domain.KindDocument, d.ID))
	}
	env.drain(t)
	calls := env.fake.Calls()

	view, err := env.svc.ArchiveInitiative(ctx, iid, DocumentChoice{All: true})
	if err != nil {
		t.Fatalf("ArchiveInitiative: %v", err)
	}
	if view.ArchivedAt == "" || len(view.PromotedDocuments) != len(docs) {
		t.Fatalf("view = %+v, want archived with %d promoted documents", view, len(docs))
	}
	if got := env.fake.Calls() - calls; got != 0 {
		t.Errorf("Embed calls during archive = %d, want 0", got)
	}
	for _, id := range docs {
		requireEmbedded(t, "promoted document", chunksOf(t, env.st, domain.KindDocument, id), 0)
	}
	if got := queueLen(t, env); got != 0 {
		t.Errorf("queue after archive = %d, want 0 for unchanged chunks", got)
	}
}

func TestNilIndex(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openTestStore(t)
	svc := newService(t, st, mustProject(t, st))
	f := createAll(t, svc)
	iid, mid, tid, did, pid := f.ids(t)
	body := "new"
	if _, err := svc.UpdateDocument(ctx, did, DocumentPatch{Body: &body}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PromoteDocument(ctx, did, ""); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		kind domain.Kind
		id   int64
	}{{domain.KindInitiative, iid}, {domain.KindMilestone, mid}, {domain.KindTask, tid}, {domain.KindDocument, did}, {domain.KindDocument, pid}} {
		if cs := chunksOf(t, st, c.kind, c.id); len(cs) != 0 {
			t.Errorf("%s has %d chunks without an index", c.kind, len(cs))
		}
	}
}

func mustProject(t *testing.T, st store.Store) int64 {
	t.Helper()
	implicit, err := store.EnsureImplicitProject(t.Context(), st, "Project")
	if err != nil {
		t.Fatal(err)
	}
	return implicit.Project.ID
}

func TestDeleteRemovesChunks(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := newIndexedService(t)
	f := createAll(t, env.svc)
	iid, _, tid, _, pid := f.ids(t)

	if _, err := env.svc.DeleteDocument(ctx, pid); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.DeleteTask(ctx, tid, true); err != nil {
		t.Fatal(err)
	}
	if got := chunksOf(t, env.st, domain.KindDocument, pid); len(got) != 0 {
		t.Errorf("deleted document has %d chunks", len(got))
	}
	if got := chunksOf(t, env.st, domain.KindTask, tid); len(got) != 0 {
		t.Errorf("deleted task has %d chunks", len(got))
	}

	_, mid, _, did, _ := f.ids(t)
	if _, err := env.svc.DeleteInitiative(ctx, iid, true); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		kind domain.Kind
		id   int64
	}{{domain.KindInitiative, iid}, {domain.KindMilestone, mid}, {domain.KindDocument, did}} {
		if got := chunksOf(t, env.st, c.kind, c.id); len(got) != 0 {
			t.Errorf("deleted %s has %d chunks", c.kind, len(got))
		}
	}
}
