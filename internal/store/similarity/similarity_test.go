package similarity

import (
	"errors"
	"math"
	"slices"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func TestCheck(t *testing.T) {
	t.Parallel()
	if err := Check([]float32{0}, 0); err != nil {
		t.Errorf("a zero vector without a limit: %v", err)
	}
	for name, err := range map[string]error{
		"negative limit": Check([]float32{1}, -1),
		"nil":            Check(nil, 1),
		"empty":          Check([]float32{}, 1),
		"NaN":            Check([]float32{1, float32(math.NaN())}, 1),
		"infinity":       Check([]float32{float32(math.Inf(-1))}, 1),
	} {
		if !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: err = %v, want %v", name, err, domain.ErrInvalid)
		}
	}
}

func TestCosine(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		a, b []float32
		want float64
	}{
		{"same direction", []float32{3, 0}, []float32{5, 0}, 1},
		{"opposite", []float32{1, 0}, []float32{-1, 0}, -1},
		{"orthogonal", []float32{1, 0}, []float32{0, 1}, 0},
		{"zero vector", []float32{0, 0}, []float32{1, 1}, 0},
		{"common length", []float32{1, 0, 9}, []float32{1, 0}, 1},
	}
	for _, tc := range tests {
		if got := Cosine(tc.a, tc.b); math.Abs(got-tc.want) > 1e-12 {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestBestPerOwner(t *testing.T) {
	t.Parallel()
	hit := func(kind domain.Kind, owner, chunk int64, score float64) store.SimilarHit {
		return store.SimilarHit{Chunk: store.Chunk{ID: chunk, Owner: store.Owner{Kind: kind, ID: owner}}, Score: score}
	}
	given := []store.SimilarHit{
		hit(domain.KindTask, 2, 9, 0.5),
		hit(domain.KindTask, 1, 8, 0.5),
		hit(domain.KindDocument, 7, 6, 0.5),
		hit(domain.KindTask, 1, 3, 0.5),
		hit(domain.KindTask, 1, 1, 0.1),
		hit(domain.KindMilestone, 4, 5, 0.9),
	}
	ids := func(hits []store.SimilarHit) []int64 {
		var out []int64
		for _, h := range hits {
			out = append(out, h.Chunk.ID)
		}
		return out
	}
	for limit, want := range map[int][]int64{0: {5, 6, 3, 9}, 2: {5, 6}, 9: {5, 6, 3, 9}} {
		if got := ids(BestPerOwner(given, limit)); !slices.Equal(got, want) {
			t.Errorf("limit %d: chunks %v, want %v", limit, got, want)
		}
	}
	if got := BestPerOwner(nil, 0); got == nil || len(got) != 0 {
		t.Errorf("no hits = %#v, want empty and not nil", got)
	}
}
