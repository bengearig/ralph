package plansync

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode"

	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/planfile"
)

// ChangeAction says what an import does to a resource.
type ChangeAction string

// The actions of a change.
const (
	ActionAdd    ChangeAction = "add"
	ActionUpdate ChangeAction = "update"
	ActionDelete ChangeAction = "delete"
)

// ConflictReason says why an import leaves something for a person to settle.
type ConflictReason string

// The reasons of a conflict.
const (
	ConflictBothChanged             ConflictReason = "both_changed"
	ConflictDeletedHereChangedThere ConflictReason = "deleted_here_changed_there"
	ConflictDeletedThereChangedHere ConflictReason = "deleted_there_changed_here"
	ConflictDeleteRefused           ConflictReason = "delete_refused"
	ConflictUnboundRepository       ConflictReason = "unbound_repository"
	ConflictNoteChanged             ConflictReason = "note_changed"
	ConflictDependencyCycle         ConflictReason = "dependency_cycle"
	ConflictIncompleteTask          ConflictReason = "incomplete_task"
)

var conflictPhrases = map[ConflictReason]string{
	ConflictBothChanged:             "changed on both sides",
	ConflictDeletedHereChangedThere: "deleted here, changed there",
	ConflictDeletedThereChangedHere: "deleted there, changed here",
	ConflictDeleteRefused:           "the delete was refused",
	ConflictUnboundRepository:       "its repository is not bound to this project",
	ConflictNoteChanged:             "a note was edited, and notes can only be added",
	ConflictDependencyCycle:         "it would make a dependency cycle",
	ConflictIncompleteTask:          "would leave the task without a description or acceptance criteria",
}

const maxConflictValueRunes = 200

// OneOffTask names the task of a one-off on an entry of one of its hidden
// resources, which the report then shows as part of that task.
type OneOffTask struct {
	Key, Ref, Title string
}

// Change is a resource an import adds, updates or deletes. Ref is its display
// ID in this clone, when it has one, and Key the key of its file.
type Change struct {
	Kind   planfile.Kind `json:"kind"`
	Key    string        `json:"key"`
	Ref    string        `json:"ref"`
	Title  string        `json:"title"`
	Action ChangeAction  `json:"action"`
	Fields []string      `json:"fields"`
	Notes  []string      `json:"notes"`
	// OneOff is set on a one-off's hidden resources.
	OneOff *OneOffTask `json:"-"`
}

// FieldConflict is a field with different values here and in the files.
type FieldConflict struct {
	Field    string `json:"field"`
	Local    string `json:"local"`
	Incoming string `json:"incoming"`
}

// Conflict is something an import could not apply without a person.
type Conflict struct {
	Kind   planfile.Kind   `json:"kind"`
	Key    string          `json:"key"`
	Ref    string          `json:"ref"`
	Title  string          `json:"title"`
	Reason ConflictReason  `json:"reason"`
	Detail string          `json:"detail"`
	Fields []FieldConflict `json:"fields"`
	// OneOff is set on a one-off's hidden resources.
	OneOff *OneOffTask `json:"-"`
}

// ImportReport says what an import did, or with DryRun would do. Its methods,
// its JSON and its rendering fold the entries that have a OneOff into the
// entry of that task and sort the changes and conflicts.
type ImportReport struct {
	Dir       string     `json:"dir"`
	DryRun    bool       `json:"dry_run"`
	Changes   []Change   `json:"changes"`
	Conflicts []Conflict `json:"conflicts"`
	Unchanged int        `json:"unchanged"`
	Notes     []string   `json:"notes"`
	// Stale lists the stores whose exports the files lack, when the files differ.
	Stale []StaleStore `json:"stale"`
	// Refused is whether stale files were not allowed, so nothing was applied.
	Refused bool `json:"-"`
}

// Counts returns the number of resources added, updated and deleted, and the
// number of conflicts.
func (r ImportReport) Counts() (added, updated, deleted, conflicts int) {
	n := r.normalized()
	for _, c := range n.Changes {
		switch c.Action {
		case ActionAdd:
			added++
		case ActionUpdate:
			updated++
		case ActionDelete:
			deleted++
		}
	}
	return added, updated, deleted, len(n.Conflicts)
}

// NeedsPerson reports whether any conflict is left to settle.
func (r ImportReport) NeedsPerson() bool { return len(r.Conflicts) > 0 }

// MarshalJSON implements json.Marshaler.
func (r ImportReport) MarshalJSON() ([]byte, error) {
	type plain ImportReport
	return json.Marshal(plain(r.normalized()))
}

// normalized returns a folded and sorted copy of the report with no nil slice.
func (r ImportReport) normalized() ImportReport {
	r.Changes = foldChanges(r.Changes)
	r.Conflicts = foldConflicts(r.Conflicts)
	r.Notes = append([]string{}, r.Notes...)
	r.Stale = append([]StaleStore{}, r.Stale...)
	return r
}

func foldChanges(in []Change) []Change {
	out := []Change{}
	var hidden []Change
	for _, c := range in {
		if c.OneOff != nil && c.Kind != planfile.KindTask {
			hidden = append(hidden, c)
			continue
		}
		c.Fields = append([]string{}, c.Fields...)
		c.Notes = append([]string{}, c.Notes...)
		c.OneOff = nil
		out = append(out, c)
	}
	slices.SortStableFunc(hidden, func(a, b Change) int {
		return compareEntries(a.Kind, a.Ref, a.Key, b.Kind, b.Ref, b.Key)
	})
	// The notes of a hidden resource are dropped, since they may name it.
	for _, h := range hidden {
		i := slices.IndexFunc(out, func(c Change) bool { return c.Kind == planfile.KindTask && c.Key == h.OneOff.Key })
		if i < 0 {
			i = len(out)
			out = append(out, Change{
				Kind: planfile.KindTask, Key: h.OneOff.Key, Ref: h.OneOff.Ref, Title: h.OneOff.Title,
				Action: ActionUpdate, Fields: []string{}, Notes: []string{},
			})
		}
		if out[i].Action != ActionUpdate {
			continue
		}
		for _, f := range h.Fields {
			if !slices.Contains(out[i].Fields, f) {
				out[i].Fields = append(out[i].Fields, f)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b Change) int {
		return compareEntries(a.Kind, a.Ref, a.Key, b.Kind, b.Ref, b.Key)
	})
	return out
}

func foldConflicts(in []Conflict) []Conflict {
	out := []Conflict{}
	var hidden []Conflict
	for _, c := range in {
		if c.OneOff != nil && c.Kind != planfile.KindTask {
			hidden = append(hidden, c)
			continue
		}
		c.Fields = append([]FieldConflict{}, c.Fields...)
		c.OneOff = nil
		out = append(out, c)
	}
	slices.SortStableFunc(hidden, func(a, b Conflict) int {
		return compareEntries(a.Kind, a.Ref, a.Key, b.Kind, b.Ref, b.Key)
	})
	// The detail of a hidden resource is dropped, since it may name it.
	for _, h := range hidden {
		i := slices.IndexFunc(out, func(c Conflict) bool {
			return c.Kind == planfile.KindTask && c.Key == h.OneOff.Key && c.Reason == h.Reason
		})
		if i < 0 {
			i = len(out)
			out = append(out, Conflict{
				Kind: planfile.KindTask, Key: h.OneOff.Key, Ref: h.OneOff.Ref, Title: h.OneOff.Title,
				Reason: h.Reason, Fields: []FieldConflict{},
			})
		}
		for _, f := range h.Fields {
			if !slices.Contains(out[i].Fields, f) {
				out[i].Fields = append(out[i].Fields, f)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b Conflict) int {
		return compareEntries(a.Kind, a.Ref, a.Key, b.Kind, b.Ref, b.Key)
	})
	return out
}

// compareEntries orders by kind, display ID and key. The display IDs of a kind
// share a prefix, so comparing lengths first orders them by number.
func compareEntries(aKind planfile.Kind, aRef, aKey string, bKind planfile.Kind, bRef, bKey string) int {
	return cmp.Or(
		cmp.Compare(kindIndex(aKind), kindIndex(bKind)),
		cmp.Compare(len(aRef), len(bRef)),
		cmp.Compare(aRef, bRef),
		cmp.Compare(aKey, bKey),
	)
}

// RenderImport writes the report as text, naming the plan directory dir.
func RenderImport(w io.Writer, report ImportReport, dir string) error {
	r := report.normalized()
	added, updated, deleted, conflicts := r.Counts()
	head := "imported"
	if r.DryRun {
		head = "would import"
	}
	noun := "conflicts"
	if conflicts == 1 {
		noun = "conflict"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s from %s: %d added, %d updated, %d deleted, %d unchanged, %d %s\n",
		head, oneLine(dir), added, updated, deleted, r.Unchanged, conflicts, noun)
	for _, c := range r.Changes {
		writeChange(&b, c)
	}
	for _, c := range r.Conflicts {
		writeConflict(&b, c)
	}
	for _, n := range r.Notes {
		fmt.Fprintln(&b, oneLine(n))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

var changeMarks = map[ChangeAction]string{ActionAdd: "+", ActionUpdate: "~", ActionDelete: "-"}

func entryHead(mark string, kind planfile.Kind, ref, title string) string {
	parts := []string{mark, string(kind)}
	for _, p := range []string{ref, oneLine(title)} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, " ")
}

func writeChange(b *strings.Builder, c Change) {
	b.WriteString(entryHead(changeMarks[c.Action], c.Kind, c.Ref, c.Title))
	if c.Action == ActionUpdate && len(c.Fields) > 0 {
		b.WriteString(": " + strings.Join(c.Fields, ", "))
	}
	b.WriteByte('\n')
	for _, n := range c.Notes {
		fmt.Fprintf(b, "  %s\n", oneLine(n))
	}
}

func writeConflict(b *strings.Builder, c Conflict) {
	b.WriteString(entryHead("!", c.Kind, c.Ref, c.Title))
	if len(c.Fields) > 0 {
		fields := make([]string, len(c.Fields))
		for i, f := range c.Fields {
			fields[i] = f.Field
		}
		b.WriteString(": " + strings.Join(fields, ", "))
	}
	fmt.Fprintf(b, " (%s)\n", cmp.Or(conflictPhrases[c.Reason], string(c.Reason)))
	if c.Detail != "" {
		fmt.Fprintf(b, "  %s\n", oneLine(c.Detail))
	}
	for _, f := range c.Fields {
		indent := "  "
		if len(c.Fields) > 1 {
			fmt.Fprintf(b, "  %s:\n", f.Field)
			indent = "    "
		}
		writeValue(b, indent+"local:", f.Local)
		writeValue(b, indent+"incoming:", f.Incoming)
	}
}

func writeValue(b *strings.Builder, label, value string) {
	b.WriteString(label)
	if v := []rune(oneLine(value)); len(v) > maxConflictValueRunes {
		b.WriteString(" " + string(v[:maxConflictValueRunes]) + "...")
	} else if len(v) > 0 {
		b.WriteString(" " + string(v))
	}
	b.WriteByte('\n')
}

// oneLine escapes line breaks and other control characters, so that values that
// differ only in them still look different.
func oneLine(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case unicode.IsControl(r) || r == '\u2028' || r == '\u2029':
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// NextSteps returns how to settle the report's conflicts, or the empty string
// when it has none. A conflict without a display ID can only be settled with
// --all.
func NextSteps(report ImportReport) string {
	conflicts := report.normalized().Conflicts
	if len(conflicts) == 0 {
		return ""
	}
	var b strings.Builder
	var seen []string
	all := false
	for _, c := range conflicts {
		switch {
		case c.Ref == "":
			all = true
		case !slices.Contains(seen, c.Ref):
			seen = append(seen, c.Ref)
			fmt.Fprintf(&b, "settle: %s plan import --take theirs|ours %s\n", names.Binary, c.Ref)
		}
	}
	if all {
		fmt.Fprintf(&b, "settle: %s plan import --all theirs|ours\n", names.Binary)
	}
	fmt.Fprintf(&b, "or edit it here with the usual commands and run %s plan import again\n", names.Binary)
	return b.String()
}
