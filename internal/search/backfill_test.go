package search

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/embed/fake"
	"github.com/bengearig/ralph/internal/store"
)

var errBackfill = errors.New("embedder down")

// stale stores n unembedded chunks for the fixture's document.
func (f fixture) stale(t *testing.T, n int) {
	t.Helper()
	chunks := make([]store.Chunk, n)
	for i := range chunks {
		text := fmt.Sprintf("chunk number %d", i)
		chunks[i] = store.Chunk{InitiativeID: f.init.ID, Seq: i, Text: text, ContentHash: hash(text)}
	}
	if err := f.st.ReplaceChunks(t.Context(), f.owner(), chunks); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) project() int64 { return f.init.ProjectID }

// failOnCall wraps an embedder and fails its nth Embed call.
type failOnCall struct {
	embed.Embedder
	mu    sync.Mutex
	calls int
	n     int
	err   error
}

func (e *failOnCall) Embed(ctx context.Context, p embed.Purpose, texts []string) ([][]float32, error) {
	e.mu.Lock()
	e.calls++
	fail := e.calls == e.n
	e.mu.Unlock()
	if fail {
		return nil, e.err
	}
	return e.Embedder.Embed(ctx, p, texts)
}

func TestBackfillEmbedsAllStale(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.stale(t, 70)
	emb := fake.New()
	ix := &Index{Embedder: emb, Chunker: smallChunker}

	type step struct{ done, total int }
	var steps []step
	res, err := ix.Backfill(t.Context(), f.st, f.project(), 32, func(done, total int) { steps = append(steps, step{done, total}) })
	if err != nil {
		t.Fatal(err)
	}
	if res.Embedded != 70 || res.Remaining != 0 {
		t.Errorf("result = %+v, want 70 embedded and 0 remaining", res)
	}
	if emb.Calls() != 3 {
		t.Errorf("Embed calls = %d, want 3", emb.Calls())
	}
	want := []step{{32, 70}, {64, 70}, {70, 70}}
	if !slices.Equal(steps, want) {
		t.Errorf("progress = %v, want %v", steps, want)
	}
}

func TestBackfillStopsOnFailure(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.stale(t, 70)
	emb := &failOnCall{Embedder: fake.New(), n: 2, err: errBackfill}
	ix := &Index{Embedder: emb, Chunker: smallChunker}

	res, err := ix.Backfill(t.Context(), f.st, f.project(), 32, nil)
	if !errors.Is(err, errBackfill) {
		t.Fatalf("err = %v, want errBackfill", err)
	}
	if res.Embedded != 32 || res.Remaining != 38 {
		t.Errorf("result = %+v, want 32 embedded and 38 remaining", res)
	}

	res, err = ix.Backfill(t.Context(), f.st, f.project(), 32, nil)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if res.Embedded != 38 || res.Remaining != 0 {
		t.Errorf("retry result = %+v, want 38 embedded and 0 remaining", res)
	}
}

func TestBackfillCancel(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.stale(t, 70)
	emb := fake.New()
	ix := &Index{Embedder: emb, Chunker: smallChunker}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	res, err := ix.Backfill(ctx, f.st, f.project(), 32, func(int, int) { cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if res.Embedded != 32 || res.Remaining != 38 {
		t.Errorf("result = %+v, want 32 embedded and 38 remaining", res)
	}
	if emb.Calls() != 1 {
		t.Errorf("Embed calls = %d, want 1", emb.Calls())
	}
}

func TestBackfillNilEmbedder(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.stale(t, 3)
	ix := &Index{Chunker: smallChunker}

	_, err := ix.Backfill(t.Context(), f.st, f.project(), 0, nil)
	if !errors.Is(err, embed.ErrUnavailable) {
		t.Fatalf("err = %v, want embed.ErrUnavailable", err)
	}
	if !strings.Contains(err.Error(), "embeddings.provider") {
		t.Errorf("err = %q, want it to mention embeddings.provider", err)
	}
}

func TestBackfillOnlyThisProject(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.stale(t, 5)

	other := domain.Project{Slug: "other", Name: "Other"}
	if err := f.st.CreateProject(t.Context(), &other); err != nil {
		t.Fatal(err)
	}
	oi := domain.Initiative{ProjectID: other.ID, Slug: "init", Title: "Other"}
	if err := f.st.CreateInitiative(t.Context(), &oi); err != nil {
		t.Fatal(err)
	}
	od := domain.Document{ProjectID: other.ID, InitiativeID: &oi.ID, Kind: domain.DocDesign, Slug: "d", Title: "D", Body: "b"}
	if err := f.st.CreateDocument(t.Context(), &od); err != nil {
		t.Fatal(err)
	}
	secret := "secret text of another project"
	err := f.st.ReplaceChunks(t.Context(), store.Owner{Kind: domain.KindDocument, ID: od.ID},
		[]store.Chunk{{InitiativeID: oi.ID, Text: secret, ContentHash: hash(secret)}})
	if err != nil {
		t.Fatal(err)
	}

	emb := &recordingEmbedder{Embedder: fake.New()}
	ix := &Index{Embedder: emb, Chunker: smallChunker}
	res, err := ix.Backfill(t.Context(), f.st, f.project(), 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Embedded != 5 || res.Remaining != 0 {
		t.Errorf("result = %+v, want 5 embedded and 0 remaining", res)
	}
	if slices.Contains(emb.texts, secret) {
		t.Error("a chunk of another project was sent to the embedder")
	}
	n, err := f.st.CountStaleChunks(t.Context(), other.ID, emb.Model())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("other project stale chunks = %d, want 1", n)
	}
}

type recordingEmbedder struct {
	embed.Embedder
	mu    sync.Mutex
	texts []string
}

func (e *recordingEmbedder) Embed(ctx context.Context, p embed.Purpose, texts []string) ([][]float32, error) {
	e.mu.Lock()
	e.texts = append(e.texts, texts...)
	e.mu.Unlock()
	return e.Embedder.Embed(ctx, p, texts)
}
