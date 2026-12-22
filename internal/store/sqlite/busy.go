package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/bengearig/ralph/internal/store"
)

// sqlHandle is the part of *sql.DB and *sql.Tx that the store runs statements on.
type sqlHandle interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// busyQuerier maps the errors of every statement run on a handle. Errors met
// while iterating rows pass unmapped: writes do not go through QueryContext.
type busyQuerier struct{ h sqlHandle }

func (q busyQuerier) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	res, err := q.h.ExecContext(ctx, query, args...)
	return res, mapBusy(err)
}

func (q busyQuerier) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	rows, err := q.h.QueryContext(ctx, query, args...)
	return rows, mapBusy(err)
}

func (q busyQuerier) QueryRowContext(ctx context.Context, query string, args ...any) scanner {
	return busyRow{q.h.QueryRowContext(ctx, query, args...)}
}

type busyRow struct{ row *sql.Row }

func (r busyRow) Scan(dest ...any) error { return mapBusy(r.row.Scan(dest...)) }

// busyError reads as store.ErrBusy and keeps the driver's error in the chain.
type busyError struct{ cause error }

func (e *busyError) Error() string { return store.ErrBusy.Error() }

func (e *busyError) Unwrap() []error { return []error{store.ErrBusy, e.cause} }

// mapBusy turns SQLITE_BUSY, extended codes included, into store.ErrBusy and
// returns any other error as it is.
func mapBusy(err error) error {
	var se *sqlite.Error
	if errors.As(err, &se) && se.Code()&0xff == sqlite3.SQLITE_BUSY {
		return &busyError{cause: err}
	}
	return err
}
