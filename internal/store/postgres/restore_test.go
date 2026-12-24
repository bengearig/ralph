package postgres

import (
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/postgres/postgrestest"
	"github.com/bengearig/ralph/internal/store/storetest"
)

func restoreTarget(t *testing.T) storetest.RestoreTarget {
	t.Helper()
	s, _, schema := migratedStore(t)
	strs := func(t *testing.T, query string, args ...any) []string {
		t.Helper()
		return column(t, s, pgx.RowTo[string], query, args...)
	}
	return storetest.RestoreTarget{
		Store: s,
		Rows: func(t *testing.T) map[string]int64 {
			t.Helper()
			out := map[string]int64{}
			for _, table := range strs(t,
				`SELECT table_name FROM information_schema.tables WHERE table_schema = $1 AND table_name <> 'schema_migrations'`, schema) {
				out[table] = int64(count(t, s, `SELECT COUNT(*) FROM `+table))
			}
			return out
		},
		Counters: func(t *testing.T) map[string]int64 {
			t.Helper()
			out := map[string]int64{}
			for _, table := range restoredTables {
				sequence := strs(t, `SELECT pg_get_serial_sequence($1, 'id')`, table)[0]
				out[table] = int64(count(t, s, `SELECT CASE WHEN is_called THEN last_value ELSE last_value - 1 END FROM `+sequence))
			}
			return out
		},
		IDs: func(t *testing.T, table string) []int64 {
			t.Helper()
			return column(t, s, pgx.RowTo[int64], `SELECT id FROM `+table+` ORDER BY id`)
		},
		DeleteImports: func(t *testing.T) {
			t.Helper()
			if _, err := s.q.Exec(t.Context(), `DELETE FROM imports`); err != nil {
				t.Fatal(err)
			}
		},
	}
}

// column returns the values of a query of one column.
func column[T any](t *testing.T, s *Store, to pgx.RowToFunc[T], query string, args ...any) []T {
	t.Helper()
	rows, err := s.q.Query(t.Context(), query, args...)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, to)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRestore(t *testing.T) {
	t.Parallel()
	postgrestest.URL(t)
	storetest.RunRestore(t, restoreTarget)
}

func TestRestoreRefusesTextPostgresCannotHold(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	ctx := t.Context()
	p := testProject(t, s, "restore")
	for name, mutate := range map[string]func(*store.PlanSnapshot){
		"initiative slug": func(snap *store.PlanSnapshot) { snap.Initiatives[0].Slug = "secret\x00" },
		"task title":      func(snap *store.PlanSnapshot) { snap.Tasks[0].Title = "secret\xff" },
		"metadata value":  func(snap *store.PlanSnapshot) { snap.Meta["alpha"] = "secret\x00" },
	} {
		snap := storetest.Snapshot(t, p.ID)
		mutate(&snap)
		err := s.InTx(ctx, func(tx store.Store) error {
			err := tx.(store.Restorer).RestorePlan(ctx, snap)
			if !errors.Is(err, domain.ErrInvalid) || strings.Contains(err.Error(), "secret") {
				t.Errorf("%s: err = %v, want %v without the value", name, err, domain.ErrInvalid)
			}
			// The failed restore is undone alone.
			_, err = tx.SetMetaIfAbsent(ctx, name, "v")
			return err
		})
		if err != nil {
			t.Errorf("%s: the transaction is unusable: %v", name, err)
		}
		if n := count(t, s, `SELECT COUNT(*) FROM initiatives`); n != 0 {
			t.Errorf("%s: %d initiatives after a refused restore", name, n)
		}
	}
}
