package service

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/store"
)

// failReplace performs each ReplaceChunks, then fails, so a missing rollback
// would leave the new chunks stored.
type failReplace struct{ store.Store }

func (f failReplace) InTx(ctx context.Context, fn func(store.Store) error) error {
	return f.Store.InTx(ctx, func(inner store.Store) error { return fn(failReplace{inner}) })
}

func (f failReplace) ReplaceChunks(ctx context.Context, o store.Owner, cs []store.Chunk) error {
	return errors.Join(f.Store.ReplaceChunks(ctx, o, cs), errInjected)
}

func countChunks(t *testing.T, st store.Store, f fixture) map[string]int {
	t.Helper()
	iid, mid, tid, did, pid := f.ids(t)
	return map[string]int{
		"initiative":       len(chunksOf(t, st, domain.KindInitiative, iid)),
		"milestone":        len(chunksOf(t, st, domain.KindMilestone, mid)),
		"task":             len(chunksOf(t, st, domain.KindTask, tid)),
		"document":         len(chunksOf(t, st, domain.KindDocument, did)),
		"project document": len(chunksOf(t, st, domain.KindDocument, pid)),
	}
}

func TestModelChangeMakesEverythingStale(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := newIndexedService(t)
	f := createAll(t, env.svc)
	env.fake.Name = "fake/a"
	if _, err := env.svc.Reindex(ctx, true, nil); err != nil {
		t.Fatal(err)
	}
	before := countChunks(t, env.st, f)

	env.fake.Name = "fake/b"
	if _, err := env.svc.Search(ctx, SearchInput{Query: "index"}); !errors.Is(err, search.ErrNotIndexed) {
		t.Fatalf("search after the model change: err = %v, want ErrNotIndexed", err)
	}
	stale, err := env.st.CountStaleChunks(ctx, env.svc.projectID, "fake/b")
	mustCreate(t, err)
	if stale == 0 {
		t.Fatal("no stale chunks after the model change")
	}

	rep, err := env.svc.Reindex(ctx, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Embedded != stale || rep.Remaining != 0 || rep.Mode != "vector" || rep.Rechunked != 0 {
		t.Errorf("report = %+v, want %d embedded, 0 remaining, vector mode", rep, stale)
	}
	if _, err := env.svc.Search(ctx, SearchInput{Query: "index"}); err != nil {
		t.Errorf("search after reindex: %v", err)
	}
	after := countChunks(t, env.st, f)
	for what, n := range before {
		if after[what] != n {
			t.Errorf("%s chunks = %d, want %d (replaced in place)", what, after[what], n)
		}
	}
	iid, _, _, _, _ := f.ids(t)
	for _, c := range chunksOf(t, env.st, domain.KindInitiative, iid) {
		if c.Model != "fake/b" {
			t.Errorf("chunk model = %q, want fake/b", c.Model)
		}
	}
}

func TestReindexRebuild(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := newIndexedService(t)
	f := createAll(t, env.svc)
	iid, _, _, _, _ := f.ids(t)

	long := strings.Repeat("A sentence about indexing text. ", 40)
	str := func(s string) *string { return &s }
	_, err := env.svc.UpdateInitiative(ctx, iid, InitiativePatch{Brief: str(long)})
	mustCreate(t, err)
	_, err = env.svc.ArchiveInitiative(ctx, iid, DocumentChoice{All: true})
	mustCreate(t, err)
	_, err = env.svc.CreateInitiative(ctx, InitiativeInput{Title: "Second", Brief: long})
	mustCreate(t, err)

	before := countChunks(t, env.st, f)
	env.index.Chunker = search.Chunker{MaxChars: 60, OverlapChars: 5}

	failing := newService(t, failReplace{env.st}, env.svc.projectID)
	failing.index = env.index
	if _, err := failing.Reindex(ctx, true, nil); !errors.Is(err, errInjected) {
		t.Fatalf("Reindex with a failing store: err = %v, want errInjected", err)
	}
	if got := countChunks(t, env.st, f); !equalCounts(got, before) {
		t.Errorf("chunks after a failed rebuild = %v, want %v", got, before)
	}

	rep, err := env.svc.Reindex(ctx, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	owners := 0
	inits, err := env.st.ListInitiatives(ctx, store.InitiativeFilter{ProjectID: env.svc.projectID})
	mustCreate(t, err)
	owners += len(inits)
	ms, err := env.st.ListMilestones(ctx, store.MilestoneFilter{ProjectID: env.svc.projectID})
	mustCreate(t, err)
	owners += len(ms)
	ts, err := env.st.ListTasks(ctx, store.TaskFilter{ProjectID: env.svc.projectID})
	mustCreate(t, err)
	owners += len(ts)
	ds, err := env.st.ListDocuments(ctx, store.DocumentFilter{ProjectID: env.svc.projectID})
	mustCreate(t, err)
	owners += len(ds)
	if rep.Rechunked != owners || rep.Mode != "vector" || rep.Remaining != 0 || rep.Embedded == 0 {
		t.Errorf("report = %+v, want %d rechunked, vector mode, nothing remaining", rep, owners)
	}
	archived := chunksOf(t, env.st, domain.KindInitiative, iid)
	if len(archived) <= before["initiative"] {
		t.Errorf("archived initiative chunks = %d, want more than %d under the smaller MaxChars", len(archived), before["initiative"])
	}
	for _, c := range archived {
		if c.Embedding == nil || c.Model != "fake/bow" {
			t.Errorf("archived chunk %d not embedded", c.Seq)
		}
	}
	after := countChunks(t, env.st, f)
	if after["task"] <= before["task"] && after["document"] <= before["document"] {
		t.Errorf("chunk counts did not follow the new setting: %v -> %v", before, after)
	}
	n, err := env.st.CountStaleChunks(ctx, env.svc.projectID, "fake/bow")
	mustCreate(t, err)
	if n != 0 {
		t.Errorf("stale chunks = %d, want 0", n)
	}
}

func equalCounts(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestReindexKeywordMode(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := newIndexedService(t)
	f := createAll(t, env.svc)
	env.index.Embedder = nil
	before := countChunks(t, env.st, f)
	env.index.Chunker = search.Chunker{MaxChars: 60, OverlapChars: 5}

	rep, err := env.svc.Reindex(ctx, false, nil)
	if err != nil || rep.Mode != "keyword" || rep.Rechunked != 0 || rep.Embedded != 0 {
		t.Errorf("Reindex(false) = %+v, %v", rep, err)
	}
	if got := countChunks(t, env.st, f); !equalCounts(got, before) {
		t.Errorf("Reindex(false) changed chunks: %v -> %v", before, got)
	}

	rep, err = env.svc.Reindex(ctx, true, nil)
	if err != nil || rep.Mode != "keyword" || rep.Rechunked != 5 || rep.Embedded != 0 {
		t.Errorf("Reindex(true) = %+v, %v", rep, err)
	}
	after := countChunks(t, env.st, f)
	if equalCounts(after, before) {
		t.Errorf("Reindex(true) kept the old chunks: %v", after)
	}
}

func TestReindexNotConfigured(t *testing.T) {
	t.Parallel()
	_, err := newService(t, openTestStore(t), 1).Reindex(t.Context(), false, nil)
	if err == nil || !strings.Contains(err.Error(), "search index is not configured") {
		t.Errorf("err = %v", err)
	}
}

func TestReindexReport(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(IndexReport{Rechunked: 1, Embedded: 2, Remaining: 3, Mode: "vector"})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(got))
	for k := range got {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if want := []string{"embedded", "mode", "rechunked", "remaining"}; !slices.Equal(keys, want) {
		t.Errorf("keys = %v, want %v (%s)", keys, want, raw)
	}
	if got["rechunked"] != 1.0 || got["embedded"] != 2.0 || got["remaining"] != 3.0 || got["mode"] != "vector" {
		t.Errorf("values = %v", got)
	}
}
