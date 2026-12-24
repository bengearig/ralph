// Package postgrestest gives tests their own schema on the PostgreSQL server
// named by RALPH_TEST_POSTGRES_URL. It is imported only by tests, and does not
// import the adapter, so the adapter's own tests can use it.
package postgrestest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// URLVar names the server, which needs pgvector. scripts/test-postgres.sh
	// starts one.
	URLVar = "RALPH_TEST_POSTGRES_URL"
	// RequireVar set to 1 makes a test without a server fail instead of skip.
	RequireVar = "RALPH_TEST_REQUIRE_POSTGRES"
)

const (
	// MaxConns keeps parallel tests within the server's connection limit.
	MaxConns = 2
	// MigrateLockTimeout allows for parallel tests queuing on the lock that
	// serializes migrations across the database.
	MigrateLockTimeout = time.Minute

	dropTimeout = time.Minute
)

type settings struct{ url, require string }

var environment = sync.OnceValue(func() settings {
	return settings{url: os.Getenv(URLVar), require: os.Getenv(RequireVar)}
})

// URL returns the server's URL, skipping the test when none is set.
func URL(t testing.TB) string {
	t.Helper()
	return environment().serverURL(t)
}

func (s settings) serverURL(t testing.TB) string {
	t.Helper()
	switch {
	case s.url != "":
	case s.require == "1":
		t.Fatalf("%s is 1 but %s is not set", RequireVar, URLVar)
	default:
		t.Skipf("%s is not set; run scripts/test-postgres.sh for a server", URLVar)
	}
	return s.url
}

// Schema returns the server's URL and a schema name of the test's own, which is
// dropped when the test ends. It skips the test when no server is set.
func Schema(t testing.TB) (url, schema string) {
	t.Helper()
	url = URL(t)
	schema = Name("ralph_test_")
	t.Cleanup(func() {
		Exec(t, url, `DROP SCHEMA IF EXISTS `+pgx.Identifier{schema}.Sanitize()+` CASCADE`)
	})
	return url, schema
}

// Database returns the URL of a new database of the test's own, without the
// vector extension, which is dropped when the test ends. It skips the test when
// no server is set.
func Database(t testing.TB) string {
	t.Helper()
	server := URL(t)
	u, err := url.Parse(server)
	if err != nil || u.Scheme == "" {
		t.Fatalf("%s must be a postgres:// URL", URLVar)
	}
	name := Name("ralph_test_db_")
	Exec(t, server, `CREATE DATABASE `+name)
	t.Cleanup(func() { Exec(t, server, `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`) })
	u.Path = "/" + name
	return u.String()
}

// Name returns prefix followed by random hex digits.
func Name(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// Exec runs one statement on the server at url on its own connection, also
// during a test's cleanup.
func Exec(t testing.TB, url, sql string) {
	t.Helper()
	onConnection(t, url, func(ctx context.Context, conn *pgx.Conn) {
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Errorf("running %q%s", sql, serverMessage(err))
		}
	})
}

// Strings returns the values of a query of one text column, as Exec runs.
func Strings(t testing.TB, url, sql string) []string {
	t.Helper()
	var values []string
	onConnection(t, url, func(ctx context.Context, conn *pgx.Conn) {
		rows, err := conn.Query(ctx, sql)
		if err == nil {
			values, err = pgx.CollectRows(rows, pgx.RowTo[string])
		}
		if err != nil {
			t.Errorf("querying %q%s", sql, serverMessage(err))
		}
	})
	return values
}

func onConnection(t testing.TB, url string, fn func(context.Context, *pgx.Conn)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), dropTimeout)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Errorf("%s could not be parsed", URLVar)
		return
	}
	conn, err := pgx.ConnectConfig(ctx, cfg.ConnConfig)
	if err != nil {
		t.Errorf("cannot connect to the server named by %s%s", URLVar, serverMessage(err))
		return
	}
	defer func() { _ = conn.Close(ctx) }()
	fn(ctx, conn)
}

// serverMessage leaves out the driver's text, which names the address.
func serverMessage(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return ": " + pe.Message
	}
	return ""
}
