package planmerge

import (
	"fmt"
	"slices"
	"time"

	"github.com/bengearig/ralph/internal/planfile"
)

// Action says what a merge does to the local resource.
type Action string

// The actions of a merge.
const (
	ActionNone     Action = "none"
	ActionAdd      Action = "add"
	ActionUpdate   Action = "update"
	ActionDelete   Action = "delete"
	ActionConflict Action = "conflict"
)

// Reason says why a merge leaves something for a person to settle.
type Reason string

// The reasons of a conflict.
const (
	ReasonBothChanged             Reason = "both_changed"
	ReasonDeletedHereChangedThere Reason = "deleted_here_changed_there"
	ReasonDeletedThereChangedHere Reason = "deleted_there_changed_here"
	ReasonNoteChanged             Reason = "note_changed"
)

// FieldConflict is a field whose local and incoming values cannot be merged.
type FieldConflict struct {
	Field    string
	Local    string
	Incoming string
}

// Result is the outcome of a merge.
type Result struct {
	Action Action
	// Merged is the record to hold locally: the incoming one of an add,
	// otherwise the local one with the Changed fields taken from incoming. It
	// is nil for a delete, a conflict over a deletion or a note, and none,
	// except where a local time stood against a different incoming one.
	Merged planfile.Record
	// Changed lists the fields an update takes from incoming.
	Changed []string
	// Conflicts holds the fields that keep their local value. With an update,
	// the resource is updated in part and is still in conflict.
	Conflicts []FieldConflict
	// Reason is set whenever the merge is in conflict, partial updates included.
	Reason Reason
}

type clockField struct {
	kind planfile.Kind
	name string
}

// clockFields holds the times each clone stamps from its own clock, so that two
// values are no disagreement. It says whether the later one stands; otherwise
// the earlier one does.
var clockFields = map[clockField]bool{
	{planfile.KindMilestone, "merged_at"}:     false,
	{planfile.KindInitiative, "archived_at"}:  false,
	{planfile.KindDocument, "archived_at"}:    false,
	{planfile.KindSource, "drift_flagged_at"}: false,
	{planfile.KindSource, "created_at"}:       false,
	{planfile.KindSource, "checked_at"}:       true,
}

// Merge merges one resource of the kind from the version last synced (base),
// the local one and the incoming one. A nil record is absent; the others are of
// the kind and share a key.
func Merge(kind planfile.Kind, base, local, incoming *planfile.Record) Result {
	b, l, in := deref(base), deref(local), deref(incoming)
	switch {
	case l == nil && in == nil:
		return Result{Action: ActionNone}
	case l == nil:
		switch {
		case b == nil:
			return Result{Action: ActionAdd, Merged: in}
		case equal(b, in):
			return Result{Action: ActionNone}
		}
		return Result{Action: ActionConflict, Reason: ReasonDeletedHereChangedThere}
	case in == nil:
		switch {
		case b == nil:
			return Result{Action: ActionNone}
		case equal(b, l):
			return Result{Action: ActionDelete}
		case kind == planfile.KindNote:
			return Result{Action: ActionConflict, Reason: ReasonNoteChanged}
		}
		return Result{Action: ActionConflict, Reason: ReasonDeletedThereChangedHere}
	case equal(l, in):
		return Result{Action: ActionNone}
	case kind == planfile.KindNote:
		// Notes are append-only, so no side of a difference is taken.
		_, conflicts, _ := compare(nil, l, in)
		return Result{Action: ActionConflict, Conflicts: conflicts, Reason: ReasonNoteChanged}
	}
	return mergeFields(b, l, in)
}

func mergeFields(base, local, incoming planfile.Record) Result {
	taken, conflicts, settled := compare(base, local, incoming)
	res := Result{Action: ActionNone, Conflicts: conflicts}
	if len(conflicts) > 0 {
		res.Action, res.Reason = ActionConflict, ReasonBothChanged
	}
	if len(taken) > 0 {
		res.Action = ActionUpdate
		for _, f := range taken {
			res.Changed = append(res.Changed, f.Name)
		}
	}
	if res.Action == ActionNone && !settled {
		return res
	}
	merged, err := planfile.WithFields(local, taken)
	if err != nil {
		// Only records of different kinds, which the caller must not pass.
		panic(fmt.Sprintf("planmerge: %v", err))
	}
	res.Merged = merged
	return res
}

// compare returns, in field order, the incoming fields to take and the fields
// in conflict. Without a base every difference is a conflict, except between
// two clock times, which settled reports.
func compare(base, local, incoming planfile.Record) (taken []planfile.Field, conflicts []FieldConflict, settled bool) {
	ours, theirs := planfile.Fields(local), planfile.Fields(incoming)
	var synced []planfile.Field
	if base != nil {
		synced = planfile.Fields(base)
	}
	for i, l := range ours {
		in := theirs[i]
		switch {
		case l == in:
		case synced != nil && l == synced[i]:
			taken = append(taken, in)
		case synced != nil && in == synced[i]:
		default:
			takeIncoming, ok := settleClock(clockField{local.Kind(), l.Name}, l.Value, in.Value)
			switch {
			case !ok:
				conflicts = append(conflicts, FieldConflict{Field: l.Name, Local: l.Value, Incoming: in.Value})
				continue
			case takeIncoming:
				taken = append(taken, in)
			}
			settled = true
		}
	}
	return taken, conflicts, settled
}

// settleClock picks between two times of a clock field. ok is false for any
// other field, and when a side holds no time.
func settleClock(field clockField, local, incoming string) (takeIncoming, ok bool) {
	later, ok := clockFields[field]
	if !ok {
		return false, false
	}
	// As text, times with fractions of different lengths do not sort by time.
	ours, err := time.Parse(time.RFC3339Nano, local)
	if err != nil {
		return false, false
	}
	theirs, err := time.Parse(time.RFC3339Nano, incoming)
	if err != nil {
		return false, false
	}
	if later {
		return theirs.After(ours), true
	}
	return theirs.Before(ours), true
}

func equal(a, b planfile.Record) bool {
	return slices.Equal(planfile.Fields(a), planfile.Fields(b))
}

func deref(r *planfile.Record) planfile.Record {
	if r == nil {
		return nil
	}
	return *r
}
