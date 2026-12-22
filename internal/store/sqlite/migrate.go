package sqlite

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"regexp"
	"strconv"
	"strings"

	"github.com/bengearig/ralph/internal/names"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

const migrationDir = "migrations"

var migrationName = regexp.MustCompile(`^(\d{4})_[a-z0-9_]+\.sql$`)

type migration struct {
	version int
	name    string
	sql     string
}

// loadMigrations reads the migrations in fsys and requires their numbers to
// run 1, 2, 3 and so on without a gap or a duplicate.
func loadMigrations(fsys fs.FS) ([]migration, error) {
	entries, err := fs.ReadDir(fsys, migrationDir)
	if err != nil {
		return nil, fmt.Errorf("reading migrations: %w", err)
	}
	var ms []migration
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		match := migrationName.FindStringSubmatch(e.Name())
		if match == nil {
			return nil, fmt.Errorf("migration %q must be named NNNN_name.sql", e.Name())
		}
		version, err := strconv.Atoi(match[1])
		if err != nil {
			return nil, fmt.Errorf("migration %q: %w", e.Name(), err)
		}
		if version != len(ms)+1 {
			if len(ms) > 0 && version == ms[len(ms)-1].version {
				return nil, fmt.Errorf("migrations %q and %q share number %d", ms[len(ms)-1].name, e.Name(), version)
			}
			return nil, fmt.Errorf("migration %q has number %d, want %d: numbers must run 1, 2, 3 without a gap", e.Name(), version, len(ms)+1)
		}
		body, err := fs.ReadFile(fsys, migrationDir+"/"+e.Name())
		if err != nil {
			return nil, fmt.Errorf("reading migration %q: %w", e.Name(), err)
		}
		ms = append(ms, migration{version: version, name: e.Name(), sql: string(body)})
	}
	return ms, nil
}

func (s *Store) migrate(ctx context.Context, fsys fs.FS) error {
	ms, err := loadMigrations(fsys)
	if err != nil {
		return err
	}
	if _, err := s.q.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    INTEGER PRIMARY KEY,
		name       TEXT NOT NULL,
		applied_at TEXT NOT NULL
	)`); err != nil {
		return fmt.Errorf("creating schema_migrations: %w", err)
	}
	var have int
	if err := s.q.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&have); err != nil {
		return fmt.Errorf("reading schema version: %w", err)
	}
	if have > len(ms) {
		return fmt.Errorf("database schema version %d is newer than this build supports (%d); upgrade %s", have, len(ms), names.Binary)
	}
	if have > 0 && have < len(ms) {
		if err := s.backup(ctx, have+1); err != nil {
			return err
		}
	}
	// Only pending ones: apply takes the write lock.
	for _, m := range ms[have:] {
		if err := s.apply(ctx, m); err != nil {
			return fmt.Errorf("applying migration %s: %w", m.name, err)
		}
	}
	return nil
}

// backup copies the database aside before the migration numbered next runs.
func (s *Store) backup(ctx context.Context, next int) error {
	file := fmt.Sprintf("%s.pre-%d-%s.bak", s.path, next, s.now().UTC().Format("20060102T150405Z"))
	if _, err := s.q.ExecContext(ctx, `VACUUM INTO '`+strings.ReplaceAll(file, "'", "''")+`'`); err != nil {
		return fmt.Errorf("backing up database to %s: %w", file, err)
	}
	return nil
}

func (s *Store) apply(ctx context.Context, m migration) error {
	return s.inTx(ctx, func(tx *Store) error {
		var applied int
		if err := tx.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, m.version).Scan(&applied); err != nil {
			return err
		}
		if applied > 0 {
			return nil
		}
		if _, err := tx.q.ExecContext(ctx, m.sql); err != nil {
			return err
		}
		_, err := tx.q.ExecContext(ctx, `INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`,
			m.version, m.name, formatTime(tx.now()))
		return err
	})
}
