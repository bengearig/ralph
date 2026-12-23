// Package sqlite implements store.Store on SQLite through the pure-Go
// modernc.org/sqlite driver.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) scanner
}

// Store is a SQLite-backed store.Store.
type Store struct {
	db   *sql.DB
	q    querier
	tx   *sql.Tx
	now  func() time.Time
	path string
}

var _ store.Store = (*Store)(nil)

type options struct {
	synchronous string
	busyTimeout time.Duration
}

// Option adjusts how Open configures the database.
type Option func(*options)

// WithoutSync turns off disk syncs (synchronous=OFF). It is for tests and
// throwaway databases: a crash can corrupt the file.
func WithoutSync() Option {
	return func(o *options) { o.synchronous = "OFF" }
}

// WithBusyTimeout sets how long a write waits for another process's lock before
// it fails with store.ErrBusy, in whole milliseconds; zero does not wait. The
// default is 5 seconds.
func WithBusyTimeout(d time.Duration) Option {
	return func(o *options) { o.busyTimeout = d }
}

// Open opens the database at path, creating it and its directory when needed,
// and applies the pending migrations.
func Open(ctx context.Context, path string, opts ...Option) (*Store, error) {
	return openWith(ctx, path, migrationFS, func() time.Time { return time.Now().UTC() }, opts...)
}

func openWith(ctx context.Context, path string, migrations fs.FS, now func() time.Time, opts ...Option) (*Store, error) {
	o := options{synchronous: "NORMAL", busyTimeout: 5 * time.Second}
	for _, opt := range opts {
		opt(&o)
	}
	if strings.ContainsAny(path, "?#") {
		return nil, fmt.Errorf("database path %q must not contain '?' or '#'", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("creating database directory: %w", err)
	}
	dsn := "file:" + path +
		"?_pragma=foreign_keys(1)" +
		"&_pragma=busy_timeout(" + strconv.FormatInt(o.busyTimeout.Milliseconds(), 10) + ")" +
		"&_pragma=journal_mode(WAL)" +
		"&_pragma=synchronous(" + o.synchronous + ")" +
		"&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}
	// One connection serializes this process's writers; WAL and busy_timeout
	// arbitrate between processes.
	db.SetMaxOpenConns(1)
	s := &Store{db: db, q: busyQuerier{db}, now: now, path: path}
	if err := s.migrate(ctx, migrations); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close releases the database. Inside a transaction it is an error.
func (s *Store) Close() error {
	if s.tx != nil {
		return errors.New("close called inside a transaction")
	}
	return s.db.Close()
}

// InTx runs fn in an immediate transaction; a nested call joins it.
func (s *Store) InTx(ctx context.Context, fn func(store.Store) error) error {
	return s.inTx(ctx, func(tx *Store) error { return fn(tx) })
}

func (s *Store) inTx(ctx context.Context, fn func(*Store) error) error {
	if s.tx != nil {
		return fn(s)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("beginning transaction: %w", mapBusy(err))
	}
	if err := fn(&Store{db: s.db, q: busyQuerier{tx}, tx: tx, now: s.now, path: s.path}); err != nil {
		if rbErr := tx.Rollback(); rbErr != nil {
			return errors.Join(err, fmt.Errorf("rolling back: %w", rbErr))
		}
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing transaction: %w", mapBusy(err))
	}
	return nil
}

// inReadTx runs fn against one snapshot of the database without taking the
// write lock; inside a transaction it joins it. fn must not write.
func (s *Store) inReadTx(ctx context.Context, fn func(*Store) error) error {
	if s.tx != nil {
		return fn(s)
	}
	// ReadOnly makes the driver ignore _txlock and begin deferred.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("beginning read transaction: %w", mapBusy(err))
	}
	defer func() { _ = tx.Rollback() }()
	return fn(&Store{db: s.db, q: busyQuerier{tx}, tx: tx, now: s.now, path: s.path})
}

// createdOr returns the creation time a caller gave a create, else now.
func createdOr(given, now time.Time) time.Time {
	if given.IsZero() {
		return now.UTC()
	}
	return given.UTC()
}

var resourceTables = map[domain.Kind]string{
	domain.KindInitiative: "initiatives",
	domain.KindMilestone:  "milestones",
	domain.KindTask:       "tasks",
	domain.KindNote:       "task_notes",
	domain.KindDocument:   "documents",
}

// SetCreatedAt rewrites the creation time of a row.
func (s *Store) SetCreatedAt(ctx context.Context, kind domain.Kind, id int64, at time.Time) error {
	what := fmt.Sprintf("setting the creation time of %s %d", kind, id)
	table, ok := resourceTables[kind]
	if !ok || at.IsZero() {
		return fmt.Errorf("%s: a resource with a creation time and a time are required: %w", what, domain.ErrInvalid)
	}
	res, err := s.q.ExecContext(ctx, `UPDATE `+table+` SET created_at = ? WHERE id = ?`, formatTime(at), id)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func parseTime(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("parsing stored time %q: %w", s, err)
	}
	return t.UTC(), nil
}

// mapError wraps err with what and translates the driver's outcomes: no rows
// and a foreign-key violation give ErrNotFound (a missing parent), or
// ErrConflict when fkConflict is set (a row still referenced); a unique or
// primary-key violation gives ErrConflict.
func mapError(err error, what string, fkConflict bool) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%s: %w", what, store.ErrNotFound)
	}
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() {
		case sqlite3.SQLITE_CONSTRAINT_UNIQUE, sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY:
			return fmt.Errorf("%s: %w", what, store.ErrConflict)
		case sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY:
			if fkConflict {
				return fmt.Errorf("%s: still referenced: %w", what, store.ErrConflict)
			}
			return fmt.Errorf("%s: missing parent: %w", what, store.ErrNotFound)
		}
	}
	return fmt.Errorf("%s: %w", what, err)
}

func affectedOne(res sql.Result, what string) error {
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if n == 0 {
		return fmt.Errorf("%s: %w", what, store.ErrNotFound)
	}
	return nil
}
