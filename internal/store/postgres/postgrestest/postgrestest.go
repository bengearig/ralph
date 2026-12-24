// Package postgrestest gives tests their own schema on the PostgreSQL server
// named by RALPH_TEST_POSTGRES_URL. It is imported only by tests, and does not
// import the adapter, so the adapter's own tests can use it.
package postgrestest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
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
	if _, err := conn.Exec(ctx, sql); err != nil {
		t.Errorf("running %q%s", sql, serverMessage(err))
	}
}

// serverMessage leaves out the driver's text, which names the address.
func serverMessage(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return ": " + pe.Message
	}
	return ""
}
