package keyword

import (
	"math"
	"slices"
	"testing"
)

func TestWordsAreRunsOfLettersAndDigits(t *testing.T) {
	t.Parallel()
	got := Words("internal/store_x v1.24.3, Zébra--gnu\x00 \xff½ x² १२")
	want := []string{"internal", "store", "x", "v1", "24", "3", "Zébra", "gnu", "x", "१२"}
	if !slices.Equal(got, want) {
		t.Errorf("Words = %q, want %q", got, want)
	}
}

func TestDistinctKeepsTheFirstSpellingIgnoringCase(t *testing.T) {
	t.Parallel()
	got := Distinct("Zebra gnu zebra ZEBRA ſun SUN")
	want := []string{"Zebra", "gnu", "ſun"}
	if !slices.Equal(got, want) {
		t.Errorf("Distinct = %q, want %q", got, want)
	}
	if got := Distinct(" -- "); got != nil {
		t.Errorf("Distinct of no words = %q, want none", got)
	}
}

func TestRankingScoresWithBM25OverTheWholeCorpus(t *testing.T) {
	t.Parallel()
	r := NewRanking()
	r.AddChunk(1, 10, true)
	r.AddChunk(2, 20, true)
	r.AddChunk(3, 30, false)
	r.AddWord([]Match{{ID: 1, Count: 2}, {ID: 3, Count: 1}})

	idf := math.Log(1 + 1.5/2.5)
	want := idf * 2 * 2.2 / (2 + 1.2*(0.25+0.75*10.0/20.0))
	got := r.Best(0)
	if len(got) != 1 || got[0].ID != 1 || math.Abs(got[0].Score-want) > 1e-12 {
		t.Errorf("Best = %+v, want chunk 1 scoring %v", got, want)
	}
}

func TestBestOrdersByScoreThenIDAndLimits(t *testing.T) {
	t.Parallel()
	r := NewRanking()
	for id := int64(1); id <= 3; id++ {
		r.AddChunk(id, 10, true)
	}
	r.AddWord([]Match{{ID: 3, Count: 2}, {ID: 2, Count: 1}, {ID: 1, Count: 1}})
	ids := func(limit int) []int64 {
		var out []int64
		for _, h := range r.Best(limit) {
			out = append(out, h.ID)
		}
		return out
	}
	for limit, want := range map[int][]int64{-1: {3, 1, 2}, 0: {3, 1, 2}, 2: {3, 1}, 9: {3, 1, 2}} {
		if got := ids(limit); !slices.Equal(got, want) {
			t.Errorf("Best(%d) = %v, want %v", limit, got, want)
		}
	}
}

func TestRankingWithoutMatchesHasNoHits(t *testing.T) {
	t.Parallel()
	r := NewRanking()
	r.AddWord(nil)
	if got := r.Best(0); len(got) != 0 {
		t.Errorf("Best of an empty corpus = %+v", got)
	}
}
