package domain

import (
	"fmt"
	"regexp"
	"time"
)

// PrincipalKind classifies a principal.
type PrincipalKind string

// PrincipalAPIKey is a principal that authenticates with API keys.
const PrincipalAPIKey PrincipalKind = "api_key"

// Principal is who a request is authenticated as on a server.
type Principal struct {
	ID        int64
	Name      string
	Kind      PrincipalKind
	Admin     bool
	CreatedAt time.Time
	// DisabledAt is nil while the principal is enabled.
	DisabledAt *time.Time
}

// APIKey is one of a principal's keys. It holds the hash of the key, never the key.
type APIKey struct {
	ID          int64
	PrincipalID int64
	Name        string
	Prefix      string
	Hash        string
	CreatedAt   time.Time
	// CreatedBy and RevokedBy are principal IDs, nil when done from the server CLI.
	CreatedBy  *int64
	ExpiresAt  *time.Time
	RevokedAt  *time.Time
	RevokedBy  *int64
	LastUsedAt *time.Time
}

// Usable reports whether k is neither revoked nor expired at the given time.
func (k APIKey) Usable(at time.Time) bool {
	return k.RevokedAt == nil && (k.ExpiresAt == nil || at.Before(*k.ExpiresAt))
}

// Role is the access a grant gives to a project.
type Role string

// The roles.
const (
	RoleRead  Role = "read"
	RoleWrite Role = "write"
)

// AllowsWrite reports whether r permits changing a project.
func (r Role) AllowsWrite() bool { return r == RoleWrite }

// Grant gives a principal a role on a project.
type Grant struct {
	PrincipalID int64
	ProjectID   int64
	Role        Role
	CreatedAt   time.Time
	// CreatedBy is a principal ID, nil when done from the server CLI.
	CreatedBy *int64
}

var (
	principalNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	keyPrefixPattern     = regexp.MustCompile(`^[a-z2-7]{8}$`)
	keyHashPattern       = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// The identity errors below never quote a value: a key passed in the wrong
// field must not reach a log.

// Validate returns the first problem with p as an error wrapping ErrInvalid.
func (p Principal) Validate() error {
	var name, kind error
	if !principalNamePattern.MatchString(p.Name) {
		name = fmt.Errorf("%w: Name must be 1 to 64 lowercase letters, digits, '.', '_' or '-', "+
			"starting with a letter or digit", ErrInvalid)
	}
	if p.Kind != PrincipalAPIKey {
		kind = fmt.Errorf("%w: Kind must be %s", ErrInvalid, PrincipalAPIKey)
	}
	return firstError(name, kind)
}

// Validate returns the first problem with k as an error wrapping ErrInvalid.
func (k APIKey) Validate() error {
	var prefix, hash error
	if !keyPrefixPattern.MatchString(k.Prefix) {
		prefix = fmt.Errorf("%w: Prefix must be 8 lowercase base32 characters", ErrInvalid)
	}
	if !keyHashPattern.MatchString(k.Hash) {
		hash = fmt.Errorf("%w: Hash must be 64 lowercase hexadecimal characters", ErrInvalid)
	}
	return firstError(RequireText("Name", k.Name), prefix, hash)
}

// Validate returns the first problem with g as an error wrapping ErrInvalid.
func (g Grant) Validate() error {
	if g.Role != RoleRead && g.Role != RoleWrite {
		return fmt.Errorf("%w: Role must be %s or %s", ErrInvalid, RoleRead, RoleWrite)
	}
	return nil
}
