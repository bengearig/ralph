package storetest

import (
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/store"
)

var syncBaseTime = time.Date(2030, 6, 7, 12, 0, 0, 123456789, time.UTC)

func syncBaseRow(kind, key, content string, offset time.Duration) store.SyncBaseRow {
	return store.SyncBaseRow{Kind: kind, Key: key, Content: content, SyncedAt: syncBaseTime.Add(offset)}
}

func listSyncBase(t *testing.T, st store.Store, projectID int64) []store.SyncBaseRow {
	t.Helper()
	rows, err := st.ListSyncBase(t.Context(), projectID)
	noErr(t, "ListSyncBase", err)
	if rows == nil {
		t.Fatal("ListSyncBase returned nil, want an empty slice")
	}
	return rows
}

func wantSyncBase(t *testing.T, label string, got, want []store.SyncBaseRow) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: got %d rows %+v, want %d %+v", label, len(got), got, len(want), want)
	}
	for i := range want {
		if got[i].Kind != want[i].Kind || got[i].Key != want[i].Key || got[i].Content != want[i].Content {
			t.Fatalf("%s: row %d = %+v, want %+v", label, i, got[i], want[i])
		}
		sameTime(t, label+" synced time", got[i].SyncedAt, want[i].SyncedAt)
	}
}

var syncBaseCases = []Case{
	{
		Name:   "save-then-list-returns-the-rows-ordered-by-kind-then-key",
		Covers: []string{"SaveSyncBase", "ListSyncBase"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			wantSyncBase(t, "before saving", listSyncBase(t, st, p.ID), []store.SyncBaseRow{})
			rows := []store.SyncBaseRow{
				syncBaseRow("task", "b", "task b", 3*time.Second),
				syncBaseRow("milestone", "z", "milestone z", time.Second),
				syncBaseRow("task", "a", "task a", 2*time.Second),
				syncBaseRow("card", "jira/RAL-1", "", 0),
			}
			noErr(t, "SaveSyncBase", st.SaveSyncBase(t.Context(), p.ID, rows))
			wantSyncBase(t, "after saving", listSyncBase(t, st, p.ID), []store.SyncBaseRow{rows[3], rows[1], rows[2], rows[0]})
		},
	},
	{
		Name:   "saving-the-same-key-replaces-its-content-and-time",
		Covers: []string{"SaveSyncBase", "ListSyncBase"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			other := syncBaseRow("task", "b", "other", time.Second)
			noErr(t, "SaveSyncBase", st.SaveSyncBase(t.Context(), p.ID, []store.SyncBaseRow{syncBaseRow("task", "a", "old", 0), other}))
			replaced := syncBaseRow("task", "a", "new", time.Hour)
			noErr(t, "SaveSyncBase again", st.SaveSyncBase(t.Context(), p.ID, []store.SyncBaseRow{replaced}))
			wantSyncBase(t, "after replacing", listSyncBase(t, st, p.ID), []store.SyncBaseRow{replaced, other})
		},
	},
	{
		Name:   "delete-removes-only-the-named-rows",
		Covers: []string{"DeleteSyncBase", "SaveSyncBase", "ListSyncBase"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			rows := []store.SyncBaseRow{
				syncBaseRow("document", "a", "a", 0),
				syncBaseRow("task", "a", "a", time.Second),
				syncBaseRow("task", "b", "b", 2*time.Second),
			}
			noErr(t, "SaveSyncBase", st.SaveSyncBase(t.Context(), p.ID, rows))
			noErr(t, "DeleteSyncBase", st.DeleteSyncBase(t.Context(), p.ID, []store.SyncBaseKey{
				{Kind: "task", Key: "a"}, {Kind: "task", Key: "missing"}, {Kind: "source", Key: "b"},
			}))
			wantSyncBase(t, "after deleting", listSyncBase(t, st, p.ID), []store.SyncBaseRow{rows[0], rows[2]})
			noErr(t, "DeleteSyncBase none", st.DeleteSyncBase(t.Context(), p.ID, nil))
			wantSyncBase(t, "after deleting none", listSyncBase(t, st, p.ID), []store.SyncBaseRow{rows[0], rows[2]})
		},
	},
	{
		Name:   "rows-are-scoped-to-the-project",
		Covers: []string{"SaveSyncBase", "ListSyncBase", "DeleteSyncBase"},
		Run: func(t *testing.T, st store.Store) {
			first := newProject(t, st)
			second := newProject(t, st)
			a := syncBaseRow("task", "same", "first", 0)
			b := syncBaseRow("task", "same", "second", time.Second)
			noErr(t, "SaveSyncBase first", st.SaveSyncBase(t.Context(), first.ID, []store.SyncBaseRow{a}))
			noErr(t, "SaveSyncBase second", st.SaveSyncBase(t.Context(), second.ID, []store.SyncBaseRow{b}))
			wantSyncBase(t, "first", listSyncBase(t, st, first.ID), []store.SyncBaseRow{a})
			wantSyncBase(t, "second", listSyncBase(t, st, second.ID), []store.SyncBaseRow{b})
			noErr(t, "DeleteSyncBase first", st.DeleteSyncBase(t.Context(), first.ID, []store.SyncBaseKey{{Kind: "task", Key: "same"}}))
			wantSyncBase(t, "first after delete", listSyncBase(t, st, first.ID), []store.SyncBaseRow{})
			wantSyncBase(t, "second after delete", listSyncBase(t, st, second.ID), []store.SyncBaseRow{b})
		},
	},
	{
		Name:   "an-empty-save-is-a-no-op",
		Covers: []string{"SaveSyncBase", "ListSyncBase"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			noErr(t, "SaveSyncBase nil", st.SaveSyncBase(t.Context(), p.ID, nil))
			wantSyncBase(t, "after nil save", listSyncBase(t, st, p.ID), []store.SyncBaseRow{})
			row := syncBaseRow("initiative", "a", "a", 0)
			noErr(t, "SaveSyncBase", st.SaveSyncBase(t.Context(), p.ID, []store.SyncBaseRow{row}))
			noErr(t, "SaveSyncBase empty", st.SaveSyncBase(t.Context(), p.ID, []store.SyncBaseRow{}))
			wantSyncBase(t, "after empty save", listSyncBase(t, st, p.ID), []store.SyncBaseRow{row})
		},
	},
}
