package sqlite

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"strings"

	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store/sqlmigrate"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

func (s *Store) migrate(ctx context.Context, fsys fs.FS) error {
	ms, err := sqlmigrate.Load(fsys)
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
			return fmt.Errorf("applying migration %s: %w", m.Name, err)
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

func (s *Store) apply(ctx context.Context, m sqlmigrate.Migration) error {
	return s.inTx(ctx, func(tx *Store) error {
		var applied int
		if err := tx.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, m.Version).Scan(&applied); err != nil {
			return err
		}
		if applied > 0 {
			return nil
		}
		if _, err := tx.q.ExecContext(ctx, m.SQL); err != nil {
			return err
		}
		_, err := tx.q.ExecContext(ctx, `INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`,
			m.Version, m.Name, formatTime(tx.now()))
		return err
	})
}
