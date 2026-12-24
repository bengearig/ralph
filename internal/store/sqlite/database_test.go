package sqlite

import (
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/storetest"
)

// The tables that are SQLite's own way of storing, which a copy has no say in.
var adapterTables = []string{
	"schema_migrations", "chunks_fts", "chunks_fts_config", "chunks_fts_data", "chunks_fts_docsize", "chunks_fts_idx",
}

// A copied table's rows that are left behind.
var leftBehindRows = map[string]string{"card_jobs": "state IN ('queued', 'running')"}

// Columns that hold their default in every copied row.
var alwaysDefault = []string{
	// A finished job holds no claim.
	"card_jobs.claimed_until",
}

type column struct {
	name     string
	fallback *string
}

func queryRows(t *testing.T, s *Store, query string) [][]any {
	t.Helper()
	rows, err := s.db.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	names, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out [][]any
	for rows.Next() {
		values := make([]any, len(names))
		dest := make([]any, len(names))
		for i := range values {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			t.Fatal(err)
		}
		out = append(out, values)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func tableColumns(t *testing.T, s *Store, table string) []column {
	t.Helper()
	var out []column
	for _, row := range queryRows(t, s, `SELECT name, dflt_value FROM pragma_table_info('`+table+`')`) {
		c := column{name: fmt.Sprint(row[0])}
		if row[1] != nil {
			fallback := fmt.Sprint(row[1])
			c.fallback = &fallback
		}
		out = append(out, c)
	}
	return out
}

// copiedRows is every row and column of the table that a copy carries.
func copiedRows(t *testing.T, s *Store, table string) [][]any {
	t.Helper()
	query := `SELECT * FROM ` + table
	if skip, ok := leftBehindRows[table]; ok {
		query += ` WHERE NOT (` + skip + `)`
	}
	var order []string
	for i := range tableColumns(t, s, table) {
		order = append(order, strconv.Itoa(i+1))
	}
	return queryRows(t, s, query+` ORDER BY `+strings.Join(order, ", "))
}

// A new table must be listed in store.CopiedTables or store.LeftBehindTables. A
// new column of a copied table must be set by storetest.Populate, which makes
// this test fail until the copy carries it.
func TestDatabaseCopyCoversTheSchema(t *testing.T) {
	t.Parallel()
	source := openStore(t, filepath.Join(t.TempDir(), "source.db"))
	target := openStore(t, filepath.Join(t.TempDir(), "target.db"))

	var tables []string
	for _, row := range queryRows(t, source,
		`SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`) {
		tables = append(tables, fmt.Sprint(row[0]))
	}
	listed := slices.Concat(store.CopiedTables, store.LeftBehindTables, adapterTables)
	for _, table := range tables {
		if !slices.Contains(listed, table) {
			t.Errorf("table %s is neither copied nor listed as left behind", table)
		}
	}
	seen := map[string]bool{}
	for _, table := range listed {
		if !slices.Contains(tables, table) {
			t.Errorf("%s is listed but is not a table", table)
		}
		if seen[table] {
			t.Errorf("table %s is listed twice", table)
		}
		seen[table] = true
	}

	storetest.Populate(t, source)
	d, err := store.ReadDatabase(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	if err := target.RestoreDatabase(t.Context(), d); err != nil {
		t.Fatal(err)
	}

	for _, table := range store.CopiedTables {
		for _, c := range tableColumns(t, source, table) {
			name := table + "." + c.name
			set := `"` + c.name + `" IS NOT NULL AND "` + c.name + `" IS NOT '' AND "` + c.name + `" IS NOT 0`
			if c.fallback != nil {
				set = `"` + c.name + `" IS NOT NULL AND "` + c.name + `" IS NOT ` + *c.fallback
			}
			if skip, ok := leftBehindRows[table]; ok {
				set += ` AND NOT (` + skip + `)`
			}
			n := queryRows(t, source, `SELECT COUNT(*) FROM `+table+` WHERE `+set)[0][0]
			if isSet := n != int64(0); isSet == slices.Contains(alwaysDefault, name) {
				t.Errorf("%s: %v copied rows set it; storetest.Populate must, unless it is listed in alwaysDefault", name, n)
			}
		}
		if got, want := copiedRows(t, target, table), copiedRows(t, source, table); !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %v\nwant %v", table, got, want)
		}
	}
}
