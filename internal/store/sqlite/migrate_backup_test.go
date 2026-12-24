package sqlite

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/bengearig/ralph/internal/store/sqlmigrate"
)

var backupClock = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

const backupStamp = "20260304T050607Z"

func migrationsUpTo(n int) fstest.MapFS {
	fsys := fstest.MapFS{}
	names := []string{"0001_items.sql", "0002_more.sql", "0003_extra.sql"}
	bodies := []string{
		"CREATE TABLE items (name TEXT NOT NULL);",
		"CREATE TABLE more (id INTEGER);",
		"CREATE TABLE extra (id INTEGER);",
	}
	for i := range n {
		fsys[sqlmigrate.Dir+"/"+names[i]] = &fstest.MapFile{Data: []byte(bodies[i])}
	}
	return fsys
}

func openAt(t *testing.T, path string, n int) (*Store, error) {
	t.Helper()
	s, err := openWith(t.Context(), path, migrationsUpTo(n), func() time.Time { return backupClock })
	if err == nil {
		t.Cleanup(func() { _ = s.Close() })
	}
	return s, err
}

func seedExisting(t *testing.T, path string) {
	t.Helper()
	s, err := openAt(t, path, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(t.Context(), `INSERT INTO items (name) VALUES ('kept')`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func backups(t *testing.T, path string) []string {
	t.Helper()
	found, err := filepath.Glob(path + ".pre-*.bak")
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func versionAndRows(t *testing.T, db *sql.DB) (version, rows int) {
	t.Helper()
	if err := db.QueryRowContext(t.Context(), `SELECT MAX(version) FROM schema_migrations`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM items WHERE name = 'kept'`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	return version, rows
}

func TestMigrateBacksUpExistingDatabase(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "ralph.db")
	seedExisting(t, path)

	s, err := openAt(t, path, 2)
	if err != nil {
		t.Fatal(err)
	}
	want := path + ".pre-2-" + backupStamp + ".bak"
	if got := backups(t, path); len(got) != 1 || got[0] != want {
		t.Fatalf("backups = %v, want [%s]", got, want)
	}

	bak, err := sql.Open("sqlite", "file:"+want+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bak.Close() })
	if version, rows := versionAndRows(t, bak); version != 1 || rows != 1 {
		t.Errorf("backup at version %d with %d rows, want 1 and 1", version, rows)
	}
	if version, rows := versionAndRows(t, s.db); version != 2 || rows != 1 {
		t.Errorf("live database at version %d with %d rows, want 2 and 1", version, rows)
	}
}

func TestMigrateNoBackupWhenFresh(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "ralph.db")
	s, err := openAt(t, path, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got := backups(t, path); len(got) != 0 {
		t.Fatalf("fresh database made backups %v", got)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := openAt(t, path, 2); err != nil {
		t.Fatal(err)
	}
	if got := backups(t, path); len(got) != 0 {
		t.Fatalf("up-to-date database made backups %v", got)
	}
}

func TestMigrateOneBackupForSeveralPending(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "ralph.db")
	seedExisting(t, path)

	if _, err := openAt(t, path, 3); err != nil {
		t.Fatal(err)
	}
	want := path + ".pre-2-" + backupStamp + ".bak"
	if got := backups(t, path); len(got) != 1 || got[0] != want {
		t.Fatalf("backups = %v, want [%s]", got, want)
	}
}

func TestMigrateBackupFailureStopsMigration(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "ralph.db")
	seedExisting(t, path)
	if err := os.WriteFile(path+".pre-2-"+backupStamp+".bak", []byte("occupied"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := openAt(t, path, 2)
	if err == nil || !strings.Contains(err.Error(), "backing up database") {
		t.Fatalf("err = %v, want one containing %q", err, "backing up database")
	}

	live, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = live.Close() })
	if version, rows := versionAndRows(t, live); version != 1 || rows != 1 {
		t.Errorf("live database at version %d with %d rows, want 1 and 1", version, rows)
	}
}
