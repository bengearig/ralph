package search

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/embed/fake"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

type fixture struct {
	st   store.Store
	init domain.Initiative
	doc  domain.Document
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	ctx := t.Context()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "ralph.db"), sqlite.WithoutSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	implicit, err := store.EnsureImplicitProject(ctx, st, "Project")
	if err != nil {
		t.Fatal(err)
	}
	f := fixture{st: st}
	f.init = domain.Initiative{ProjectID: implicit.Project.ID, Slug: "init", Title: "Initiative"}
	if err := st.CreateInitiative(ctx, &f.init); err != nil {
		t.Fatal(err)
	}
	f.doc = domain.Document{ProjectID: implicit.Project.ID, InitiativeID: &f.init.ID, Kind: domain.DocDesign, Slug: "design", Title: "Design", Body: "body"}
	if err := st.CreateDocument(ctx, &f.doc); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f fixture) owner() store.Owner { return store.Owner{Kind: domain.KindDocument, ID: f.doc.ID} }

func (f fixture) item(body string) Item {
	return Item{Owner: f.owner(), InitiativeID: f.init.ID, Title: "Design", Body: body}
}

func docSections(words ...string) string {
	parts := make([]string, len(words))
	for i, w := range words {
		parts[i] = fmt.Sprintf("# Section %s\n%s", w, strings.Repeat(w+" ", 8))
	}
	return strings.Join(parts, "\n\n")
}

var smallChunker = Chunker{MaxChars: 90, OverlapChars: 10}

func chunksOf(t *testing.T, f fixture) []store.Chunk {
	t.Helper()
	got, err := f.st.OwnerChunks(t.Context(), f.owner())
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestChunkStoresChunks(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ix := &Index{Chunker: smallChunker}
	ctx := t.Context()

	n, err := ix.Chunk(ctx, f.st, f.item(docSections("alpha", "beta", "gamma")))
	if err != nil {
		t.Fatal(err)
	}
	got := chunksOf(t, f)
	if n < 3 || n != len(got) {
		t.Fatalf("Chunk returned %d, stored %d", n, len(got))
	}
	for i, c := range got {
		sum := sha256.Sum256([]byte(c.Text))
		if c.Seq != i || c.ContentHash != hex.EncodeToString(sum[:]) || c.Owner != f.owner() || c.InitiativeID != f.init.ID {
			t.Errorf("chunk %d = %+v", i, c)
		}
	}

	n, err = ix.Chunk(ctx, f.st, f.item(docSections("delta")))
	if err != nil {
		t.Fatal(err)
	}
	got = chunksOf(t, f)
	if n != len(got) || n == 0 {
		t.Fatalf("second Chunk returned %d, stored %d", n, len(got))
	}
	for _, c := range got {
		if strings.Contains(c.Text, "alpha") || !strings.Contains(c.Text, "delta") {
			t.Errorf("stale text kept: %q", c.Text)
		}
	}

	n, err = ix.Chunk(ctx, f.st, Item{Owner: f.owner(), InitiativeID: f.init.ID})
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 || len(chunksOf(t, f)) != 0 {
		t.Errorf("empty item: returned %d, stored %d", n, len(chunksOf(t, f)))
	}
}

func TestChunkInsideTransaction(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ix := &Index{Chunker: smallChunker}
	ctx := t.Context()

	if _, err := ix.Chunk(ctx, f.st, f.item(docSections("alpha", "beta"))); err != nil {
		t.Fatal(err)
	}
	before := chunksOf(t, f)

	boom := errors.New("boom")
	err := f.st.InTx(ctx, func(tx store.Store) error {
		if _, err := ix.Chunk(ctx, tx, f.item(docSections("gamma"))); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("InTx = %v", err)
	}
	if after := chunksOf(t, f); !slices.EqualFunc(before, after, func(a, b store.Chunk) bool {
		return a.ID == b.ID && a.Text == b.Text && a.ContentHash == b.ContentHash
	}) {
		t.Errorf("chunks changed: before %+v after %+v", before, after)
	}
}

func TestEmbedOwnerEmbedsStaleChunks(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	fk := fake.New()
	ix := &Index{Embedder: fk, Chunker: smallChunker}
	ctx := t.Context()

	n, err := ix.Chunk(ctx, f.st, f.item(docSections("alpha", "beta", "gamma")))
	if err != nil {
		t.Fatal(err)
	}
	got, err := ix.EmbedOwner(ctx, f.st, f.owner())
	if err != nil {
		t.Fatal(err)
	}
	if got != n {
		t.Errorf("EmbedOwner = %d, want %d", got, n)
	}
	for _, c := range chunksOf(t, f) {
		if len(c.Embedding) == 0 || c.Model != "fake/bow" {
			t.Errorf("chunk %d: model %q, %d dims", c.Seq, c.Model, len(c.Embedding))
		}
	}
	if fk.Calls() != 1 || !slices.Equal(fk.Purposes(), []embed.Purpose{embed.Document}) {
		t.Errorf("calls = %d, purposes = %v", fk.Calls(), fk.Purposes())
	}

	got, err = ix.EmbedOwner(ctx, f.st, f.owner())
	if err != nil || got != 0 || fk.Calls() != 1 {
		t.Errorf("second EmbedOwner = %d, %v, calls %d", got, err, fk.Calls())
	}
}

func TestEmbedOwnerKeepsUnchangedChunks(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ix := &Index{Embedder: fake.New(), Chunker: smallChunker}
	ctx := t.Context()

	if _, err := ix.Chunk(ctx, f.st, f.item(docSections("alpha", "beta", "gamma"))); err != nil {
		t.Fatal(err)
	}
	if _, err := ix.EmbedOwner(ctx, f.st, f.owner()); err != nil {
		t.Fatal(err)
	}
	if _, err := ix.Chunk(ctx, f.st, f.item(docSections("alpha", "changed", "gamma"))); err != nil {
		t.Fatal(err)
	}
	var stale int
	for _, c := range chunksOf(t, f) {
		if c.Embedding == nil {
			stale++
			if !strings.Contains(c.Text, "changed") {
				t.Errorf("unexpected stale chunk %q", c.Text)
			}
		}
	}
	if stale != 1 {
		t.Fatalf("stale = %d, want 1", stale)
	}
	got, err := ix.EmbedOwner(ctx, f.st, f.owner())
	if err != nil || got != 1 {
		t.Errorf("EmbedOwner = %d, %v", got, err)
	}
}

func TestEmbedOwnerModelChange(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	fk := fake.New()
	fk.Name = "fake/a"
	ix := &Index{Embedder: fk, Chunker: smallChunker}
	ctx := t.Context()

	n, err := ix.Chunk(ctx, f.st, f.item(docSections("alpha", "beta", "gamma")))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ix.EmbedOwner(ctx, f.st, f.owner()); err != nil || got != n {
		t.Fatalf("first EmbedOwner = %d, %v", got, err)
	}
	fk.Name = "fake/b"
	if ix.Model() != "fake/b" {
		t.Errorf("Model = %q", ix.Model())
	}
	if got, err := ix.EmbedOwner(ctx, f.st, f.owner()); err != nil || got != n {
		t.Fatalf("second EmbedOwner = %d, %v", got, err)
	}
	for _, c := range chunksOf(t, f) {
		if c.Model != "fake/b" {
			t.Errorf("chunk %d model %q", c.Seq, c.Model)
		}
	}
}

type shortEmbedder struct{ embed.Embedder }

func (s shortEmbedder) Embed(ctx context.Context, p embed.Purpose, texts []string) ([][]float32, error) {
	v, err := s.Embedder.Embed(ctx, p, texts)
	if err != nil || len(v) == 0 {
		return v, err
	}
	return v[:len(v)-1], nil
}

func TestEmbedOwnerFailure(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	fk := fake.New()
	ix := &Index{Embedder: fk, Chunker: smallChunker}
	ctx := t.Context()

	n, err := ix.Chunk(ctx, f.st, f.item(docSections("alpha", "beta", "gamma")))
	if err != nil {
		t.Fatal(err)
	}
	unembedded := func() bool {
		for _, c := range chunksOf(t, f) {
			if c.Embedding != nil || c.Model != "" {
				return false
			}
		}
		return true
	}

	down := errors.New("down")
	fk.FailWith(down)
	got, err := ix.EmbedOwner(ctx, f.st, f.owner())
	if !errors.Is(err, down) || got != 0 {
		t.Fatalf("EmbedOwner = %d, %v", got, err)
	}
	if !unembedded() {
		t.Error("chunks stored despite failure")
	}

	fk.FailWith(nil)
	if got, err := ix.EmbedOwner(ctx, f.st, f.owner()); err != nil || got != n {
		t.Fatalf("retry = %d, %v", got, err)
	}

	if _, err := ix.Chunk(ctx, f.st, f.item(docSections("delta", "epsilon"))); err != nil {
		t.Fatal(err)
	}
	short := &Index{Embedder: shortEmbedder{fk}, Chunker: smallChunker}
	if got, err := short.EmbedOwner(ctx, f.st, f.owner()); err == nil || got != 0 {
		t.Fatalf("mismatch = %d, %v", got, err)
	}
	for _, c := range chunksOf(t, f) {
		if c.Embedding != nil {
			t.Errorf("chunk %d embedded despite mismatch", c.Seq)
		}
	}
}

type blockingEmbedder struct{ embed.Embedder }

func (blockingEmbedder) Embed(ctx context.Context, _ embed.Purpose, _ []string) ([][]float32, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestEmbedOwnerTimeout(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ix := &Index{Embedder: blockingEmbedder{fake.New()}, Chunker: smallChunker, Timeout: 50 * time.Millisecond}
	ctx := t.Context()

	if _, err := ix.Chunk(ctx, f.st, f.item("some text")); err != nil {
		t.Fatal(err)
	}
	got, err := ix.EmbedOwner(ctx, f.st, f.owner())
	if !errors.Is(err, context.DeadlineExceeded) || got != 0 {
		t.Errorf("EmbedOwner = %d, %v", got, err)
	}
}

// batchRecorder keeps the context and texts of each Embed call.
type batchRecorder struct {
	embed.Embedder
	ctxs  []context.Context
	texts [][]string
	// earlierLive is set when a call starts before an earlier context is done.
	earlierLive bool
}

func (r *batchRecorder) Embed(ctx context.Context, p embed.Purpose, texts []string) ([][]float32, error) {
	for _, c := range r.ctxs {
		r.earlierLive = r.earlierLive || c.Err() == nil
	}
	r.ctxs = append(r.ctxs, ctx)
	r.texts = append(r.texts, slices.Clone(texts))
	return r.Embedder.Embed(ctx, p, texts)
}

func TestEmbedOwnerBatches(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	const n = 2*defaultBackfillBatch + 6
	f.stale(t, n)
	rec := &batchRecorder{Embedder: fake.New()}
	ix := &Index{Embedder: rec, Chunker: smallChunker, Timeout: time.Minute}

	got, err := ix.EmbedOwner(t.Context(), f.st, f.owner())
	if err != nil || got != n {
		t.Fatalf("EmbedOwner = %d, %v", got, err)
	}
	var sizes []int
	for _, texts := range rec.texts {
		sizes = append(sizes, len(texts))
	}
	if want := []int{defaultBackfillBatch, defaultBackfillBatch, 6}; !slices.Equal(sizes, want) {
		t.Errorf("batch sizes = %v, want %v", sizes, want)
	}
	for i, ctx := range rec.ctxs {
		if _, ok := ctx.Deadline(); !ok {
			t.Errorf("call %d has no deadline", i)
		}
	}
	if rec.earlierLive {
		t.Error("calls shared a time limit")
	}
	for _, c := range chunksOf(t, f) {
		if c.Embedding == nil || c.Model != "fake/bow" {
			t.Errorf("chunk %d not embedded", c.Seq)
		}
	}
}

func TestEmbedOwnerKeepsEarlierBatches(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	const n = 2*defaultBackfillBatch + 6
	f.stale(t, n)
	rec := &batchRecorder{Embedder: fake.New()}
	ix := &Index{Embedder: &failOnCall{Embedder: rec, n: 2, err: errBackfill}, Chunker: smallChunker}
	ctx := t.Context()

	got, err := ix.EmbedOwner(ctx, f.st, f.owner())
	if !errors.Is(err, errBackfill) || err.Error() != errBackfill.Error() || got != defaultBackfillBatch {
		t.Fatalf("EmbedOwner = %d, %v", got, err)
	}
	var rest []string
	for i, c := range chunksOf(t, f) {
		if stored := c.Embedding != nil; stored != (i < defaultBackfillBatch) {
			t.Errorf("chunk %d stored = %t", c.Seq, stored)
		}
		if i >= defaultBackfillBatch {
			rest = append(rest, c.Text)
		}
	}

	rec.texts = nil
	got, err = ix.EmbedOwner(ctx, f.st, f.owner())
	if err != nil || got != n-defaultBackfillBatch {
		t.Fatalf("retry = %d, %v", got, err)
	}
	if sent := slices.Concat(rec.texts...); !slices.Equal(sent, rest) {
		t.Errorf("retry embedded %q, want %q", sent, rest)
	}
}

func TestNilEmbedder(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ix := &Index{Chunker: smallChunker}
	ctx := t.Context()

	n, err := ix.Chunk(ctx, f.st, f.item("some text"))
	if err != nil || n != 1 {
		t.Fatalf("Chunk = %d, %v", n, err)
	}
	if got, err := ix.EmbedOwner(ctx, f.st, f.owner()); got != 0 || err != nil {
		t.Errorf("EmbedOwner = %d, %v", got, err)
	}
	if ix.Model() != "" {
		t.Errorf("Model = %q", ix.Model())
	}
}
