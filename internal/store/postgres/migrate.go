package postgres

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store/sqlmigrate"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

const (
	minServerVersion = 160000
	minVectorMajor   = 0
	minVectorMinor   = 8
	// The lock is database-wide because concurrent CREATE SCHEMA and CREATE
	// EXTENSION race even with IF NOT EXISTS.
	migrateLockKey = "ralph:migrate"
)

const migrateCommand = names.Binary + " db migrate"

// The errors of a schema that this build does not use.
var (
	ErrSchemaBehind = errors.New("the database schema is behind this build")
	ErrSchemaNewer  = errors.New("the database schema is newer than this build")
)

// schemaError reads as its message and matches the sentinel of its kind.
type schemaError struct {
	message string
	kind    error
}

func (e *schemaError) Error() string { return e.message }

func (e *schemaError) Unwrap() error { return e.kind }

var errVectorMissing = errors.New("the vector extension is not installed; ask the database administrator to run CREATE EXTENSION vector in this database")

// Migrate applies the pending migrations, creating the schema and the vector
// extension when missing, and returns the names of those it applied. It may run
// concurrently. A lock held too long gives store.ErrBusy; running it again is
// safe.
func Migrate(ctx context.Context, url string, opts ...Option) ([]string, error) {
	return migrateWith(ctx, url, migrationFS, opts...)
}

func migrateWith(ctx context.Context, url string, migrations fs.FS, opts ...Option) ([]string, error) {
	ms, err := sqlmigrate.Load(migrations)
	if err != nil {
		return nil, err
	}
	s, err := connect(ctx, url, opts...)
	if err != nil {
		return nil, err
	}
	defer s.pool.Close()
	have, err := s.checkMigratable(ctx, len(ms))
	if err != nil {
		return nil, err
	}
	return s.applyPending(ctx, ms, have)
}

// checkMigratable refuses a server ralph cannot use and a schema newer than
// known, and returns the schema's version. It writes nothing.
func (s *Store) checkMigratable(ctx context.Context, known int) (int, error) {
	if err := s.checkServer(ctx); err != nil {
		return 0, err
	}
	if err := s.checkVectorAvailable(ctx); err != nil {
		return 0, err
	}
	have, err := s.schemaVersion(ctx)
	if err != nil {
		return 0, err
	}
	if have > known {
		return 0, newerSchemaError(have, known)
	}
	return have, nil
}

// applyPending applies the migrations after version have and returns the names
// of those this call ran.
func (s *Store) applyPending(ctx context.Context, ms []sqlmigrate.Migration, have int) ([]string, error) {
	var applied []string
	for _, m := range ms[have:] {
		ran, err := s.apply(ctx, m, len(ms))
		if err != nil {
			return applied, fmt.Errorf("applying migration %s: %w", m.Name, err)
		}
		if ran {
			applied = append(applied, m.Name)
		}
	}
	return applied, nil
}

// lockForSchemaChange keeps out other migrations and writers until the
// transaction ends.
func (s *Store) lockForSchemaChange(ctx context.Context) error {
	for _, key := range []string{migrateLockKey, writeLockKey(s.schema)} {
		if err := s.lock(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

// apply runs one migration unless another process has recorded it.
func (s *Store) apply(ctx context.Context, m sqlmigrate.Migration, known int) (ran bool, err error) {
	err = s.transaction(ctx, func(tx *Store) error {
		if err := tx.lockForSchemaChange(ctx); err != nil {
			return err
		}
		if err := tx.createVersionTable(ctx); err != nil {
			return err
		}
		have, err := tx.schemaVersion(ctx)
		if err != nil {
			return err
		}
		if have > known {
			return newerSchemaError(have, known)
		}
		if have >= m.Version {
			return nil
		}
		if _, err := tx.q.Exec(ctx, m.SQL); err != nil {
			return describeExtensionDenied(err)
		}
		if _, err := tx.q.Exec(ctx, `INSERT INTO schema_migrations (version, name, applied_at) VALUES ($1, $2, $3)`,
			m.Version, m.Name, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			return fmt.Errorf("recording the migration: %w", err)
		}
		ran = true
		return nil
	})
	return ran && err == nil, err
}

func (s *Store) createVersionTable(ctx context.Context) error {
	schema := pgx.Identifier{s.schema}.Sanitize()
	// CREATE SCHEMA needs the right to create even for an existing schema,
	// which a user given a prepared one may lack.
	var exists bool
	if err := s.q.QueryRow(ctx, `SELECT to_regnamespace($1) IS NOT NULL`, schema).Scan(&exists); err != nil {
		return fmt.Errorf("looking up the schema: %w", err)
	}
	if !exists {
		if _, err := s.q.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS `+schema); err != nil {
			return fmt.Errorf("creating the schema: %w", err)
		}
	}
	if _, err := s.q.Exec(ctx, `CREATE TABLE IF NOT EXISTS `+s.versionTable()+` (
		version    bigint PRIMARY KEY,
		name       text NOT NULL,
		applied_at text NOT NULL
	)`); err != nil {
		return fmt.Errorf("creating schema_migrations: %w", err)
	}
	return nil
}

func describeExtensionDenied(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == codeInsufficientPrivilege && strings.Contains(pe.Message, "create extension") {
		return fmt.Errorf("this user may not install the vector extension; ask the database administrator to run CREATE EXTENSION vector in this database: %w", err)
	}
	return err
}

func (s *Store) versionTable() string {
	return pgx.Identifier{s.schema, "schema_migrations"}.Sanitize()
}

// schemaVersion is the newest migration recorded, 0 for none.
func (s *Store) schemaVersion(ctx context.Context) (int, error) {
	var exists bool
	if err := s.q.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, s.versionTable()).Scan(&exists); err != nil {
		return 0, fmt.Errorf("reading schema version: %w", err)
	}
	if !exists {
		return 0, nil
	}
	var version int
	if err := s.q.QueryRow(ctx, `SELECT COALESCE(MAX(version), 0) FROM `+s.versionTable()).Scan(&version); err != nil {
		return 0, fmt.Errorf("reading schema version: %w", err)
	}
	return version, nil
}

// checkSchema refuses a server ralph cannot use and a schema that is not
// current. It writes nothing.
func (s *Store) checkSchema(ctx context.Context, migrations fs.FS) error {
	ms, err := sqlmigrate.Load(migrations)
	if err != nil {
		return err
	}
	if err := s.checkServer(ctx); err != nil {
		return err
	}
	installed, err := s.installedVector(ctx)
	if err != nil {
		return err
	}
	if installed != "" {
		if err := checkInstalledVector(installed); err != nil {
			return err
		}
	}
	have, err := s.schemaVersion(ctx)
	if err != nil {
		return err
	}
	switch {
	case have > len(ms):
		return newerSchemaError(have, len(ms))
	case have < len(ms):
		return &schemaError{kind: ErrSchemaBehind,
			message: fmt.Sprintf("database schema version %d is behind this build (%d); run '%s'", have, len(ms), migrateCommand)}
	case installed == "":
		// Migrating would not restore it: its migration is already recorded.
		return errVectorMissing
	}
	return nil
}

func newerSchemaError(have, known int) error {
	return &schemaError{kind: ErrSchemaNewer,
		message: fmt.Sprintf("database schema version %d is newer than this build supports (%d); upgrade %s", have, known, names.Binary)}
}

func (s *Store) checkServer(ctx context.Context) error {
	var version, encoding string
	if err := s.q.QueryRow(ctx, `SELECT current_setting('server_version_num'), current_setting('server_encoding')`).
		Scan(&version, &encoding); err != nil {
		return fmt.Errorf("reading the server version: %w", err)
	}
	if err := checkServerVersion(version); err != nil {
		return err
	}
	return checkEncoding(encoding)
}

// installedVector is the version of the vector extension in the database, empty
// when it is not installed.
func (s *Store) installedVector(ctx context.Context) (string, error) {
	var version string
	err := s.q.QueryRow(ctx, `SELECT extversion FROM pg_extension WHERE extname = 'vector'`).Scan(&version)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading the vector extension version: %w", err)
	}
	return version, nil
}

// checkVectorAvailable requires a usable vector extension, installed or ready
// to be.
func (s *Store) checkVectorAvailable(ctx context.Context) error {
	installed, err := s.installedVector(ctx)
	if err != nil {
		return err
	}
	if installed != "" {
		return checkInstalledVector(installed)
	}
	var available string
	err = s.q.QueryRow(ctx, `SELECT default_version FROM pg_available_extensions WHERE name = 'vector'`).Scan(&available)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("the server does not offer the vector extension; install pgvector %d.%d or later on it", minVectorMajor, minVectorMinor)
	}
	if err != nil {
		return fmt.Errorf("reading the available vector extension: %w", err)
	}
	return checkVectorVersion(available)
}

func checkInstalledVector(version string) error {
	if err := checkVectorVersion(version); err != nil {
		return fmt.Errorf("%w; ask the database administrator to run ALTER EXTENSION vector UPDATE", err)
	}
	return nil
}

func checkServerVersion(num string) error {
	n, err := strconv.Atoi(num)
	if err != nil {
		return fmt.Errorf("unreadable PostgreSQL version number %q", num)
	}
	if n < minServerVersion {
		return fmt.Errorf("PostgreSQL %d is not supported; %s needs PostgreSQL %d or later", n/10000, names.Binary, minServerVersion/10000)
	}
	return nil
}

func checkEncoding(encoding string) error {
	if encoding != "UTF8" {
		return fmt.Errorf("the database encoding is %s; %s needs a UTF8 database", encoding, names.Binary)
	}
	return nil
}

func checkVectorVersion(version string) error {
	major, rest, _ := strings.Cut(version, ".")
	minor, _, _ := strings.Cut(rest, ".")
	x, errMajor := strconv.Atoi(major)
	y, errMinor := strconv.Atoi(minor)
	if errMajor != nil || errMinor != nil {
		return fmt.Errorf("unreadable pgvector version %q", version)
	}
	if x < minVectorMajor || x == minVectorMajor && y < minVectorMinor {
		return fmt.Errorf("pgvector %s is not supported; %s needs pgvector %d.%d or later", version, names.Binary, minVectorMajor, minVectorMinor)
	}
	return nil
}
