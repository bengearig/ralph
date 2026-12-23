package loop

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

// Suggestion is a SUGGESTION note that a run's session added to its task.
type Suggestion struct {
	Task string `json:"task"`
	Note string `json:"note"`
	Body string `json:"body"`
}

// collectSuggestions reports the SUGGESTION notes that the task has gained
// since before, and records them in out.
func (r Runner) collectSuggestions(ctx context.Context, taskID int64, before service.TaskView, out *Outcome, f feed) {
	after, err := r.Service.GetTask(context.WithoutCancel(ctx), taskID)
	if err != nil {
		f.printf("! could not read the notes of %s, so any suggestions on it are not listed: %v\n", before.ID, err)
		return
	}
	known := make(map[string]bool, len(before.Notes))
	for _, n := range before.Notes {
		known[n.ID] = true
	}
	for _, n := range after.Notes {
		if n.Kind != string(domain.NoteSuggestion) || known[n.ID] {
			continue
		}
		out.Suggestions = append(out.Suggestions, Suggestion{Task: after.ID, Note: n.ID, Body: n.Body})
		f.printf("◇ %s SUGGESTION: %s\n", after.ID, strings.Join(strings.Fields(n.Body), " "))
	}
}

// WriteSuggestions lists a run's suggestions; it writes nothing when there are none.
func WriteSuggestions(w io.Writer, suggestions []Suggestion) error {
	if len(suggestions) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString("Suggestions from this run. Nothing was created from them; go through them with the person:\n")
	for _, s := range suggestions {
		fmt.Fprintf(&b, "  %s: %s\n", s.Task, strings.ReplaceAll(strings.ReplaceAll(s.Body, "\r\n", "\n"), "\n", "\n    "))
	}
	_, err := io.WriteString(w, b.String())
	return err
}
