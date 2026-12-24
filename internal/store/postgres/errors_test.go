package postgres

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/postgres/postgrestest"
)

func TestMapError(t *testing.T) {
	t.Parallel()
	pg := func(code string) error {
		return &pgconn.PgError{Severity: "ERROR", Code: code, Message: "message", Detail: "Key (k)=(secret-value)"}
	}
	other := errors.New("other")
	tests := []struct {
		name       string
		err        error
		fkConflict bool
		want       error
	}{
		{"no rows", pgx.ErrNoRows, false, store.ErrNotFound},
		{"unique", pg(codeUniqueViolation), false, store.ErrConflict},
		{"missing parent", pg(codeForeignKeyViolation), false, store.ErrNotFound},
		{"still referenced", pg(codeForeignKeyViolation), true, store.ErrConflict},
		{"lock timeout", pg(codeLockNotAvailable), false, store.ErrBusy},
		{"deadlock", pg(codeDeadlockDetected), false, store.ErrBusy},
		{"serialization", pg(codeSerializationFailure), false, store.ErrBusy},
		{"already translated", translate(pg(codeLockNotAvailable)), false, store.ErrBusy},
		{"bad encoding", pg(codeBadEncoding), false, domain.ErrInvalid},
		{"bad value", pg(codeDataException), false, domain.ErrInvalid},
		{"program limit", pg(codeProgramLimitExceeded), false, domain.ErrInvalid},
		{"other", other, false, other},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := mapError(tc.err, "doing it", tc.fkConflict)
			if !errors.Is(err, tc.want) || !strings.HasPrefix(err.Error(), "doing it: ") {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
			if strings.Contains(err.Error(), "secret-value") {
				t.Errorf("err %q quotes the stored value", err)
			}
		})
	}
	if err := mapError(nil, "doing it", false); err != nil {
		t.Errorf("nil gave %v", err)
	}
	for _, code := range []string{"23514", codeInsufficientPrivilege} {
		err := mapError(pg(code), "doing it", false)
		var pe *pgconn.PgError
		if !errors.As(err, &pe) || errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrNotFound) {
			t.Errorf("code %s: err = %v, want the driver's error wrapped", code, err)
		}
	}
}

func assertNoSecrets(t *testing.T, err error, secrets ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("no error")
	}
	for e := err; e != nil; e = errors.Unwrap(e) {
		for _, secret := range secrets {
			if secret != "" && strings.Contains(fmt.Sprintf("%v %+v", e, e), secret) {
				t.Errorf("error %q contains %q", e, secret)
			}
		}
	}
}

func TestErrorsDoNotContainTheAddress(t *testing.T) {
	t.Parallel()
	addr := &net.TCPAddr{IP: net.ParseIP("192.0.2.7"), Port: 5432}
	broken := &net.OpError{Op: "read", Net: "tcp", Addr: addr, Err: errors.New("broken pipe")}
	assertNoSecrets(t, translate(fmt.Errorf("receiving: %w", broken)), "192.0.2.7")

	canceled := translate(&net.OpError{Op: "read", Net: "tcp", Addr: addr, Err: context.Canceled})
	assertNoSecrets(t, canceled, "192.0.2.7")
	if !errors.Is(canceled, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", canceled)
	}

	if !strings.HasPrefix(canceled.Error(), "context canceled") {
		t.Errorf("a canceled statement reads %q", canceled)
	}

	echoed := connectionReason(&pgconn.PgError{Code: "3D000", Message: `database "word@host/db" does not exist`})
	if strings.Contains(echoed, "word") || !strings.Contains(echoed, "3D000") {
		t.Errorf("reason = %q", echoed)
	}
}

func TestOpenErrorsDoNotContainTheURL(t *testing.T) {
	t.Parallel()
	var lc net.ListenConfig
	l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	addr := l.Addr().String()

	for name, raw := range map[string]string{
		"unreachable":   "postgres://someuser:hunter2secret@" + addr + "/somedb?sslmode=disable",
		"unparseable":   "postgres://someuser:hunter2secret@[::1/somedb",
		"bad parameter": "postgres://someuser:hunter2secret@" + addr + "/somedb?sslmode=hunter2secret",
		"keywords":      "host=127.0.0.1 password=hunter2secret port=x",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, openErr := Open(t.Context(), raw)
			assertNoSecrets(t, openErr, raw, "hunter2secret", addr)
			_, migrateErr := Migrate(t.Context(), raw)
			assertNoSecrets(t, migrateErr, raw, "hunter2secret", addr)
		})
	}
	if _, err := Open(t.Context(), ""); err == nil {
		t.Error("an empty URL was accepted")
	}
}

func TestServerRefusalDoesNotContainTheURL(t *testing.T) {
	t.Parallel()
	u, err := url.Parse(postgrestest.URL(t))
	if err != nil || u.User == nil {
		t.Fatalf("%s must be a postgres:// URL with a user", postgrestest.URLVar)
	}
	u.Path = "/" + postgrestest.Name("missing_")
	raw := u.String()
	_, err = Open(t.Context(), raw)
	password, _ := u.User.Password()
	assertNoSecrets(t, err, raw, password, u.Host)
	if !strings.Contains(err.Error(), "3D000") || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("err = %v, want the SQLSTATE and the server's message", err)
	}
}
