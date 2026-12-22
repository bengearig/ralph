package domain

import (
	"errors"
	"strings"
	"testing"
)

func TestSlugify(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"Hello, World!": "hello-world",
		"  --A  b--":    "a-b",
		"Café au lait":  "caf-au-lait",
		"":              "",
		"!!!":           "",
	} {
		if got := Slugify(in); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
	got := Slugify(strings.Repeat("word ", 20))
	if len(got) > 60 || len(got) == 0 || strings.HasSuffix(got, "-") {
		t.Errorf("Slugify(long) = %q (%d chars)", got, len(got))
	}
}

func TestValidateSlug(t *testing.T) {
	t.Parallel()
	if err := ValidateSlug("a-b-1"); err != nil {
		t.Errorf("ValidateSlug(a-b-1) = %v", err)
	}
	for _, in := range []string{"", "A", "a--b", "-a", "a b", "a-"} {
		if err := ValidateSlug(in); !errors.Is(err, ErrInvalid) {
			t.Errorf("ValidateSlug(%q) = %v, want ErrInvalid", in, err)
		}
	}
}

func TestSuffixSlug(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", MaxSlugLen)
	for _, c := range []struct {
		slug string
		n    int
		want string
	}{
		{"plan", 2, "plan-2"},
		{long, 2, long[:MaxSlugLen-2] + "-2"},
		{long[:MaxSlugLen-3] + "-bb", 10, long[:MaxSlugLen-3] + "-10"},
	} {
		got := SuffixSlug(c.slug, c.n)
		if got != c.want {
			t.Errorf("SuffixSlug(%q, %d) = %q, want %q", c.slug, c.n, got, c.want)
		}
		if err := ValidateSlug(got); err != nil {
			t.Errorf("SuffixSlug(%q, %d): %v", c.slug, c.n, err)
		}
	}
}
