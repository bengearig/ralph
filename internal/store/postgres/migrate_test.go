package postgres

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/postgres/postgrestest"
)

const extraTable = `CREATE TABLE extra (id bigint);`

func TestMigrateFromEmptyThenAgain(t *testing.T) {
	t.Parallel()
	url, schema := postgrestest.Schema(t)
	all := migrationNames(embeddedMigrations(t))
	if got := migrate(t, url, schema); !slices.Equal(got, all) {
		t.Errorf("applied %v, want %v", got, all)
	}
	s := openStore(t, url, schema)
	record := func() (rows int, at string) {
		if err := s.q.QueryRow(t.Context(), `SELECT COUNT(*), MAX(applied_at) FROM schema_migrations`).Scan(&rows, &at); err != nil {
			t.Fatal(err)
		}
		return rows, at
	}
	rows, at := record()
	if rows != len(all) {
		t.Errorf("recorded %d migrations, want %d", rows, len(all))
	}
	if _, err := time.Parse(time.RFC3339Nano, at); err != nil {
		t.Errorf("applied_at = %q: %v", at, err)
	}
	if got := migrate(t, url, schema); len(got) != 0 {
		t.Errorf("second run applied %v, want nothing", got)
	}
	if rows2, at2 := record(); rows2 != rows || at2 != at {
		t.Errorf("second run changed the record from %d, %s to %d, %s", rows, at, rows2, at2)
	}
}

func TestOpenRefusesADatabaseThatIsBehindOrAhead(t *testing.T) {
	t.Parallel()
	url, schema := postgrestest.Schema(t)
	n := len(embeddedMigrations(t))
	newer := withOneMore(t, extraTable)

	refused := func(err error, wants ...string) {
		t.Helper()
		if err == nil {
			t.Fatal("no error")
		}
		for _, want := range wants {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q lacks %q", err, want)
			}
		}
	}

	_, err := Open(t.Context(), url, testOptions(schema)...)
	refused(err, "database schema version 0 is behind this build", "run 'ralph db migrate'")
	if !errors.Is(err, ErrSchemaBehind) || errors.Is(err, ErrSchemaNewer) {
		t.Errorf("err = %v, want ErrSchemaBehind", err)
	}
	var exists bool
	observer, err := connect(t.Context(), url, testOptions(schema)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(observer.pool.Close)
	if err := observer.q.QueryRow(t.Context(), `SELECT to_regnamespace($1) IS NOT NULL`, schema).Scan(&exists); err != nil || exists {
		t.Errorf("after Open the schema exists = %v, %v; want Open to write nothing", exists, err)
	}

	migrate(t, url, schema)
	_, err = openWith(t.Context(), url, newer, testOptions(schema)...)
	refused(err, "is behind this build", "run 'ralph db migrate'")

	applied, err := migrateWith(t.Context(), url, newer, migrateOptions(schema)...)
	if err != nil || len(applied) != 1 {
		t.Fatalf("upgrading applied %v, %v, want only the new migration", applied, err)
	}
	if have, err := observer.schemaVersion(t.Context()); err != nil || have != n+1 {
		t.Fatalf("version = %d, %v, want %d", have, err, n+1)
	}

	_, err = Open(t.Context(), url, testOptions(schema)...)
	refused(err, "is newer than this build supports", "upgrade ralph")
	if !errors.Is(err, ErrSchemaNewer) || errors.Is(err, ErrSchemaBehind) {
		t.Errorf("err = %v, want ErrSchemaNewer", err)
	}
	_, err = Migrate(t.Context(), url, migrateOptions(schema)...)
	refused(err, "is newer than this build supports", "upgrade ralph")
}

func TestAFailedMigrationLeavesNothing(t *testing.T) {
	t.Parallel()
	s, url, schema := migratedStore(t)
	applied, err := migrateWith(t.Context(), url, withOneMore(t, extraTable+` SELECT 1/0;`), migrateOptions(schema)...)
	if err == nil || !strings.Contains(err.Error(), "applying migration") || len(applied) != 0 {
		t.Errorf("applied %v, %v, want a failure applying the migration", applied, err)
	}
	if got := count(t, s, `SELECT COUNT(*) FROM schema_migrations`); got != len(embeddedMigrations(t)) {
		t.Errorf("recorded %d migrations after the failure", got)
	}
	if got := count(t, s, `SELECT COUNT(*) FROM pg_tables WHERE schemaname = $1 AND tablename = 'extra'`, schema); got != 0 {
		t.Error("the failed migration left its table")
	}
}

func migrateTwice(t *testing.T, url, schema string) {
	t.Helper()
	var (
		wg      sync.WaitGroup
		applied [2][]string
		errs    [2]error
	)
	for i := range applied {
		wg.Go(func() {
			applied[i], errs[i] = Migrate(t.Context(), url, migrateOptions(schema)...)
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Errorf("Migrate: %v", err)
		}
	}
	got := slices.Concat(applied[0], applied[1])
	slices.Sort(got)
	if want := migrationNames(embeddedMigrations(t)); !slices.Equal(got, want) {
		t.Errorf("the two runs applied %v, want each of %v once", got, want)
	}
}

func TestConcurrentMigrations(t *testing.T) {
	t.Parallel()
	url, schema := postgrestest.Schema(t)
	migrateTwice(t, url, schema)
	openStore(t, url, schema)
}

func TestConcurrentMigrationsInstallTheExtension(t *testing.T) {
	t.Parallel()
	url := postgrestest.Database(t)
	_, err := Open(t.Context(), url, testOptions("ralph")...)
	if err == nil || !strings.Contains(err.Error(), "run 'ralph db migrate'") {
		t.Fatalf("Open before the extension is installed: %v", err)
	}
	migrateTwice(t, url, "ralph")
	s := openStore(t, url, "ralph")
	if got := count(t, s, `SELECT COUNT(*) FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace
		WHERE e.extname = 'vector' AND n.nspname = 'public'`); got != 1 {
		t.Errorf("vector in public: %d, want 1", got)
	}

	if _, err := s.q.Exec(t.Context(), `DROP EXTENSION vector CASCADE`); err != nil {
		t.Fatal(err)
	}
	_, err = Open(t.Context(), url, testOptions("ralph")...)
	if err == nil || !strings.Contains(err.Error(), "CREATE EXTENSION vector") {
		t.Errorf("Open without the extension: %v", err)
	}
	for _, dryRun := range []bool{true, false} {
		_, err = Upgrade(t.Context(), url, []int{3}, dryRun, migrateOptions("ralph")...)
		if !errors.Is(err, errVectorMissing) {
			t.Errorf("Upgrade without the extension, dry run %v: %v", dryRun, err)
		}
	}
}

func TestMigrateGivesUpOnAHeldLock(t *testing.T) {
	t.Parallel()
	s, url, schema := migratedStore(t)
	err := s.inTx(t.Context(), func(*Store) error {
		_, err := migrateWith(t.Context(), url, withOneMore(t, extraTable), testOptions(schema, WithLockTimeout(100*time.Millisecond))...)
		return err
	})
	if !errors.Is(err, store.ErrBusy) {
		t.Errorf("err = %v, want store.ErrBusy", err)
	}
}

func TestDeletingAnOwnerRemovesItsChunksAndInboxRow(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	ctx := t.Context()
	for _, stmt := range []string{
		`INSERT INTO projects (stable_id, slug, name, created_at, updated_at) VALUES ('p', 'p', 'p', '', '')`,
		`INSERT INTO initiatives (stable_id, project_id, slug, title, created_at, updated_at) VALUES ('i', 1, 'i', 'i', '', '')`,
		`INSERT INTO documents (stable_id, project_id, kind, slug, title, created_at, updated_at) VALUES ('d', 1, 'note', 'd', 'd', '', '')`,
		`INSERT INTO chunks (owner_kind, owner_id, seq, text, content_hash, words) VALUES ('document', 1, 0, 't', 'h', 't')`,
		`INSERT INTO index_inbox (project_id, owner_kind, owner_id, queued_at, next_attempt_at) VALUES (1, 'document', 1, '', '')`,
		`UPDATE documents SET initiative_id = 1 WHERE id = 1`,
	} {
		if _, err := s.q.Exec(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if got := count(t, s, `SELECT COUNT(*) FROM chunks WHERE initiative_id = 1`); got != 1 {
		t.Errorf("chunks moved with their document: %d, want 1", got)
	}
	if _, err := s.q.Exec(ctx, `DELETE FROM initiatives`); err != nil {
		t.Fatal(err)
	}
	if got := count(t, s, `SELECT (SELECT COUNT(*) FROM chunks) + (SELECT COUNT(*) FROM index_inbox)`); got != 0 {
		t.Errorf("%d rows left behind by the cascade", got)
	}
}

func TestVersionChecks(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		check func(string) error
		value string
		want  string
	}{
		{"server 15", checkServerVersion, "150008", "PostgreSQL 15 is not supported"},
		{"server 16", checkServerVersion, "160000", ""},
		{"server 18", checkServerVersion, "180001", ""},
		{"server unreadable", checkServerVersion, "x", "unreadable"},
		{"utf8", checkEncoding, "UTF8", ""},
		{"ascii", checkEncoding, "SQL_ASCII", "needs a UTF8 database"},
		{"vector 0.7", checkVectorVersion, "0.7.4", "pgvector 0.7.4 is not supported"},
		{"vector 0.8", checkVectorVersion, "0.8.0", ""},
		{"vector 0.10", checkVectorVersion, "0.10", ""},
		{"vector 1.0", checkVectorVersion, "1.0.0", ""},
		{"vector unreadable", checkVectorVersion, "1", "unreadable"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := tc.check(tc.value)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("%q: err = %v, want %q", tc.value, err, tc.want)
			}
		})
	}
}
