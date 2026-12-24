package planfile

import (
	"errors"
	"testing"
)

func TestParsePath(t *testing.T) {
	t.Parallel()

	kind, key, err := ParsePath("cards/jira-T-1.md")
	if err != nil || kind != KindCard || key != "jira-T-1" {
		t.Errorf("ParsePath = %q, %q, %v", kind, key, err)
	}
	for _, p := range []string{
		"", "cards", "cards/", "cards/a", "cards/.md", "cards/..md", "cards/a/b.md", `cards/a\b.md`,
		"../cards/a.md", "cards/../a.md", "/cards/a.md", "other/a.md", "tasks/not-a-stable-id.md", "FORMAT",
	} {
		if _, _, err := ParsePath(p); !errors.Is(err, ErrInvalid) {
			t.Errorf("ParsePath(%q) = %v, want ErrInvalid", p, err)
		}
	}
}
