package planmerge

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/planfile"
)

const (
	idA = "0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2b"
	idB = "0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2c"
	idC = "0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2d"
)

func ptr(r planfile.Record) *planfile.Record { return &r }

func task(edit ...func(*planfile.Task)) planfile.Task {
	t := planfile.Task{StableID: idA, Milestone: idB, Title: "Title", Status: domain.StatusTodo, Position: 1, Description: "Description"}
	for _, e := range edit {
		e(&t)
	}
	return t
}

func title(v string) func(*planfile.Task) { return func(t *planfile.Task) { t.Title = v } }

func description(v string) func(*planfile.Task) {
	return func(t *planfile.Task) { t.Description = v }
}

func status(v domain.Status) func(*planfile.Task) { return func(t *planfile.Task) { t.Status = v } }

func check(t *testing.T, got, want Result) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Merge =\n %#v\nwant\n %#v", got, want)
	}
}

func TestMergePresenceTable(t *testing.T) {
	t.Parallel()
	x, y, z := task(), task(title("Y")), task(title("Z"))
	var (
		absent       *planfile.Record
		X, Y, Z      = ptr(x), ptr(y), ptr(z)
		none         = Result{Action: ActionNone}
		deletedHere  = Result{Action: ActionConflict, Reason: ReasonDeletedHereChangedThere}
		deletedThere = Result{Action: ActionConflict, Reason: ReasonDeletedThereChangedHere}
	)
	differ := func(merged planfile.Record, local, incoming string) Result {
		return Result{Action: ActionConflict, Merged: merged, Reason: ReasonBothChanged, Conflicts: []FieldConflict{{"title", local, incoming}}}
	}
	take := func(merged planfile.Record) Result {
		return Result{Action: ActionUpdate, Merged: merged, Changed: []string{"title"}}
	}
	tests := []struct {
		name                  string
		base, local, incoming *planfile.Record
		want                  Result
	}{
		{"- - -", absent, absent, absent, none},
		{"- - x", absent, absent, X, Result{Action: ActionAdd, Merged: x}},
		{"- x -", absent, X, absent, none},
		{"- x x", absent, X, X, none},
		{"- x y", absent, X, Y, differ(x, "Title", "Y")},
		{"- y x", absent, Y, X, differ(y, "Y", "Title")},
		{"x - -", X, absent, absent, none},
		{"x - x", X, absent, X, none},
		{"x - y", X, absent, Y, deletedHere},
		{"x x -", X, X, absent, Result{Action: ActionDelete}},
		{"x y -", X, Y, absent, deletedThere},
		{"x x x", X, X, X, none},
		{"x x y", X, X, Y, take(y)},
		{"x y x", X, Y, X, none},
		{"x y y", X, Y, Y, none},
		{"x y z", X, Y, Z, differ(y, "Y", "Z")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			check(t, Merge(planfile.KindTask, tc.base, tc.local, tc.incoming), tc.want)
		})
	}

	t.Run("nil record behind the pointer is absent", func(t *testing.T) {
		t.Parallel()
		var empty planfile.Record
		check(t, Merge(planfile.KindTask, &empty, &empty, X), Result{Action: ActionAdd, Merged: x})
	})
}

func TestMergePerFieldOneSide(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name            string
		local, incoming planfile.Task
		want            Result
	}{
		{"incoming only is taken", task(), task(title("New")), Result{Action: ActionUpdate, Merged: task(title("New")), Changed: []string{"title"}}},
		{"local only is kept", task(title("New")), task(), Result{Action: ActionNone}},
		{"incoming clears a field", task(), task(description("")), Result{Action: ActionUpdate, Merged: task(description("")), Changed: []string{"description"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			check(t, Merge(planfile.KindTask, ptr(task()), ptr(tc.local), ptr(tc.incoming)), tc.want)
		})
	}
}

func TestMergeSameChangeBothSides(t *testing.T) {
	t.Parallel()
	same := task(title("New"), status(domain.StatusDone))
	check(t, Merge(planfile.KindTask, ptr(task()), ptr(same), ptr(same)), Result{Action: ActionNone})
	// The shared change stays out of Changed when another field is taken.
	incoming := task(title("New"), status(domain.StatusDone), description("D"))
	check(t, Merge(planfile.KindTask, ptr(task()), ptr(same), ptr(incoming)),
		Result{Action: ActionUpdate, Merged: incoming, Changed: []string{"description"}})
}

func TestMergeDifferentChangesSameField(t *testing.T) {
	t.Parallel()
	local, incoming := task(description("here\nlong")), task(description("there"))
	check(t, Merge(planfile.KindTask, ptr(task()), ptr(local), ptr(incoming)), Result{
		Action: ActionConflict, Merged: local, Reason: ReasonBothChanged,
		Conflicts: []FieldConflict{{Field: "description", Local: "here\nlong", Incoming: "there"}},
	})
}

func TestMergeDifferentFieldsMerge(t *testing.T) {
	t.Parallel()
	local, incoming := task(status(domain.StatusDone)), task(description("there"))
	check(t, Merge(planfile.KindTask, ptr(task()), ptr(local), ptr(incoming)), Result{
		Action: ActionUpdate, Merged: task(status(domain.StatusDone), description("there")), Changed: []string{"description"},
	})
}

func TestMergePartialConflict(t *testing.T) {
	t.Parallel()
	local := task(title("here"))
	incoming := task(title("there"), status(domain.StatusDone))
	check(t, Merge(planfile.KindTask, ptr(task()), ptr(local), ptr(incoming)), Result{
		Action: ActionUpdate, Merged: task(title("here"), status(domain.StatusDone)), Changed: []string{"status"},
		Conflicts: []FieldConflict{{Field: "title", Local: "here", Incoming: "there"}}, Reason: ReasonBothChanged,
	})
}

func TestMergeNoBaseAllDifferingFieldsConflict(t *testing.T) {
	t.Parallel()
	local := task(title("here"))
	incoming := task(description("there"), status(domain.StatusDone))
	check(t, Merge(planfile.KindTask, nil, ptr(local), ptr(incoming)), Result{
		Action: ActionConflict, Merged: local, Reason: ReasonBothChanged,
		Conflicts: []FieldConflict{
			{"title", "here", "Title"},
			{"status", "TODO", "DONE"},
			{"description", "Description", "there"},
		},
	})
}

func TestMergeDependsOnIsOneField(t *testing.T) {
	t.Parallel()
	milestone := func(deps ...string) *planfile.Record {
		return ptr(planfile.Milestone{StableID: idA, Initiative: idB, DependsOn: deps})
	}
	tests := []struct {
		name                  string
		base, local, incoming *planfile.Record
		want                  Result
	}{
		{"order does not matter", milestone(), milestone(idB, idC), milestone(idC, idB), Result{Action: ActionNone}},
		{"incoming set is taken", milestone(idB), milestone(idB), milestone(idB, idC),
			Result{Action: ActionUpdate, Merged: *milestone(idB, idC), Changed: []string{"depends_on"}}},
		{"incoming removes all", milestone(idB), milestone(idB), milestone(),
			Result{Action: ActionUpdate, Merged: *milestone(), Changed: []string{"depends_on"}}},
		{"sets are not unioned", milestone(), milestone(idB), milestone(idC),
			Result{Action: ActionConflict, Merged: *milestone(idB), Reason: ReasonBothChanged,
				Conflicts: []FieldConflict{{"depends_on", idB, idC}}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			check(t, Merge(planfile.KindMilestone, tc.base, tc.local, tc.incoming), tc.want)
		})
	}
}

func TestMergeNoteChangedIsConflict(t *testing.T) {
	t.Parallel()
	note := func(text string) *planfile.Record {
		return ptr(planfile.Note{StableID: idA, Task: idB, NoteKind: domain.NoteGeneral, Text: text})
	}
	changed := func(local, incoming string) Result {
		return Result{Action: ActionConflict, Reason: ReasonNoteChanged, Conflicts: []FieldConflict{{"text", local, incoming}}}
	}
	none := Result{Action: ActionNone}
	tests := []struct {
		name                  string
		base, local, incoming *planfile.Record
		want                  Result
	}{
		{"changed there", note("a"), note("a"), note("b"), changed("a", "b")},
		{"changed here", note("a"), note("b"), note("a"), changed("b", "a")},
		{"changed on both", note("a"), note("b"), note("c"), changed("b", "c")},
		{"different without a base", nil, note("a"), note("b"), changed("a", "b")},
		{"changed here and removed there", note("a"), note("b"), nil, Result{Action: ActionConflict, Reason: ReasonNoteChanged}},
		{"same change on both", note("a"), note("b"), note("b"), none},
		{"unchanged", note("a"), note("a"), note("a"), none},
		{"added", nil, nil, note("a"), Result{Action: ActionAdd, Merged: *note("a")}},
		{"removed there", note("a"), note("a"), nil, Result{Action: ActionDelete}},
		{"removed here", note("a"), nil, note("a"), none},
		{"removed here and changed there", note("a"), nil, note("b"), Result{Action: ActionConflict, Reason: ReasonDeletedHereChangedThere}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			check(t, Merge(planfile.KindNote, tc.base, tc.local, tc.incoming), tc.want)
		})
	}
}

func TestMergeIsDeterministic(t *testing.T) {
	t.Parallel()
	base := task()
	local := task(title("l"), status(domain.StatusDone), func(x *planfile.Task) { x.Position = 2 })
	incoming := task(title("i"), status(domain.StatusBlocked), description("d"), func(x *planfile.Task) {
		x.BlockedReason = "why"
		x.AcceptanceCriteria = "ac"
	})
	first := Merge(planfile.KindTask, ptr(base), ptr(local), ptr(incoming))
	if want := []string{"blocked_reason", "description", "acceptance_criteria"}; !slices.Equal(first.Changed, want) {
		t.Errorf("Changed = %v, want %v", first.Changed, want)
	}
	var conflicted []string
	for _, c := range first.Conflicts {
		conflicted = append(conflicted, c.Field)
	}
	if want := []string{"title", "status"}; !slices.Equal(conflicted, want) {
		t.Errorf("Conflicts = %v, want %v", conflicted, want)
	}
	for range 20 {
		check(t, Merge(planfile.KindTask, ptr(base), ptr(local), ptr(incoming)), first)
	}
	if !reflect.DeepEqual(base, task()) || local.Title != "l" || local.Description != "Description" || incoming.Title != "i" {
		t.Error("an input was changed")
	}
}

// randomValue returns a value for the field, from a small set so that edits
// often coincide with each other and with the old value.
func randomValue(r *rand.Rand, name string) string {
	n := r.IntN(3)
	switch name {
	case "implicit":
		return strconv.FormatBool(n == 0)
	case "position", "failure_count", "issue_number":
		return strconv.Itoa(n)
	case "created_at", "archived_at", "merged_at", "checked_at", "drift_flagged_at":
		if n == 0 {
			return ""
		}
		return time.Date(2026, 12, n, 0, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	case "pull_request":
		if n == 0 {
			return ""
		}
		return fmt.Sprintf(`{"provider":"github","namespace":"o","repository":"r","number":%d}`, n)
	case "depends_on":
		return []string{"", idB, idB + "\n" + idC}[n]
	}
	return []string{"", "a", "b\nc"}[n]
}

func randomEdit(t *testing.T, r *rand.Rand, in planfile.Record) planfile.Record {
	t.Helper()
	var edits []planfile.Field
	for _, f := range planfile.Fields(in) {
		if r.IntN(3) == 0 {
			edits = append(edits, planfile.Field{Name: f.Name, Value: randomValue(r, f.Name)})
		}
	}
	out, err := planfile.WithFields(in, edits)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestMergeRandomEdits(t *testing.T) {
	t.Parallel()
	records := []planfile.Record{
		planfile.Initiative{StableID: idA},
		planfile.Milestone{StableID: idA, Initiative: idB},
		task(),
		planfile.Note{StableID: idA, Task: idB, NoteKind: domain.NoteGeneral},
		planfile.Document{StableID: idA, DocKind: domain.DocNote},
		planfile.Card{CardKind: "task", Owner: idA, Provider: "jira"},
		planfile.Source{Initiative: idA},
	}
	for i, start := range records {
		kind := start.Kind()
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewPCG(1, uint64(i)))
			for range 500 {
				base := randomEdit(t, r, start)
				x, y := randomEdit(t, r, base), randomEdit(t, r, base)

				check(t, Merge(kind, ptr(base), ptr(x), ptr(x)), Result{Action: ActionNone})

				var changed []string
				var differing []FieldConflict
				before := planfile.Fields(base)
				for j, f := range planfile.Fields(y) {
					if f != before[j] {
						changed = append(changed, f.Name)
						differing = append(differing, FieldConflict{f.Name, before[j].Value, f.Value})
					}
				}
				want := Result{Action: ActionNone}
				switch {
				case changed == nil:
				case kind == planfile.KindNote:
					want = Result{Action: ActionConflict, Conflicts: differing, Reason: ReasonNoteChanged}
				default:
					want = Result{Action: ActionUpdate, Merged: y, Changed: changed}
				}
				check(t, Merge(kind, ptr(base), ptr(base), ptr(y)), want)
				if t.Failed() {
					t.Fatalf("base %#v\nx %#v\ny %#v", base, x, y)
				}
			}
		})
	}
}
