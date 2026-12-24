package postgres

import (
	"fmt"
	"io/fs"
	"net/url"
	"testing"
	"testing/fstest"

	"github.com/bengearig/ralph/internal/store/postgres/postgrestest"
	"github.com/bengearig/ralph/internal/store/sqlmigrate"
)

func testOptions(schema string, more ...Option) []Option {
	return append([]Option{WithSchema(schema), WithMaxConns(postgrestest.MaxConns)}, more...)
}

func migrateOptions(schema string) []Option {
	return testOptions(schema, WithLockTimeout(postgrestest.MigrateLockTimeout))
}

func embeddedMigrations(t *testing.T) []sqlmigrate.Migration {
	t.Helper()
	ms, err := sqlmigrate.Load(migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

func migrationNames(ms []sqlmigrate.Migration) []string {
	var names []string
	for _, m := range ms {
		names = append(names, m.Name)
	}
	return names
}

// withOneMore is the embedded migrations followed by one of a newer build.
func withOneMore(t *testing.T, sql string) fs.FS {
	t.Helper()
	fsys := fstest.MapFS{}
	ms := embeddedMigrations(t)
	for _, m := range ms {
		fsys[sqlmigrate.Dir+"/"+m.Name] = &fstest.MapFile{Data: []byte(m.SQL)}
	}
	fsys[fmt.Sprintf("%s/%04d_extra.sql", sqlmigrate.Dir, len(ms)+1)] = &fstest.MapFile{Data: []byte(sql)}
	return fsys
}

func migrate(t *testing.T, url, schema string) []string {
	t.Helper()
	applied, err := Migrate(t.Context(), url, migrateOptions(schema)...)
	if err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return applied
}

func openStore(t *testing.T, url, schema string, more ...Option) *Store {
	t.Helper()
	s, err := Open(t.Context(), url, testOptions(schema, more...)...)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func migratedStore(t *testing.T, more ...Option) (s *Store, url, schema string) {
	t.Helper()
	url, schema = postgrestest.Schema(t)
	migrate(t, url, schema)
	return openStore(t, url, schema, more...), url, schema
}

// freshDatabase is a new database on the server, without the vector extension.
func freshDatabase(t *testing.T) string {
	t.Helper()
	server := postgrestest.URL(t)
	u, err := url.Parse(server)
	if err != nil || u.Scheme == "" {
		t.Fatalf("%s must be a postgres:// URL", postgrestest.URLVar)
	}
	name := postgrestest.Name("ralph_test_db_")
	postgrestest.Exec(t, server, `CREATE DATABASE `+name)
	t.Cleanup(func() { postgrestest.Exec(t, server, `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`) })
	u.Path = "/" + name
	return u.String()
}

func count(t *testing.T, s *Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.q.QueryRow(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func setMeta(t *testing.T, s *Store, key string) error {
	t.Helper()
	_, err := s.q.Exec(t.Context(), `INSERT INTO store_meta (key, value) VALUES ($1, 'v')`, key)
	return mapError(err, "setting "+key, false)
}

func metaKeys(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.q.Query(t.Context(), `SELECT key FROM store_meta ORDER BY key`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, k)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return keys
}
