package fake_test

import (
	"context"
	"errors"
	"math"
	"slices"
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/embed/fake"
)

func one(t *testing.T, e *fake.Embedder, p embed.Purpose, text string) []float32 {
	t.Helper()
	vs, err := e.Embed(context.Background(), p, []string{text})
	if err != nil || len(vs) != 1 {
		t.Fatalf("Embed(%q) = %d vectors, %v", text, len(vs), err)
	}
	return vs[0]
}

func norm(v []float32) float64 {
	var n float64
	for _, x := range v {
		n += float64(x) * float64(x)
	}
	return math.Sqrt(n)
}

func cosine(a, b []float32) float64 {
	var dot float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
	}
	return dot / (norm(a) * norm(b))
}

func TestFakeDeterministic(t *testing.T) {
	t.Parallel()
	e := fake.New()
	if e.Dims != 64 || e.Model() != "fake/bow" {
		t.Fatalf("New() = %d dims, model %q", e.Dims, e.Model())
	}
	a := one(t, e, embed.Document, "Hello, World 42")
	b := one(t, e, embed.Document, "Hello, World 42")
	if !slices.Equal(a, b) {
		t.Error("same text gave different vectors")
	}
	if len(a) != e.Dims {
		t.Errorf("len = %d, want %d", len(a), e.Dims)
	}
	if math.Abs(norm(a)-1) > 1e-6 {
		t.Errorf("norm = %v, want 1", norm(a))
	}
	if q := one(t, e, embed.Query, "Hello, World 42"); !slices.Equal(a, q) {
		t.Error("Document and Query vectors differ")
	}
	if !slices.Equal(a, one(t, e, embed.Document, "hello world 42")) {
		t.Error("case or punctuation changed the vector")
	}
	empty := one(t, e, embed.Document, "")
	if norm(empty) == 0 || !slices.Equal(empty, one(t, e, embed.Query, "")) {
		t.Errorf("empty text vector = %v", empty)
	}
}

func TestFakeSimilarity(t *testing.T) {
	t.Parallel()
	e := fake.New()
	base := one(t, e, embed.Document, "sqlite store migrations")
	near := cosine(base, one(t, e, embed.Query, "migrations for the sqlite store"))
	far := cosine(base, one(t, e, embed.Query, "weather forecast tomorrow"))
	if near <= far {
		t.Errorf("similar = %v, unrelated = %v", near, far)
	}
}

func TestFakeReturnsOneVectorPerText(t *testing.T) {
	t.Parallel()
	e := fake.New()
	texts := []string{"alpha", "beta gamma", "", "delta"}
	vs, err := e.Embed(context.Background(), embed.Document, texts)
	if err != nil || len(vs) != len(texts) {
		t.Fatalf("got %d vectors, %v", len(vs), err)
	}
	for i, text := range texts {
		if !slices.Equal(vs[i], one(t, e, embed.Document, text)) {
			t.Errorf("vector %d is not the vector of %q", i, text)
		}
	}
	vs, err = e.Embed(context.Background(), embed.Document, nil)
	if err != nil || len(vs) != 0 {
		t.Errorf("no texts: %d vectors, %v", len(vs), err)
	}
}

func TestFakeFailWith(t *testing.T) {
	t.Parallel()
	e := fake.New()
	ctx := context.Background()
	if _, err := e.Embed(ctx, embed.Document, []string{"a"}); err != nil {
		t.Fatal(err)
	}
	e.FailWith(embed.ErrUnavailable)
	vs, err := e.Embed(ctx, embed.Query, []string{"a"})
	if !errors.Is(err, embed.ErrUnavailable) || vs != nil {
		t.Errorf("failing Embed = %v, %v", vs, err)
	}
	e.FailWith(nil)
	if _, err := e.Embed(ctx, embed.Query, []string{"a"}); err != nil {
		t.Errorf("after restore: %v", err)
	}
	if e.Calls() != 3 {
		t.Errorf("Calls = %d, want 3", e.Calls())
	}
	want := []embed.Purpose{embed.Document, embed.Query, embed.Query}
	if got := e.Purposes(); !slices.Equal(got, want) {
		t.Errorf("Purposes = %v, want %v", got, want)
	}
}

func TestFakeConcurrent(t *testing.T) {
	t.Parallel()
	e := fake.New()
	const n = 50
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if i%5 == 0 {
				e.FailWith(embed.ErrUnavailable)
				e.FailWith(nil)
			}
			_, _ = e.Embed(context.Background(), embed.Purpose(i%2), []string{"text"})
			_ = e.Calls()
			_ = e.Purposes()
		}()
	}
	wg.Wait()
	if e.Calls() != n || len(e.Purposes()) != n {
		t.Errorf("Calls = %d, Purposes = %d, want %d", e.Calls(), len(e.Purposes()), n)
	}
}
