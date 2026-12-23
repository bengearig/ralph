package store

import (
	"context"
	"time"

	"github.com/bengearig/ralph/internal/domain"
)

// GrantFilter selects grants. A zero field means any.
type GrantFilter struct {
	PrincipalID int64
	ProjectID   int64
}

// IdentityStore holds a server's principals, their API keys and their grants on
// projects. It is optional: the Store interface does not include it. When a
// store implements it, so does the Store that InTx passes to its function.
//
// A create validates the entity first, sets ID and CreatedAt from the store
// clock in UTC and updates the struct passed in. A missing row or parent returns
// ErrNotFound, a duplicate within a uniqueness scope ErrConflict and an invalid
// value an error wrapping domain.ErrInvalid; a refused write changes nothing.
// Times read back are UTC with nanosecond precision. Lists are never nil. No
// error quotes a value passed in, which could be a key.
type IdentityStore interface {
	// CreatePrincipal stores an enabled principal, whatever DisabledAt says. The
	// name is unique in the database.
	CreatePrincipal(ctx context.Context, p *domain.Principal) error
	// GetPrincipal returns the principal with the ID.
	GetPrincipal(ctx context.Context, id int64) (domain.Principal, error)
	// GetPrincipalByName returns the principal with the name.
	GetPrincipalByName(ctx context.Context, name string) (domain.Principal, error)
	// ListPrincipals returns every principal in ascending ID order.
	ListPrincipals(ctx context.Context) ([]domain.Principal, error)
	// SetPrincipalAdmin gives or takes the server-admin right.
	SetPrincipalAdmin(ctx context.Context, id int64, admin bool) error
	// SetPrincipalDisabled disables the principal as of the time, or enables it
	// when at is nil. A zero time is invalid.
	SetPrincipalDisabled(ctx context.Context, id int64, at *time.Time) error

	// CreateAPIKey stores a key that is neither revoked nor used, whatever
	// RevokedAt, RevokedBy and LastUsedAt say. The prefix is unique in the
	// database.
	CreateAPIKey(ctx context.Context, k *domain.APIKey) error
	// GetAPIKeyByPrefix returns the key with the prefix, usable or not.
	GetAPIKeyByPrefix(ctx context.Context, prefix string) (domain.APIKey, error)
	// ListAPIKeys returns the principal's keys, or every key when principalID is
	// 0, in ascending ID order.
	ListAPIKeys(ctx context.Context, principalID int64) ([]domain.APIKey, error)
	// RevokeAPIKey records when and by whom the key was revoked; a nil by is the
	// server CLI. A revoked key keeps its first time and author. A zero time is
	// invalid.
	RevokeAPIKey(ctx context.Context, id int64, at time.Time, by *int64) error
	// TouchAPIKey records when the key was last used. A zero time is invalid.
	TouchAPIKey(ctx context.Context, id int64, at time.Time) error

	// SetGrant gives the principal the role on the project. When the grant
	// exists only its role changes, and g takes the stored CreatedAt and
	// CreatedBy.
	SetGrant(ctx context.Context, g *domain.Grant) error
	// DeleteGrant removes the principal's grant on the project.
	DeleteGrant(ctx context.Context, principalID, projectID int64) error
	// GetGrant returns the principal's grant on the project.
	GetGrant(ctx context.Context, principalID, projectID int64) (domain.Grant, error)
	// ListGrants returns the filtered grants ordered by principal ID, then
	// project ID.
	ListGrants(ctx context.Context, f GrantFilter) ([]domain.Grant, error)

	// CountUsableAdmins counts the enabled admin principals that have a key
	// usable at now, as domain.APIKey.Usable defines it.
	CountUsableAdmins(ctx context.Context, now time.Time) (int, error)
}
