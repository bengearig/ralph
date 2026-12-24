package storetest

import (
	"slices"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func originID(kind domain.Kind, entityID int64, storeID string, display int64) store.OriginID {
	return store.OriginID{Kind: kind, EntityID: entityID, StoreID: storeID, Display: display}
}

func wantOriginIDs(t *testing.T, label string, got []store.OriginID, err error, want ...store.OriginID) {
	t.Helper()
	noErr(t, label, err)
	if got == nil {
		t.Fatalf("%s: got nil, want a slice", label)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%s = %+v, want %+v", label, got, want)
	}
}

// originTree is a project with one resource of each kind that has origin IDs,
// with a row for each, and a project-wide document that came from the initiative.
type originTree struct {
	projectID                                       int64
	initiative, milestone, task, note, doc, promote store.OriginID
}

func (o originTree) rows() []store.OriginID {
	return []store.OriginID{o.doc, o.promote, o.initiative, o.milestone, o.note, o.task}
}

func newOriginTree(t *testing.T, st store.Store) originTree {
	t.Helper()
	p := newProject(t, st)
	i := newInitiative(t, st, p.ID)
	m := newMilestone(t, st, i.ID, 1)
	task := newTask(t, st, m.ID, 1)
	n := newNote(t, st, task.ID)
	d := newDocument(t, st, p.ID, &i.ID)
	promoted := newDocument(t, st, p.ID, &i.ID)
	noErr(t, "SetDocumentScope", st.SetDocumentScope(t.Context(), promoted.ID, nil, &i.ID, ""))
	o := originTree{
		projectID:  p.ID,
		initiative: originID(domain.KindInitiative, i.ID, "other", 11),
		milestone:  originID(domain.KindMilestone, m.ID, "other", 12),
		task:       originID(domain.KindTask, task.ID, "other", 13),
		note:       originID(domain.KindNote, n.ID, "other", 14),
		doc:        originID(domain.KindDocument, d.ID, "other", 15),
		promote:    originID(domain.KindDocument, promoted.ID, "other", 16),
	}
	noErr(t, "SaveOriginIDs", st.SaveOriginIDs(t.Context(), o.rows()))
	return o
}

// deleteCase deletes one resource of a tree and wants only the rows of kept left.
func deleteCase(name, method string, del func(store.Store, *testing.T, originTree) error, kept func(originTree) []store.OriginID) Case {
	return Case{
		Name:   name,
		Covers: []string{method, "SaveOriginIDs", "ListOriginIDs", "ListOriginIDsByProject"},
		Run: func(t *testing.T, st store.Store) {
			o := newOriginTree(t, st)
			other := newOriginTree(t, st)
			noErr(t, method, del(st, t, o))
			want := kept(o)
			got, err := st.ListOriginIDsByProject(t.Context(), o.projectID)
			wantOriginIDs(t, "project", got, err, want...)
			// The project list hides rows whose resource is gone.
			for _, row := range o.rows() {
				var left []store.OriginID
				if slices.Contains(want, row) {
					left = []store.OriginID{row}
				}
				got, err := st.ListOriginIDs(t.Context(), row.Kind, row.EntityID)
				wantOriginIDs(t, string(row.Kind), got, err, left...)
			}
			got, err = st.ListOriginIDsByProject(t.Context(), other.projectID)
			wantOriginIDs(t, "other project", got, err, other.rows()...)
		},
	}
}

var originIDCases = []Case{
	{
		Name:   "list-all-includes-every-project",
		Covers: []string{"ListAllOriginIDs", "SaveOriginIDs"},
		Run: func(t *testing.T, st store.Store) {
			got, err := st.ListAllOriginIDs(t.Context())
			wantOriginIDs(t, "ListAllOriginIDs of a new store", got, err)
			first := originID(domain.KindTask, 1, "aaa", 5)
			second := originID(domain.KindTask, 1, "bbb", 6)
			third := originID(domain.KindDocument, missingID, "aaa", 7)
			noErr(t, "SaveOriginIDs", st.SaveOriginIDs(t.Context(), []store.OriginID{second, first, third}))
			got, err = st.ListAllOriginIDs(t.Context())
			wantOriginIDs(t, "ListAllOriginIDs", got, err, third, first, second)
		},
	},
	{
		Name:   "list-of-a-resource-is-ordered-by-origin-store",
		Covers: []string{"SaveOriginIDs", "ListOriginIDs"},
		Run: func(t *testing.T, st store.Store) {
			got, err := st.ListOriginIDs(t.Context(), domain.KindTask, 1)
			wantOriginIDs(t, "before saving", got, err)
			c := originID(domain.KindTask, 1, "ccc", 3)
			a := originID(domain.KindTask, 1, "aaa", 7)
			b := originID(domain.KindTask, 1, "bbb", 5)
			noErr(t, "SaveOriginIDs", st.SaveOriginIDs(t.Context(), []store.OriginID{
				c, a, b, originID(domain.KindTask, 2, "aaa", 1), originID(domain.KindNote, 1, "aaa", 2),
			}))
			got, err = st.ListOriginIDs(t.Context(), domain.KindTask, 1)
			wantOriginIDs(t, "after saving", got, err, a, b, c)
		},
	},
	{
		Name:   "saving-the-same-key-replaces-its-display-number",
		Covers: []string{"SaveOriginIDs", "ListOriginIDs"},
		Run: func(t *testing.T, st store.Store) {
			other := originID(domain.KindTask, 1, "bbb", 2)
			noErr(t, "SaveOriginIDs", st.SaveOriginIDs(t.Context(), []store.OriginID{originID(domain.KindTask, 1, "aaa", 1), other}))
			replaced := originID(domain.KindTask, 1, "aaa", 9)
			noErr(t, "SaveOriginIDs again", st.SaveOriginIDs(t.Context(), []store.OriginID{replaced}))
			got, err := st.ListOriginIDs(t.Context(), domain.KindTask, 1)
			wantOriginIDs(t, "after replacing", got, err, replaced, other)
		},
	},
	{
		Name:   "list-of-a-project-holds-only-its-resources-in-order",
		Covers: []string{"SaveOriginIDs", "ListOriginIDsByProject"},
		Run: func(t *testing.T, st store.Store) {
			first := newOriginTree(t, st)
			second := newOriginTree(t, st)
			more := originID(domain.KindTask, first.task.EntityID, "another", 99)
			noErr(t, "SaveOriginIDs", st.SaveOriginIDs(t.Context(), []store.OriginID{more}))

			got, err := st.ListOriginIDsByProject(t.Context(), first.projectID)
			wantOriginIDs(t, "first", got, err, first.doc, first.promote, first.initiative, first.milestone, first.note, more, first.task)
			got, err = st.ListOriginIDsByProject(t.Context(), second.projectID)
			wantOriginIDs(t, "second", got, err, second.rows()...)
			got, err = st.ListOriginIDsByProject(t.Context(), newProject(t, st).ID)
			wantOriginIDs(t, "empty project", got, err)
		},
	},
	{
		Name:   "delete-removes-only-the-named-rows",
		Covers: []string{"DeleteOriginIDs", "SaveOriginIDs", "ListOriginIDs"},
		Run: func(t *testing.T, st store.Store) {
			a := originID(domain.KindTask, 1, "aaa", 1)
			b := originID(domain.KindTask, 1, "bbb", 2)
			noErr(t, "SaveOriginIDs", st.SaveOriginIDs(t.Context(), []store.OriginID{a, b}))
			noErr(t, "DeleteOriginIDs", st.DeleteOriginIDs(t.Context(), []store.OriginID{
				originID(domain.KindTask, 1, "aaa", 0), originID(domain.KindNote, 1, "bbb", 2), originID(domain.KindTask, 2, "bbb", 2),
			}))
			got, err := st.ListOriginIDs(t.Context(), domain.KindTask, 1)
			wantOriginIDs(t, "after deleting", got, err, b)
		},
	},
	{
		Name:   "an-empty-save-or-delete-is-a-no-op",
		Covers: []string{"SaveOriginIDs", "DeleteOriginIDs", "ListOriginIDs"},
		Run: func(t *testing.T, st store.Store) {
			row := originID(domain.KindDocument, 1, "aaa", 1)
			noErr(t, "SaveOriginIDs", st.SaveOriginIDs(t.Context(), []store.OriginID{row}))
			noErr(t, "SaveOriginIDs nil", st.SaveOriginIDs(t.Context(), nil))
			noErr(t, "DeleteOriginIDs nil", st.DeleteOriginIDs(t.Context(), nil))
			got, err := st.ListOriginIDs(t.Context(), domain.KindDocument, 1)
			wantOriginIDs(t, "after", got, err, row)
		},
	},
	deleteCase("deleting-an-initiative-removes-the-rows-of-what-goes-with-it", "DeleteInitiative",
		func(st store.Store, t *testing.T, o originTree) error {
			return st.DeleteInitiative(t.Context(), o.initiative.EntityID)
		},
		func(o originTree) []store.OriginID { return []store.OriginID{o.promote} }),
	deleteCase("deleting-a-milestone-removes-its-rows-and-those-below", "DeleteMilestone",
		func(st store.Store, t *testing.T, o originTree) error {
			return st.DeleteMilestone(t.Context(), o.milestone.EntityID)
		},
		func(o originTree) []store.OriginID { return []store.OriginID{o.doc, o.promote, o.initiative} }),
	deleteCase("deleting-a-task-removes-its-rows-and-those-of-its-notes", "DeleteTask",
		func(st store.Store, t *testing.T, o originTree) error {
			return st.DeleteTask(t.Context(), o.task.EntityID)
		},
		func(o originTree) []store.OriginID {
			return []store.OriginID{o.doc, o.promote, o.initiative, o.milestone}
		}),
	deleteCase("deleting-a-note-removes-its-rows", "DeleteTaskNote",
		func(st store.Store, t *testing.T, o originTree) error {
			return st.DeleteTaskNote(t.Context(), o.note.EntityID)
		},
		func(o originTree) []store.OriginID {
			return []store.OriginID{o.doc, o.promote, o.initiative, o.milestone, o.task}
		}),
	deleteCase("deleting-a-document-removes-its-rows", "DeleteDocument",
		func(st store.Store, t *testing.T, o originTree) error {
			return st.DeleteDocument(t.Context(), o.doc.EntityID)
		},
		func(o originTree) []store.OriginID {
			return []store.OriginID{o.promote, o.initiative, o.milestone, o.note, o.task}
		}),
}
