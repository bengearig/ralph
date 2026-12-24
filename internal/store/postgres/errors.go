package postgres

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strings"
	"syscall"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

// SQLSTATE codes the adapter tells apart.
const (
	codeInsufficientPrivilege = "42501"
	codeForeignKeyViolation   = "23503"
	codeUniqueViolation       = "23505"
	codeSerializationFailure  = "40001"
	codeDeadlockDetected      = "40P01"
	codeLockNotAvailable      = "55P03"
	codeBadEncoding           = "22021"
	codeDataException         = "22000"
	codeProgramLimitExceeded  = "54000"
)

// busyError reads as store.ErrBusy and keeps the driver's error in the chain.
type busyError struct{ cause error }

func (e *busyError) Error() string { return store.ErrBusy.Error() }

func (e *busyError) Unwrap() []error { return []error{store.ErrBusy, e.cause} }

// connectionError describes a failure of the connection without the server's
// address, so it deliberately does not wrap the driver's error.
type connectionError struct {
	message string
	// ctxErr is the context's error when that ended the attempt.
	ctxErr error
}

func (e *connectionError) Error() string { return e.message }

func (e *connectionError) Unwrap() error { return e.ctxErr }

// translate is applied to every error the driver returns. It turns lock waits,
// deadlocks and serialization failures into store.ErrBusy and replaces errors
// that name the server's address.
func translate(err error) error {
	if err == nil {
		return nil
	}
	var connect *pgconn.ConnectError
	var network *net.OpError
	if errors.As(err, &connect) || errors.As(err, &network) {
		return newConnectionError(err)
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		switch pe.Code {
		case codeLockNotAvailable, codeDeadlockDetected, codeSerializationFailure:
			var busy *busyError
			if !errors.As(err, &busy) {
				return &busyError{cause: err}
			}
		}
	}
	return err
}

func newConnectionError(err error) error {
	for _, ctxErr := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, ctxErr) {
			return &connectionError{message: ctxErr.Error(), ctxErr: ctxErr}
		}
	}
	return &connectionError{message: "the PostgreSQL connection failed: " + connectionReason(err)}
}

func connectionReason(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		// An '@' suggests a misparsed URL, whose database or user name, which
		// the server echoes, can hold part of the password.
		if strings.Contains(pe.Message, "@") {
			return "the server refused the connection (SQLSTATE " + pe.Code + ")"
		}
		return pe.Message + " (SQLSTATE " + pe.Code + ")"
	}
	var (
		dns       *net.DNSError
		network   net.Error
		authority x509.UnknownAuthorityError
		hostname  x509.HostnameError
		invalid   x509.CertificateInvalidError
		verify    *tls.CertificateVerificationError
	)
	switch {
	case errors.As(err, &dns):
		return "the host name could not be resolved"
	case errors.As(err, &authority), errors.As(err, &hostname), errors.As(err, &invalid), errors.As(err, &verify):
		return "the server's TLS certificate could not be verified"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH):
		return "the network is unreachable"
	case errors.Is(err, syscall.ENOENT):
		return "the server's socket does not exist"
	case errors.As(err, &network) && network.Timeout():
		return "timed out"
	}
	return "network or protocol error"
}

// mapError wraps err with what and translates the driver's outcomes: no rows
// and a foreign-key violation give ErrNotFound (a missing parent), or
// ErrConflict when fkConflict is set (a row still referenced); a unique
// violation gives ErrConflict; a value Postgres cannot hold gives
// domain.ErrInvalid.
func mapError(err error, what string, fkConflict bool) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%s: %w", what, store.ErrNotFound)
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		// The driver's error is left out: its detail quotes stored values.
		switch pe.Code {
		case codeUniqueViolation:
			return fmt.Errorf("%s: %w", what, store.ErrConflict)
		case codeForeignKeyViolation:
			if fkConflict {
				return fmt.Errorf("%s: still referenced: %w", what, store.ErrConflict)
			}
			return fmt.Errorf("%s: missing parent: %w", what, store.ErrNotFound)
		case codeBadEncoding, codeDataException, codeProgramLimitExceeded:
			return fmt.Errorf("%s: %s: %w", what, pe.Message, domain.ErrInvalid)
		}
	}
	return fmt.Errorf("%s: %w", what, translate(err))
}
