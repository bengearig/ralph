package postgres

import (
	"context"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/bengearig/ralph/internal/store/sqlmigrate"
)

const vectorIndexPrefix = "chunks_embedding_hnsw_"

// vectorIndexName matches the indexes Upgrade owns; it drops no other.
var vectorIndexName = regexp.MustCompile(`^` + vectorIndexPrefix + `([1-9][0-9]*)$`)

// Changes names the migrations applied and the vector indexes created and
// dropped.
type Changes struct {
	Applied []string
	Created []string
	Dropped []string
}

// Upgrade migrates as Migrate does, then leaves one HNSW index for each of the
// embedding lengths. With dryRun it writes nothing and returns what it would
// do. After an error, Changes holds what was committed before it.
func Upgrade(ctx context.Context, url string, dimensions []int, dryRun bool, opts ...Option) (Changes, error) {
	return upgradeWith(ctx, url, migrationFS, dimensions, dryRun, opts...)
}

func upgradeWith(ctx context.Context, url string, migrations fs.FS, dimensions []int, dryRun bool, opts ...Option) (Changes, error) {
	var done Changes
	ms, err := sqlmigrate.Load(migrations)
	if err != nil {
		return done, err
	}
	s, err := connect(ctx, url, opts...)
	if err != nil {
		return done, err
	}
	defer s.pool.Close()
	have, err := s.checkMigratable(ctx, len(ms))
	if err != nil {
		return done, err
	}
	if have == len(ms) {
		// Migrating would not restore it: its migration is already recorded.
		installed, err := s.installedVector(ctx)
		if err != nil {
			return done, err
		}
		if installed == "" {
			return done, errVectorMissing
		}
	}

	if dryRun {
		create, drop, err := s.planIndexes(ctx, dimensions)
		if err != nil {
			return done, err
		}
		for _, m := range ms[have:] {
			done.Applied = append(done.Applied, m.Name)
		}
		done.Created, done.Dropped = create, drop
		return done, nil
	}

	done.Applied, err = s.applyPending(ctx, ms, have)
	if err != nil {
		return done, err
	}
	create, drop, err := s.planIndexes(ctx, dimensions)
	// Without a change no lock is taken, so a run with nothing to do never waits
	// for writers.
	if err != nil || len(create)+len(drop) == 0 {
		return done, err
	}
	err = s.transaction(ctx, func(tx *Store) error {
		if err := tx.lockForSchemaChange(ctx); err != nil {
			return err
		}
		have, err := tx.schemaVersion(ctx)
		if err != nil {
			return err
		}
		if have > len(ms) {
			return newerSchemaError(have, len(ms))
		}
		// Planned again: another run may have changed them before the lock.
		if create, drop, err = tx.planIndexes(ctx, dimensions); err != nil {
			return err
		}
		return tx.changeIndexes(ctx, create, drop)
	})
	if err != nil {
		return done, fmt.Errorf("updating the vector indexes: %w", err)
	}
	done.Created, done.Dropped = create, drop
	return done, nil
}

// planIndexes compares the vector indexes of the schema with the wanted lengths.
func (s *Store) planIndexes(ctx context.Context, dimensions []int) (create, drop []string, err error) {
	rows, err := s.q.Query(ctx, `SELECT c.relname FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_class t ON t.oid = i.indrelid
		JOIN pg_namespace n ON n.oid = t.relnamespace
		WHERE n.nspname = $1 AND t.relname = 'chunks'
		ORDER BY c.relname`, s.schema)
	if err != nil {
		return nil, nil, fmt.Errorf("listing the vector indexes: %w", err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, nil, fmt.Errorf("listing the vector indexes: %w", translate(err))
	}
	var want []string
	for _, n := range slices.Compact(slices.Sorted(slices.Values(dimensions))) {
		want = append(want, vectorIndexPrefix+strconv.Itoa(n))
	}
	for _, name := range want {
		if !slices.Contains(names, name) {
			create = append(create, name)
		}
	}
	for _, name := range names {
		if vectorIndexName.MatchString(name) && !slices.Contains(want, name) {
			drop = append(drop, name)
		}
	}
	return create, drop, nil
}

func (s *Store) changeIndexes(ctx context.Context, create, drop []string) error {
	for _, name := range drop {
		if _, err := s.q.Exec(ctx, `DROP INDEX `+pgx.Identifier{s.schema, name}.Sanitize()); err != nil {
			return fmt.Errorf("dropping %s: %w", name, err)
		}
	}
	for _, name := range create {
		n, err := strconv.Atoi(vectorIndexName.FindStringSubmatch(name)[1])
		if err != nil {
			return fmt.Errorf("creating %s: %w", name, err)
		}
		// A search uses the index only with this expression and predicate.
		if _, err := s.q.Exec(ctx, fmt.Sprintf(`CREATE INDEX %s ON %s USING hnsw ((embedding::vector(%d)) vector_cosine_ops) WHERE dims = %d`,
			pgx.Identifier{name}.Sanitize(), pgx.Identifier{s.schema, "chunks"}.Sanitize(), n, n)); err != nil {
			return fmt.Errorf("creating %s: %w", name, err)
		}
	}
	return nil
}
