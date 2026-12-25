package plansync

import (
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/planfile"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const planDirName = ".ralph/plan"

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

func render(t *testing.T, r ImportReport) string {
	t.Helper()
	var b strings.Builder
	ok(t, RenderImport(&b, r, planDirName))
	return b.String()
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".txt")
	if *update {
		ok(t, os.MkdirAll("testdata", 0o755))
		ok(t, os.WriteFile(path, []byte(got), 0o644))
	}
	if want := string(must(os.ReadFile(path))); got != want {
		t.Errorf("differs from %s:\ngot:\n%s\nwant:\n%s", path, got, want)
	}
}

func TestRenderImportSummary(t *testing.T) {
	t.Parallel()
	one := ImportReport{
		Changes: []Change{
			{Kind: planfile.KindTask, Key: "a", Title: "Added", Action: ActionAdd},
			{Kind: planfile.KindTask, Key: "u", Ref: "T-1", Title: "Updated", Action: ActionUpdate},
			{Kind: planfile.KindTask, Key: "d", Ref: "T-2", Title: "Deleted", Action: ActionDelete},
		},
		Conflicts: []Conflict{{Kind: planfile.KindTask, Key: "c", Ref: "T-3", Title: "Clash", Reason: ConflictDeleteRefused}},
		Unchanged: 1,
	}
	many := ImportReport{Unchanged: 14}
	for _, k := range []string{"1", "2"} {
		many.Changes = append(many.Changes, Change{Kind: planfile.KindTask, Key: "a" + k, Title: "New " + k, Action: ActionAdd})
		many.Conflicts = append(many.Conflicts, Conflict{Kind: planfile.KindTask, Key: "c" + k, Ref: "T-" + k, Title: "Clash", Reason: ConflictBothChanged})
	}
	dry := one
	dry.DryRun = true
	for name, r := range map[string]ImportReport{
		"import-summary-singular": one,
		"import-summary-plural":   many,
		"import-summary-dry-run":  dry,
		"import-summary-nothing":  {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			golden(t, name, render(t, r))
		})
	}
	want := errors.New("closed")
	if err := RenderImport(failingWriter{want}, one, planDirName); !errors.Is(err, want) {
		t.Errorf("write error = %v", err)
	}
}

func TestRenderImportChanges(t *testing.T) {
	t.Parallel()
	golden(t, "import-changes", render(t, ImportReport{
		Changes: []Change{
			{Kind: planfile.KindDocument, Key: "d", Ref: "D-9", Title: "Old notes", Action: ActionDelete, Fields: []string{"body"}},
			{Kind: planfile.KindTask, Key: "t12", Ref: "T-12", Title: "Merge the plan", Action: ActionUpdate, Fields: []string{"status", "position"}},
			{Kind: planfile.KindTask, Key: "t9", Ref: "T-9", Title: "Two\nlines", Action: ActionUpdate, Fields: []string{"title"}, Notes: []string{"a note\nabout it"}},
			{Kind: planfile.KindTask, Key: "new", Title: "Write the report", Action: ActionAdd, Fields: []string{"title"}},
			{Kind: planfile.KindMilestone, Key: "m", Ref: "M-4", Title: "Export", Action: ActionAdd},
			{Kind: planfile.KindSource, Key: "s", Action: ActionUpdate},
		},
		Notes: []string{"the slug export was taken; loaded as export-2", "second"},
	}))
}

func TestRenderImportConflicts(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("é", maxConflictValueRunes)
	got := render(t, ImportReport{Conflicts: []Conflict{
		{Kind: planfile.KindTask, Key: "a", Ref: "T-14", Title: "Merge", Reason: ConflictBothChanged, Fields: []FieldConflict{
			{Field: "description", Local: long + "tail", Incoming: "first\nsecond\r\n\tthird\x1b"},
		}},
		{Kind: planfile.KindTask, Key: "b", Ref: "T-15", Title: "Two fields", Reason: ConflictBothChanged, Fields: []FieldConflict{
			{Field: "title", Local: "here", Incoming: "there"},
			{Field: "description", Local: "", Incoming: long},
		}},
		{Kind: planfile.KindTask, Key: "c", Title: "Gone here", Reason: ConflictDeletedHereChangedThere},
		{Kind: planfile.KindTask, Key: "d", Ref: "T-16", Title: "Gone there", Reason: ConflictDeletedThereChangedHere},
		{Kind: planfile.KindTask, Key: "e", Ref: "T-17", Title: "Running", Reason: ConflictDeleteRefused, Detail: "T-17 is in progress"},
		{Kind: planfile.KindMilestone, Key: "f", Title: "Docs", Reason: ConflictUnboundRepository, Detail: `repository "docs"`},
		{Kind: planfile.KindNote, Key: "g", Ref: "N-3", Title: "note on Merge", Reason: ConflictNoteChanged},
	}})
	golden(t, "import-conflicts", got)
	for _, want := range []string{"  local: " + long + "...\n", "  incoming: " + long + "\n", `  incoming: first\nsecond\r\n\tthird\u001b` + "\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q", want)
		}
	}
	for reason := range conflictPhrases {
		if strings.Contains(got, string(reason)) {
			t.Errorf("reason %s is not worded", reason)
		}
	}
}

func TestRenderImportDependencyCycle(t *testing.T) {
	t.Parallel()
	got := render(t, ImportReport{Conflicts: []Conflict{{
		Kind: planfile.KindMilestone, Key: "a", Ref: "M-3", Title: "Merge", Reason: ConflictDependencyCycle,
		Detail: "cycle M-3 -> M-4 -> M-3",
		Fields: []FieldConflict{{Field: "depends_on", Local: "", Incoming: "one\ntwo"}},
	}}})
	golden(t, "import-dependency-cycle", got)
}

func TestRenderImportIncompleteTask(t *testing.T) {
	t.Parallel()
	got := render(t, ImportReport{Conflicts: []Conflict{
		{Kind: planfile.KindTask, Key: "a", Ref: "T-7", Title: "Merge", Reason: ConflictIncompleteTask, Fields: []FieldConflict{
			{Field: "status", Local: "TODO", Incoming: "PROPOSED"},
			{Field: "description", Local: "Do it", Incoming: ""},
		}},
		{Kind: planfile.KindTask, Key: "b", Ref: "T-8", Title: "Report", Reason: ConflictIncompleteTask,
			Detail: "the incoming task has no description or acceptance criteria, so fix the plan file or take ours",
			Fields: []FieldConflict{{Field: "acceptance_criteria", Local: "Tests pass", Incoming: ""}}},
	}})
	golden(t, "import-incomplete-task", got)
}

// oneOffReport changes and conflicts a one-off's hidden parents, and their
// source, along with its task and, for another one-off, without it.
func oneOffReport() ImportReport {
	task := &OneOffTask{Key: "task-key", Ref: "T-5", Title: "Fix the typo"}
	alone := &OneOffTask{Key: "alone-key", Ref: "T-6", Title: "Alone"}
	added := &OneOffTask{Key: "added-key", Title: "Brand new"}
	hidden := func(kind planfile.Kind, key, ref string, a ChangeAction, of *OneOffTask, fields ...string) Change {
		return Change{Kind: kind, Key: key, Ref: ref, Title: "hidden", Action: a, Fields: fields, Notes: []string{"about " + ref}, OneOff: of}
	}
	return ImportReport{
		Changes: []Change{
			hidden(planfile.KindMilestone, "hidden-m", "M-91", ActionUpdate, task, "merged_at", "title"),
			hidden(planfile.KindInitiative, "hidden-i", "I-90", ActionUpdate, task, "title"),
			{Kind: planfile.KindTask, Key: "task-key", Ref: "T-5", Title: "Fix the typo", Action: ActionUpdate, Fields: []string{"status", "title"}},
			hidden(planfile.KindSource, "hidden-s", "", ActionUpdate, alone, "revision"),
			hidden(planfile.KindMilestone, "new-m", "", ActionAdd, added),
			hidden(planfile.KindInitiative, "new-i", "", ActionAdd, added),
			{Kind: planfile.KindTask, Key: "added-key", Title: "Brand new", Action: ActionAdd, OneOff: added},
		},
		Conflicts: []Conflict{
			{Kind: planfile.KindTask, Key: "task-key", Ref: "T-5", Title: "Fix the typo", Reason: ConflictBothChanged, Fields: []FieldConflict{{"title", "here", "there"}}},
			{Kind: planfile.KindMilestone, Key: "hidden-m", Ref: "M-91", Reason: ConflictBothChanged, Detail: "M-91", OneOff: task,
				Fields: []FieldConflict{{"title", "here", "there"}, {"description", "mine", "yours"}}},
			{Kind: planfile.KindInitiative, Key: "hidden-i", Ref: "I-90", Reason: ConflictDeleteRefused, Detail: "I-90 has milestones", OneOff: alone},
		},
	}
}

var hiddenNames = []string{"I-90", "M-91", "hidden-i", "hidden-m", "hidden-s", "new-m", "new-i", "initiative", "milestone "}

func TestRenderImportFoldsOneOffParents(t *testing.T) {
	t.Parallel()
	r := oneOffReport()
	text := render(t, r)
	golden(t, "import-one-off", text)
	data := must(json.Marshal(r))
	for name, out := range map[string]string{"text": text, "json": string(data), "next steps": NextSteps(r)} {
		for _, hidden := range hiddenNames {
			if strings.Contains(out, hidden) {
				t.Errorf("%s names %q:\n%s", name, hidden, out)
			}
		}
	}
	added, updated, deleted, conflicts := r.Counts()
	if added != 1 || updated != 2 || deleted != 0 || conflicts != 2 {
		t.Errorf("counts = %d, %d, %d, %d", added, updated, deleted, conflicts)
	}
	if !reflect.DeepEqual(r, oneOffReport()) {
		t.Error("the report was changed by folding")
	}
}

func TestImportReportJSON(t *testing.T) {
	t.Parallel()
	got := string(must(json.Marshal(ImportReport{})))
	if want := `{"dir":"","dry_run":false,"changes":[],"conflicts":[],"unchanged":0,"notes":[],"stale":[]}`; got != want {
		t.Errorf("empty report:\n got %s\nwant %s", got, want)
	}

	long := strings.Repeat("x", 3*maxConflictValueRunes) + "\nend"
	r := ImportReport{
		Dir: "/plan", DryRun: true, Unchanged: 2, Notes: []string{"n"},
		Changes: []Change{
			{Kind: planfile.KindTask, Key: "b", Ref: "T-10", Action: ActionAdd},
			{Kind: planfile.KindTask, Key: "c", Ref: "T-9", Action: ActionAdd},
			{Kind: planfile.KindTask, Key: "z", Action: ActionAdd},
			{Kind: planfile.KindTask, Key: "a", Action: ActionAdd},
			{Kind: planfile.KindInitiative, Key: "i", Ref: "I-1", Title: "Plan", Action: ActionUpdate, Fields: []string{"title"}, Notes: []string{"m"}},
		},
		Conflicts: []Conflict{
			{Kind: planfile.KindDocument, Key: "d", Ref: "D-1", Reason: ConflictBothChanged, Fields: []FieldConflict{{"body", long, "y"}}},
			{Kind: planfile.KindTask, Key: "t", Ref: "T-1", Title: "T", Reason: ConflictDeleteRefused, Detail: "why"},
		},
	}
	want := `{"dir":"/plan","dry_run":true,"changes":[` +
		`{"kind":"initiative","key":"i","ref":"I-1","title":"Plan","action":"update","fields":["title"],"notes":["m"]},` +
		`{"kind":"task","key":"a","ref":"","title":"","action":"add","fields":[],"notes":[]},` +
		`{"kind":"task","key":"z","ref":"","title":"","action":"add","fields":[],"notes":[]},` +
		`{"kind":"task","key":"c","ref":"T-9","title":"","action":"add","fields":[],"notes":[]},` +
		`{"kind":"task","key":"b","ref":"T-10","title":"","action":"add","fields":[],"notes":[]}],"conflicts":[` +
		`{"kind":"task","key":"t","ref":"T-1","title":"T","reason":"delete_refused","detail":"why","fields":[]},` +
		`{"kind":"document","key":"d","ref":"D-1","title":"","reason":"both_changed","detail":"","fields":[` +
		`{"field":"body","local":"` + strings.ReplaceAll(long, "\n", `\n`) + `","incoming":"y"}]}],"unchanged":2,"notes":["n"],"stale":[]}`
	if got := string(must(json.Marshal(r))); got != want {
		t.Errorf("report:\n got %s\nwant %s", got, want)
	}
}

func TestImportReportCounts(t *testing.T) {
	t.Parallel()
	var r ImportReport
	if a, u, d, c := r.Counts(); a+u+d+c != 0 || r.NeedsPerson() {
		t.Errorf("empty report: %d, %d, %d, %d, needs person %t", a, u, d, c, r.NeedsPerson())
	}
	for action, n := range map[ChangeAction]int{ActionAdd: 1, ActionUpdate: 2, ActionDelete: 3} {
		for range n {
			r.Changes = append(r.Changes, Change{Kind: planfile.KindTask, Action: action})
		}
	}
	if r.NeedsPerson() {
		t.Error("changes alone need a person")
	}
	r.Conflicts = make([]Conflict, 4)
	if a, u, d, c := r.Counts(); a != 1 || u != 2 || d != 3 || c != 4 || !r.NeedsPerson() {
		t.Errorf("counts = %d, %d, %d, %d, needs person %t", a, u, d, c, r.NeedsPerson())
	}
	hidden := ImportReport{Conflicts: []Conflict{{Kind: planfile.KindMilestone, OneOff: &OneOffTask{Key: "t"}}}}
	if _, _, _, c := hidden.Counts(); c != 1 || !hidden.NeedsPerson() {
		t.Error("a conflict of a hidden resource was lost")
	}
}

func TestNextSteps(t *testing.T) {
	t.Parallel()
	if got := NextSteps(ImportReport{Changes: []Change{{Action: ActionAdd}}}); got != "" {
		t.Errorf("no conflicts: %q", got)
	}
	golden(t, "import-next-steps", NextSteps(ImportReport{Conflicts: []Conflict{
		{Kind: planfile.KindTask, Key: "b", Ref: "T-14", Reason: ConflictBothChanged},
		{Kind: planfile.KindTask, Key: "b", Ref: "T-14", Reason: ConflictDeleteRefused},
		{Kind: planfile.KindDocument, Key: "d", Ref: "D-2", Reason: ConflictBothChanged},
	}}))
	golden(t, "import-next-steps-no-id", NextSteps(ImportReport{Conflicts: []Conflict{
		{Kind: planfile.KindTask, Key: "a", Reason: ConflictDeletedHereChangedThere},
		{Kind: planfile.KindTask, Key: "c", Reason: ConflictDeletedHereChangedThere},
		{Kind: planfile.KindTask, Key: "b", Ref: "T-14", Reason: ConflictBothChanged},
	}}))
}
