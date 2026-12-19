package search

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSplitEmptyInputs(t *testing.T) {
	t.Parallel()
	c := Chunker{MaxChars: 2000, OverlapChars: 200}
	if got := c.Split("", ""); got != nil {
		t.Errorf("empty: got %q", got)
	}
	if got := c.Split("  ", " \n "); got != nil {
		t.Errorf("blank: got %q", got)
	}
	if got := c.Split("Title", ""); !slices.Equal(got, []string{"Title"}) {
		t.Errorf("title only: got %q", got)
	}
	if got := c.Split("", "body text"); !slices.Equal(got, []string{"body text"}) {
		t.Errorf("no title: got %q", got)
	}
}

const threeSections = "# One\nalpha alpha alpha alpha alpha alpha\n\n## Two\nbeta beta beta beta beta beta\n\n### Three\ngamma gamma gamma gamma gamma"

func TestSplitBySections(t *testing.T) {
	t.Parallel()
	got := Chunker{MaxChars: 2000, OverlapChars: 200}.Split("Title", threeSections)
	if len(got) != 1 || !strings.HasPrefix(got[0], "Title\n\n# One") {
		t.Fatalf("packed: got %q", got)
	}

	got = Chunker{MaxChars: 120, OverlapChars: 20}.Split("Title", threeSections)
	if len(got) < 2 {
		t.Fatalf("want several chunks, got %q", got)
	}
	last := -1
	for _, ch := range got {
		if !strings.HasPrefix(ch, "Title\n\n") {
			t.Errorf("chunk lacks title: %q", ch)
		}
		if n := utf8.RuneCountInString(ch); n > 120 {
			t.Errorf("chunk has %d runes: %q", n, ch)
		}
		for i, marker := range []string{"alpha", "beta", "gamma"} {
			if strings.Contains(ch, marker) {
				if i < last {
					t.Errorf("out of order: %q", got)
				}
				last = i
			}
		}
	}
	for _, sec := range []string{
		"# One\nalpha alpha alpha alpha alpha alpha",
		"## Two\nbeta beta beta beta beta beta",
		"### Three\ngamma gamma gamma gamma gamma",
	} {
		if !slices.ContainsFunc(got, func(ch string) bool { return strings.Contains(ch, sec) }) {
			t.Errorf("section split across chunks: %q in %q", sec, got)
		}
	}
}

func TestSplitFencedCode(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		body string
		want []string
	}{
		"backtick fence": {"intro\n```\n# not a heading\n```\nafter", []string{"intro\n```\n# not a heading\n```\nafter"}},
		"tilde fence":    {"intro\n~~~\n# not a heading\n~~~\nafter", []string{"intro\n~~~\n# not a heading\n~~~\nafter"}},
		"closed fence":   {"```\ncode\n```\n# Real\ntext", []string{"```\ncode\n```", "# Real\ntext"}},
		"unclosed fence": {"```\ncode\n# still code\nmore", []string{"```\ncode\n# still code\nmore"}},
		"other fence":    {"```\n~~~\n# in code\n```", []string{"```\n~~~\n# in code\n```"}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := sections(tc.body); !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestIsHeading(t *testing.T) {
	t.Parallel()
	for line, want := range map[string]bool{
		"# a": true, "###### a": true, "#": true, "#\ta": true,
		"####### a": false, "#a": false, "a # b": false, "": false,
	} {
		if got := isHeading(line); got != want {
			t.Errorf("isHeading(%q) = %v", line, got)
		}
	}
}

func words(n int) string {
	var b strings.Builder
	for i := 0; b.Len() < n; i++ {
		fmt.Fprintf(&b, "w%04d ", i)
	}
	return strings.TrimSpace(b.String())
}

func TestSplitOversizedSectionWindows(t *testing.T) {
	t.Parallel()
	body := words(5000)
	got := Chunker{MaxChars: 500, OverlapChars: 50}.Split("", body)
	if len(got) < 10 {
		t.Fatalf("got %d chunks", len(got))
	}
	seen := map[string]bool{}
	for i, ch := range got {
		if n := utf8.RuneCountInString(ch); n > 500 {
			t.Errorf("chunk %d has %d runes", i, n)
		}
		if ch != strings.TrimSpace(ch) {
			t.Errorf("chunk %d is not trimmed: %q", i, ch)
		}
		fields := strings.Fields(ch)
		if i > 0 {
			// The overlap begins inside the predecessor's tail, possibly mid-word.
			prev := strings.Fields(got[i-1])
			if !slices.ContainsFunc(prev[max(0, len(prev)-10):], func(w string) bool { return strings.HasSuffix(w, fields[0]) }) {
				t.Errorf("chunk %d starts with %q, not shared with the previous chunk", i, fields[0])
			}
		}
		// Chunks break at spaces, so every chunk ends on a whole word.
		if last := fields[len(fields)-1]; len(last) != 5 {
			t.Errorf("chunk %d ends mid-word: %q", i, last)
		}
		for _, w := range fields {
			seen[w] = true
		}
	}
	for _, w := range strings.Fields(body) {
		if !seen[w] {
			t.Fatalf("word %q missing from chunks", w)
		}
	}

	solid := strings.Repeat("x", 1200)
	got = Chunker{MaxChars: 500, OverlapChars: 50}.Split("", solid)
	if len(got) < 3 {
		t.Fatalf("solid: got %d chunks", len(got))
	}
	for _, ch := range got {
		if utf8.RuneCountInString(ch) > 500 {
			t.Errorf("solid chunk too long: %d", utf8.RuneCountInString(ch))
		}
	}
	if len(got[0]) != 500 {
		t.Errorf("solid first chunk = %d, want 500", len(got[0]))
	}
}

func TestSplitCountsRunes(t *testing.T) {
	t.Parallel()
	body := strings.Repeat("é", 1500) + " " + strings.Repeat("日本語", 500)
	got := Chunker{MaxChars: 400, OverlapChars: 40}.Split("Título", body)
	if len(got) < 4 {
		t.Fatalf("got %d chunks", len(got))
	}
	for i, ch := range got {
		if !utf8.ValidString(ch) {
			t.Errorf("chunk %d is not valid UTF-8", i)
		}
		if n := utf8.RuneCountInString(ch); n > 400 {
			t.Errorf("chunk %d has %d runes", i, n)
		}
	}
	if n := utf8.RuneCountInString(got[0]); n != 400 {
		t.Errorf("first chunk has %d runes, want 400", n)
	}
}

func TestSplitLongTitle(t *testing.T) {
	t.Parallel()
	title := strings.Repeat("T", 300)
	got := Chunker{MaxChars: 200, OverlapChars: 20}.Split(title, "body text here")
	if len(got) != 1 || !strings.Contains(got[0], "body text here") || !strings.HasPrefix(got[0], title+"\n\n") {
		t.Errorf("got %q", got)
	}
}
