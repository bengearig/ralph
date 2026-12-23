package plansync

import (
	"slices"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
)

func TestSuggestionNotesSurviveExportAndImport(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	ctx := t.Context()
	f := p.there
	must(f.svc.AddTaskNote(ctx, f.taskB, domain.NoteSuggestion, "added after the clone"))
	p.publish(t)
	p.pull(t, ImportOptions{})

	want := []string{"KICKBACK B note", "SUGGESTION added after the clone"}
	notes := func(g *target) []string {
		var out []string
		for _, n := range must(g.st.ListTaskNotes(ctx, f.taskB)) {
			out = append(out, string(n.Kind)+" "+n.Body)
		}
		return out
	}
	if got := notes(p.here); !slices.Equal(got, want) {
		t.Errorf("imported notes = %q, want %q", got, want)
	}

	rebuilt := newTarget(t)
	rebuilt.mustRebuild(t, p.dir)
	if got := notes(rebuilt); !slices.Equal(got, want) {
		t.Errorf("rebuilt notes = %q, want %q", got, want)
	}
}
