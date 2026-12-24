// Package similarity holds what similarity search does the same way on every
// store: scoring vectors and ranking owners by their best chunk.
package similarity

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

// Check rejects a query vector or limit that a similarity search does not take.
func Check(query []float32, limit int) error {
	if limit < 0 {
		return fmt.Errorf("limit %d is negative: %w", limit, domain.ErrInvalid)
	}
	if len(query) == 0 {
		return fmt.Errorf("query vector is empty: %w", domain.ErrInvalid)
	}
	for _, x := range query {
		if f := float64(x); math.IsNaN(f) || math.IsInf(f, 0) {
			return fmt.Errorf("query vector holds NaN or infinity: %w", domain.ErrInvalid)
		}
	}
	return nil
}

// Cosine returns the cosine similarity of a and b over their common length, or
// 0 when either has zero magnitude.
func Cosine(a, b []float32) float64 {
	var dot, na, nb float64
	for i := 0; i < len(a) && i < len(b); i++ {
		x, y := float64(a[i]), float64(b[i])
		dot += x * y
		na += x * x
		nb += y * y
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

// BestPerOwner keeps each owner's best hit, of equal ones that with the lowest
// chunk ID, ordered by score descending, then owner kind and ID. A limit of 0 or
// less means no limit. The result is never nil.
func BestPerOwner(hits []store.SimilarHit, limit int) []store.SimilarHit {
	best := map[store.Owner]store.SimilarHit{}
	for _, h := range hits {
		cur, ok := best[h.Chunk.Owner]
		if !ok || h.Score > cur.Score || (h.Score == cur.Score && h.Chunk.ID < cur.Chunk.ID) {
			best[h.Chunk.Owner] = h
		}
	}
	out := slices.AppendSeq(make([]store.SimilarHit, 0, len(best)), maps.Values(best))
	slices.SortFunc(out, func(a, b store.SimilarHit) int {
		return cmp.Or(
			cmp.Compare(b.Score, a.Score),
			cmp.Compare(a.Chunk.Owner.Kind, b.Chunk.Owner.Kind),
			cmp.Compare(a.Chunk.Owner.ID, b.Chunk.Owner.ID),
		)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}
