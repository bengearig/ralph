package domain

import "testing"

func TestCleanText(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"":                  "",
		"plain\n\ttext é":   "plain\n\ttext é",
		"a\x00b\x00":        "ab",
		"a\xff\xfeb":        "a\uFFFDb",
		"cut \xe2\x82":      "cut \uFFFD",
		"\x00\xff\x00":      "\uFFFD",
		"kept \uFFFD as is": "kept \uFFFD as is",
	} {
		if got := CleanText(in); got != want {
			t.Errorf("CleanText(%q) = %q, want %q", in, got, want)
		}
	}
}
