package ci

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigratingDoc(t *testing.T) {
	t.Parallel()
	body, err := os.ReadFile(filepath.Join("..", "..", "docs", "guide", "operating", "migrating.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"migrate poc --from <PoC database file> --dry-run",
		"migrate poc --from <PoC database file>",
		"migrate verify --from <PoC database file>",
		"index --rebuild",
		"Cards are not migrated",
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("docs/guide/operating/migrating.md lacks %q", want)
		}
	}
}
