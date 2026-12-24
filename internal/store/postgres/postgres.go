// Package postgres stores ralph's data in PostgreSQL with pgvector, through the
// pure-Go pgx driver.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bengearig/ralph/internal/store"
)

const (
	defaultSchema      = "ralph"
	defaultLockTimeout = 5 * time.Second
	defaultMaxConns    = 4
	// A transaction holds one connection while reads outside it need another.
	minMaxConns = 2
	// PostgreSQL truncates longer identifiers, which would merge two schemas
	// that have separate write locks.
	maxIdentifierBytes = 63
	rollbackTimeout    = 5 * time.Second
)

// Store is a PostgreSQL-backed store.
type Store struct {
	pool   *pgxpool.Pool
	q      querier
	tx     pgx.Tx
	schema string
	// checkOnly makes restoreRow validate its row without inserting it.
	checkOnly bool
}

var _ store.Store = (*Store)(nil)

type options struct {
	schema      string
	lockTimeout time.Duration
	maxConns    int32
}

// Option adjusts how Open and Migrate use the database.
type Option func(*options)

// WithSchema puts ralph's tables in the named schema instead of "ralph".
func WithSchema(name string) Option {
	return func(o *options) { o.schema = name }
}

// WithLockTimeout sets how long a write waits for another writer's lock before
// it fails with store.ErrBusy, in whole milliseconds and at least one. The
// default is 5 seconds.
func WithLockTimeout(d time.Duration) Option {
	return func(o *options) { o.lockTimeout = d }
}

// WithMaxConns sets the size of the connection pool, at least two.
func WithMaxConns(n int32) Option {
	return func(o *options) { o.maxConns = n }
}

// Open connects to the database at url and checks that it is usable and its
// schema current. It changes nothing; Migrate does. No error it or the store
// returns contains the URL or the password.
func Open(ctx context.Context, url string, opts ...Option) (*Store, error) {
	return openWith(ctx, url, migrationFS, opts...)
}

func openWith(ctx context.Context, url string, migrations fs.FS, opts ...Option) (*Store, error) {
	s, err := connect(ctx, url, opts...)
	if err != nil {
		return nil, err
	}
	if err := s.checkSchema(ctx, migrations); err != nil {
		s.pool.Close()
		return nil, err
	}
	return s, nil
}

// connect builds the pool; connections are made when first needed.
func connect(ctx context.Context, url string, opts ...Option) (*Store, error) {
	o := options{schema: defaultSchema, lockTimeout: defaultLockTimeout, maxConns: defaultMaxConns}
	for _, opt := range opts {
		opt(&o)
	}
	if o.schema == "" || len(o.schema) > maxIdentifierBytes || strings.ContainsRune(o.schema, 0) {
		return nil, fmt.Errorf("invalid PostgreSQL schema name %q: it must have 1 to %d bytes and no NUL", o.schema, maxIdentifierBytes)
	}
	if url == "" {
		return nil, errors.New("no PostgreSQL connection URL")
	}
	// The driver's parse error quotes the URL, so it is not wrapped.
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, errors.New("the PostgreSQL connection URL or its settings could not be parsed")
	}
	cfg.MaxConns = max(o.maxConns, minMaxConns)
	cfg.MinConns = 0
	cfg.MinIdleConns = 0
	schema := pgx.Identifier{o.schema}.Sanitize()
	params := cfg.ConnConfig.RuntimeParams
	// Setting names ignore case, so another spelling in the URL would compete.
	maps.DeleteFunc(params, func(name, _ string) bool {
		return strings.EqualFold(name, "lock_timeout") || strings.EqualFold(name, "hnsw.iterative_scan") ||
			strings.EqualFold(name, "default_transaction_isolation")
	})
	// The writes that skip the write lock run outside an explicit transaction,
	// and a stricter level would fail them where they must wait for a row.
	params["default_transaction_isolation"] = "read committed"
	params["lock_timeout"] = strconv.FormatInt(max(o.lockTimeout.Milliseconds(), 1), 10)
	params["hnsw.iterative_scan"] = "relaxed_order"
	// search_path also needs the schema of the vector extension, which only the
	// server knows.
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, `SELECT set_config('search_path', $1 || ', ' || COALESCE((
			SELECT quote_ident(n.nspname) FROM pg_extension e
			JOIN pg_namespace n ON n.oid = e.extnamespace
			WHERE e.extname = 'vector'), 'public'), false)`, schema)
		return err
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("opening the PostgreSQL database: %w", translate(err))
	}
	return &Store{pool: pool, q: translatingQuerier{pool}, schema: o.schema}, nil
}

// Close releases the connections. Inside a transaction it is an error.
func (s *Store) Close() error {
	if s.tx != nil {
		return errors.New("close called inside a transaction")
	}
	s.pool.Close()
	return nil
}

// InTx runs fn atomically with a store bound to the transaction; a nested call
// joins it.
func (s *Store) InTx(ctx context.Context, fn func(store.Store) error) error {
	return s.inTx(ctx, func(tx *Store) error { return fn(tx) })
}

// inTx runs fn in a transaction that holds the schema's write lock; a nested
// call joins it. Inside fn only the given store may be used: a write through
// the outer one would wait for this transaction's lock.
func (s *Store) inTx(ctx context.Context, fn func(*Store) error) error {
	if s.tx != nil {
		return fn(s)
	}
	return s.transaction(ctx, func(tx *Store) error {
		if err := tx.lock(ctx, writeLockKey(s.schema)); err != nil {
			return err
		}
		return fn(tx)
	})
}

func writeLockKey(schema string) string { return "ralph:" + schema }

// lock takes an advisory lock that lasts until the transaction ends.
func (s *Store) lock(ctx context.Context, key string) error {
	if _, err := s.q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, key); err != nil {
		return fmt.Errorf("locking the database: %w", err)
	}
	return nil
}

// inReadTx runs fn so that its reads see one snapshot, without the write lock;
// inside a transaction it joins it.
func (s *Store) inReadTx(ctx context.Context, fn func(*Store) error) error {
	if s.tx != nil {
		return fn(s)
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return fmt.Errorf("beginning read transaction: %w", translate(err))
	}
	return finish(ctx, tx, "committing read transaction", func() error {
		return fn(s.within(tx))
	})
}

// transaction runs fn in a new transaction without taking a lock.
func (s *Store) transaction(ctx context.Context, fn func(*Store) error) error {
	// A stricter level would read from before the write lock was granted.
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return fmt.Errorf("beginning transaction: %w", translate(err))
	}
	return finish(ctx, tx, "committing transaction", func() error {
		return fn(s.within(tx))
	})
}

func (s *Store) within(tx pgx.Tx) *Store {
	return &Store{pool: s.pool, q: translatingQuerier{tx}, tx: tx, schema: s.schema}
}

// write runs a write the port does not exempt from the write lock. Inside a
// transaction a failed fn is undone alone, so the caller can go on.
func (s *Store) write(ctx context.Context, fn func(*Store) error) error {
	if s.tx != nil {
		return s.savepoint(ctx, fn)
	}
	return s.inTx(ctx, fn)
}

// savepoint runs a write whose failure the port reports as ErrConflict or
// ErrNotFound, so that inside a transaction the failed statement does not abort
// it and the caller can go on. Outside a transaction fn runs directly.
func (s *Store) savepoint(ctx context.Context, fn func(*Store) error) error {
	if s.tx == nil {
		return fn(s)
	}
	sp, err := s.tx.Begin(ctx)
	if err != nil {
		return fmt.Errorf("creating savepoint: %w", translate(err))
	}
	return finish(ctx, sp, "releasing savepoint", func() error {
		return fn(s.within(sp))
	})
}

// finish runs fn and commits tx when it succeeds, else rolls tx back, also
// when fn panics.
func finish(ctx context.Context, tx pgx.Tx, committing string, fn func() error) (err error) {
	defer func() {
		// The rollback must reach the server even when ctx is done.
		rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
		defer cancel()
		rbErr := tx.Rollback(rbCtx)
		if rbErr != nil && !errors.Is(rbErr, pgx.ErrTxClosed) && err != nil {
			err = errors.Join(err, fmt.Errorf("rolling back: %w", translate(rbErr)))
		}
	}()
	if err := fn(); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("%s: %w", committing, translate(err))
	}
	return nil
}
