package postgres

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

// Times are stored as the text the SQLite store writes.
func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func parseTime(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("parsing stored time %q: %w", s, err)
	}
	return t.UTC(), nil
}

// nullableTime is NULL for the zero time.
func nullableTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return formatTime(t)
}

// formatOptionalTime stores an unset time as empty text.
func formatOptionalTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return formatTime(t)
}

func parseOptionalTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	return parseTime(s)
}

// timeKey is t as the SQL function ralph_time_key writes a stored time, which
// unlike the stored text sorts by time.
func timeKey(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000000000") }

// limitArg is the argument of LIMIT for a limit where 0 means none.
func limitArg(limit int) any {
	if limit == 0 {
		return nil
	}
	return limit
}

// createdOr returns the creation time a caller gave a create, else now.
func createdOr(given, now time.Time) time.Time {
	if given.IsZero() {
		return now.UTC()
	}
	return given.UTC()
}

// stableID returns id, or a new one when id is empty, and rejects a malformed one.
func stableID(id string) (string, error) {
	if id == "" {
		return domain.NewStableID()
	}
	return id, domain.ValidStableID(id)
}

// holdable reports whether PostgreSQL can hold every value as text.
func holdable(values ...string) bool {
	for _, v := range values {
		if !utf8.ValidString(v) || strings.IndexByte(v, 0) >= 0 {
			return false
		}
	}
	return true
}

// checkText rejects a write of text PostgreSQL cannot hold before it is sent,
// where the server's refusal would abort the transaction. what names the write
// and must not quote the values.
func checkText(what string, values ...string) error {
	if !holdable(values...) {
		return fmt.Errorf("%s: PostgreSQL cannot hold NUL characters or invalid UTF-8: %w", what, domain.ErrInvalid)
	}
	return nil
}

func affectedOne(tag pgconn.CommandTag, what string) error {
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%s: %w", what, store.ErrNotFound)
	}
	return nil
}

// queryArgs collects the arguments of a query built in parts.
type queryArgs []any

// add appends v and returns its placeholder.
func (a *queryArgs) add(v any) string {
	*a = append(*a, v)
	return "$" + strconv.Itoa(len(*a))
}
