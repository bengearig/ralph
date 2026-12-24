package postgres

import (
	"database/sql"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/store/sqlite"
)

// Each entry is a table, or a table.column, that only one store has, or that is
// left out of the comparison.
var (
	sqliteOnly = []string{
		// The FTS5 index of chunks and its shadow tables.
		"chunks_fts", "chunks_fts_config", "chunks_fts_data", "chunks_fts_docsize", "chunks_fts_idx",
	}
	// The text that keyword search indexes.
	postgresOnly = []string{"chunks.words"}
	// Each store keeps its own migration history.
	notCompared = []string{"schema_migrations"}
)

func TestSchemaMatchesSQLite(t *testing.T) {
	t.Parallel()
	s, _, schema := migratedStore(t)

	want := sqliteSchema(t)
	rows, err := s.q.Query(t.Context(),
		`SELECT table_name, column_name FROM information_schema.columns WHERE table_schema = $1`, schema)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string][]string{}
	for rows.Next() {
		var table, column string
		if err := rows.Scan(&table, &column); err != nil {
			t.Fatal(err)
		}
		got[table] = append(got[table], column)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}

	for _, table := range notCompared {
		if want[table] == nil || got[table] == nil {
			t.Errorf("%s is left out of the comparison but is not in both schemas", table)
		}
		delete(want, table)
		delete(got, table)
	}
	for _, c := range []struct {
		where, missingFrom string
		have, other        map[string][]string
		allowed            []string
	}{
		{"SQLite", "Postgres", want, got, sqliteOnly},
		{"Postgres", "SQLite", got, want, postgresOnly},
	} {
		extra := onlyIn(c.have, c.other)
		for _, name := range extra {
			if !slices.Contains(c.allowed, name) {
				t.Errorf("%s is in %s but not in %s", name, c.where, c.missingFrom)
			}
		}
		for _, name := range c.allowed {
			if !slices.Contains(extra, name) {
				t.Errorf("%s is listed as only in %s but is not", name, c.where)
			}
		}
	}
}

// onlyIn names, in order, the tables of a that b lacks, and the columns that b
// lacks of the tables both have.
func onlyIn(a, b map[string][]string) []string {
	var names []string
	for _, table := range slices.Sorted(maps.Keys(a)) {
		if b[table] == nil {
			names = append(names, table)
			continue
		}
		for _, column := range slices.Sorted(slices.Values(a[table])) {
			if !slices.Contains(b[table], column) {
				names = append(names, table+"."+column)
			}
		}
	}
	return names
}

// sqliteSchema maps each table of a new SQLite store to its columns.
func sqliteSchema(t *testing.T) map[string][]string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "parity.db")
	s, err := sqlite.Open(t.Context(), path, sqlite.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	// The sqlite package registers the driver.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(t.Context(),
		`SELECT m.name, p.name FROM sqlite_schema m JOIN pragma_table_info(m.name) p WHERE m.type = 'table'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	tables := map[string][]string{}
	for rows.Next() {
		var table, column string
		if err := rows.Scan(&table, &column); err != nil {
			t.Fatal(err)
		}
		// SQLite's own tables.
		if !strings.HasPrefix(table, "sqlite_") {
			tables[table] = append(tables[table], column)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return tables
}
