package sqlite

import (
	"testing"

	"github.com/bengearig/ralph/internal/store/storetest"
)

const insertSyncBase = `INSERT INTO plan_sync_base (project_id, kind, stable_id, content, synced_at) VALUES (?, 'task', 'k', 'c', 'x')`

func TestSyncBaseTable(t *testing.T) {
	t.Parallel()

	t.Run("exists", func(t *testing.T) {
		t.Parallel()
		s, _ := restoreStore(t)
		var n int
		if err := s.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'plan_sync_base'`).Scan(&n); err != nil || n != 1 {
			t.Fatalf("table count %d, err %v", n, err)
		}
	})

	t.Run("a duplicate key fails", func(t *testing.T) {
		t.Parallel()
		s, p := restoreStore(t)
		if _, err := s.db.ExecContext(t.Context(), insertSyncBase, p.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(t.Context(), insertSyncBase, p.ID); err == nil {
			t.Fatal("duplicate (project, kind, stable_id) insert succeeded")
		}
	})

	t.Run("deleting the project deletes its rows", func(t *testing.T) {
		t.Parallel()
		s, p := restoreStore(t)
		if _, err := s.db.ExecContext(t.Context(), insertSyncBase, p.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(t.Context(), `DELETE FROM projects WHERE id = ?`, p.ID); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := s.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM plan_sync_base`).Scan(&n); err != nil || n != 0 {
			t.Fatalf("rows after project delete: %d, err %v", n, err)
		}
	})
}

func TestRestorePlanLeavesSyncBaseEmpty(t *testing.T) {
	t.Parallel()
	s, p := restoreStore(t)
	if err := s.RestorePlan(t.Context(), storetest.Snapshot(t, p.ID)); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListSyncBase(t.Context(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("sync base after RestorePlan = %+v, want empty", rows)
	}
}
