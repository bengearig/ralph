package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/bengearig/ralph/internal/store/sqlmigrate"
)

// ErrNotRalph marks a file that is not a ralph database.
var ErrNotRalph = errors.New("not a ralph database")

// Schema is the newest migration recorded in a database and the newest this
// build has.
type Schema struct{ Found, Supported int }

// OpenReadOnly opens the existing database at path without creating,
// migrating or backing up anything; SQLite may still create its -wal and -shm
// files. It returns a store only when the schema is the one this build
// supports; the caller closes it. A missing file gives an error wrapping
// fs.ErrNotExist.
func OpenReadOnly(ctx context.Context, path string, opts ...Option) (*Store, Schema, error) {
	o := options{busyTimeout: 5 * time.Second}
	for _, opt := range opts {
		opt(&o)
	}
	var schema Schema
	if strings.ContainsAny(path, "?#") {
		return nil, schema, fmt.Errorf("database path %q must not contain '?' or '#'", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, schema, fmt.Errorf("database: %w", err)
	}
	if info.IsDir() {
		return nil, schema, fmt.Errorf("database %s is a directory, not a file", path)
	}
	ms, err := sqlmigrate.Load(migrationFS)
	if err != nil {
		return nil, schema, err
	}
	schema.Supported = len(ms)
	// The path is spelled as in Open, so that both read the same file.
	db, err := sql.Open("sqlite", "file:"+path+
		"?mode=ro"+
		"&_pragma=busy_timeout("+strconv.FormatInt(o.busyTimeout.Milliseconds(), 10)+")"+
		"&_pragma=query_only(1)")
	if err != nil {
		return nil, schema, fmt.Errorf("opening database: %w", err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, q: busyQuerier{db}, now: func() time.Time { return time.Now().UTC() }, path: path}
	if schema.Found, err = s.recordedVersion(ctx); err != nil {
		_ = db.Close()
		return nil, schema, fmt.Errorf("database %s: %w", path, err)
	}
	if schema.Found != schema.Supported {
		if err := db.Close(); err != nil {
			return nil, schema, fmt.Errorf("closing database: %w", err)
		}
		return nil, schema, nil
	}
	return s, schema, nil
}

// recordedVersion reads the schema version without creating anything.
func (s *Store) recordedVersion(ctx context.Context) (int, error) {
	var tables int
	err := s.q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'schema_migrations'`).Scan(&tables)
	var se *sqlite.Error
	switch {
	case errors.As(err, &se) && se.Code()&0xff == sqlite3.SQLITE_NOTADB:
		return 0, fmt.Errorf("%w: %w", ErrNotRalph, err)
	case err != nil:
		return 0, fmt.Errorf("reading schema version: %w", err)
	case tables == 0:
		return 0, ErrNotRalph
	}
	var version int
	if err := s.q.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&version); err != nil {
		return 0, fmt.Errorf("reading schema version: %w", err)
	}
	return version, nil
}
