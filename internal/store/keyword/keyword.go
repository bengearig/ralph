// Package keyword holds what keyword search does the same way on every store:
// splitting text into words and ranking the matches with BM25.
package keyword

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"strings"
	"unicode"
)

const (
	k1 = 1.2
	b  = 0.75
)

// Words splits text into its runs of letters and digits.
func Words(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// Fold is the form in which words that differ only in case are equal.
func Fold(word string) string {
	// Upper first, so that letters with several lower forms fold together.
	return strings.ToLower(strings.ToUpper(word))
}

// Distinct returns the words of the query once each, ignoring case, in the
// order and spelling of their first appearance.
func Distinct(query string) []string {
	words := Words(query)
	seen := make(map[string]bool, len(words))
	var out []string
	for _, w := range words {
		if key := Fold(w); !seen[key] {
			seen[key] = true
			out = append(out, w)
		}
	}
	return out
}

// Match is a chunk holding a word of the query.
type Match struct {
	ID int64
	// Count is how often the chunk holds the word.
	Count int
}

// Hit is a ranked chunk. A higher Score is better.
type Hit struct {
	ID    int64
	Score float64
}

type chunk struct {
	length int
	wanted bool
}

// Ranking scores the chunks of a corpus against the words of one query.
type Ranking struct {
	chunks map[int64]chunk
	length int
	scores map[int64]float64
}

// NewRanking returns a ranking with an empty corpus.
func NewRanking() *Ranking {
	return &Ranking{chunks: map[int64]chunk{}, scores: map[int64]float64{}}
}

// AddChunk adds a chunk of length characters to the corpus. Only a wanted chunk
// can be a hit, but every chunk counts towards the statistics. All chunks come
// before the first word.
func (r *Ranking) AddChunk(id int64, length int, wanted bool) {
	r.chunks[id] = chunk{length: length, wanted: wanted}
	r.length += length
}

// AddWord scores one word of the query, given every chunk of the corpus that
// holds it. The same words in the same order give bit-identical scores.
func (r *Ranking) AddWord(matches []Match) {
	n, df := float64(len(r.chunks)), float64(len(matches))
	idf := math.Log(1 + (n-df+0.5)/(df+0.5))
	meanLength := float64(r.length) / n
	for _, m := range matches {
		c := r.chunks[m.ID]
		if !c.wanted {
			continue
		}
		tf := float64(m.Count)
		norm := 1 - b + b*float64(c.length)/meanLength
		r.scores[m.ID] += idf * tf * (k1 + 1) / (tf + k1*norm)
	}
}

// Best returns the hits by descending score, then ascending ID. A limit of 0 or
// less means no limit.
func (r *Ranking) Best(limit int) []Hit {
	ids := slices.SortedFunc(maps.Keys(r.scores), func(x, y int64) int {
		return cmp.Or(cmp.Compare(r.scores[y], r.scores[x]), cmp.Compare(x, y))
	})
	if limit > 0 && len(ids) > limit {
		ids = ids[:limit]
	}
	hits := make([]Hit, len(ids))
	for i, id := range ids {
		hits[i] = Hit{ID: id, Score: r.scores[id]}
	}
	return hits
}
