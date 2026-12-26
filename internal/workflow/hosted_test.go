package workflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var hostedRenderings = []struct {
	dir      string
	readOnly bool
	prompts  []string
}{
	{"hosted", false, []string{"articulate", "receive", "search", "status"}},
	{"hosted-read", true, []string{"search", "status"}},
}

func TestHostedSnapshots(t *testing.T) {
	t.Parallel()
	for _, k := range hostedRenderings {
		dir := filepath.Join("testdata", k.dir)
		if *update {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range k.prompts {
			got, err := Render(name, Data{Target: Hosted, ReadOnly: k.readOnly})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, name+".md")
			want, _ := writeOrRead(t, path, got)
			if got != want {
				t.Errorf("%s: rendering differs from %s (run go test ./internal/workflow -update)", name, path)
			}
		}
		goldens, _ := filepath.Glob(filepath.Join(dir, "*.md"))
		if len(goldens) != len(k.prompts) {
			t.Errorf("%s: %d goldens for %d prompts", dir, len(goldens), len(k.prompts))
		}
	}
}

func TestHostedRenderingNamesNothingLocal(t *testing.T) {
	t.Parallel()
	for _, k := range hostedRenderings {
		for _, name := range k.prompts {
			got, err := Render(name, Data{Target: Hosted, ReadOnly: k.readOnly, Args: "UNIQUE-ARG-VALUE"})
			if err != nil {
				t.Fatal(err)
			}
			for _, bad := range []string{"import_queue", "milestone_drift", "milestone_reconcile", "/ralph:", "ralph index", "CLAUDE.md", "PlanMode", "$ARGUMENTS"} {
				if strings.Contains(got, bad) {
					t.Errorf("%s %s: contains %q", k.dir, name, bad)
				}
			}
			if !strings.Contains(got, "UNIQUE-ARG-VALUE") {
				t.Errorf("%s %s: argument not substituted", k.dir, name)
			}
		}
	}
}

func TestHostedRenderingFillsInTheProject(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"articulate", "receive"} {
		got, err := Render(name, Data{Target: Hosted, Project: "alpha"})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(got, "`ralph connect <url> --project alpha`") || strings.Contains(got, "<slug>") {
			t.Errorf("%s: connect command lacks the slug", name)
		}
	}
}

func TestHostedSearchNamesTheProjectToReindex(t *testing.T) {
	t.Parallel()
	for _, readOnly := range []bool{false, true} {
		got, err := Render("search", Data{Target: Hosted, ReadOnly: readOnly, Project: "alpha"})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(got, "`ralph server reindex alpha`") || strings.Contains(got, "<slug>") {
			t.Errorf("read-only %v: reindex command lacks the slug: %s", readOnly, got)
		}
	}
}

func TestReadOnlyAndProjectAreHostedOnly(t *testing.T) {
	t.Parallel()
	for _, w := range List() {
		for _, target := range []Target{ClaudeCode, Neutral} {
			plain, err := Render(w.Name, Data{Target: target})
			if err != nil {
				t.Fatal(err)
			}
			set, err := Render(w.Name, Data{Target: target, ReadOnly: true, Project: "alpha"})
			if err != nil {
				t.Fatal(err)
			}
			if plain != set {
				t.Errorf("%s %s: depends on a hosted field", w.Name, target)
			}
		}
	}
}
