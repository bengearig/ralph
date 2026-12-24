package sqlite

import (
	"path/filepath"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store/storetest"
)

func restoreStore(t *testing.T) (*Store, domain.Project) {
	t.Helper()
	s := openStore(t, filepath.Join(t.TempDir(), "ralph.db"))
	p := domain.Project{Slug: "restore", Name: "Restore"}
	if err := s.CreateProject(t.Context(), &p); err != nil {
		t.Fatal(err)
	}
	return s, p
}

func TestRestore(t *testing.T) {
	t.Parallel()
	storetest.RunRestore(t, func(t *testing.T) storetest.RestoreTarget {
		s := openStore(t, filepath.Join(t.TempDir(), "ralph.db"))
		ints := func(t *testing.T, query string) []int64 {
			t.Helper()
			rows, err := s.db.QueryContext(t.Context(), query)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = rows.Close() }()
			var out []int64
			for rows.Next() {
				var v int64
				if err := rows.Scan(&v); err != nil {
					t.Fatal(err)
				}
				out = append(out, v)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			return out
		}
		names := func(t *testing.T) []string {
			t.Helper()
			rows, err := s.db.QueryContext(t.Context(),
				`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = rows.Close() }()
			var out []string
			for rows.Next() {
				var n string
				if err := rows.Scan(&n); err != nil {
					t.Fatal(err)
				}
				out = append(out, n)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			return out
		}
		return storetest.RestoreTarget{
			Store: s,
			Rows: func(t *testing.T) map[string]int64 {
				t.Helper()
				out := map[string]int64{}
				for _, n := range names(t) {
					out[n] = ints(t, `SELECT COUNT(*) FROM "`+n+`"`)[0]
				}
				return out
			},
			Counters: func(t *testing.T) map[string]int64 {
				t.Helper()
				out := map[string]int64{}
				for _, table := range restoredTables {
					out[table] = ints(t, `SELECT COALESCE(MAX(seq), 0) FROM sqlite_sequence WHERE name = '`+table+`'`)[0]
				}
				return out
			},
			IDs: func(t *testing.T, table string) []int64 {
				t.Helper()
				return ints(t, `SELECT id FROM `+table+` ORDER BY id`)
			},
			DeleteImports: func(t *testing.T) {
				t.Helper()
				if _, err := s.db.ExecContext(t.Context(), `DELETE FROM imports`); err != nil {
					t.Fatal(err)
				}
			},
			CountersRollBack: true,
		}
	})
}
