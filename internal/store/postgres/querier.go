package postgres

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// querier is the part of *pgxpool.Pool and pgx.Tx that the store runs
// statements on.
type querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// translatingQuerier applies translate to the errors of every statement,
// including those the driver reports only while reading the result.
type translatingQuerier struct{ h querier }

func (q translatingQuerier) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	tag, err := q.h.Exec(ctx, sql, args...)
	return tag, translate(err)
}

func (q translatingQuerier) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	rows, err := q.h.Query(ctx, sql, args...)
	return translatingRows{rows}, translate(err)
}

func (q translatingQuerier) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return translatingRow{q.h.QueryRow(ctx, sql, args...)}
}

type translatingRows struct{ pgx.Rows }

func (r translatingRows) Err() error { return translate(r.Rows.Err()) }

func (r translatingRows) Scan(dest ...any) error { return translate(r.Rows.Scan(dest...)) }

type translatingRow struct{ row pgx.Row }

func (r translatingRow) Scan(dest ...any) error { return translate(r.row.Scan(dest...)) }
