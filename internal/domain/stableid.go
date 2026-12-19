package domain

import (
	"fmt"
	"strings"

	"github.com/google/uuid"
)

const stableIDLength = 36

// NewStableID returns a new lowercase, hyphenated UUID version 7.
func NewStableID() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", fmt.Errorf("generate stable id: %w", err)
	}
	return id.String(), nil
}

// ValidStableID returns nil only for a canonical lowercase hyphenated UUID of version 7 and RFC 4122 variant.
func ValidStableID(s string) error {
	if len(s) != stableIDLength || s != strings.ToLower(s) {
		return fmt.Errorf("%w: stable id %q must be a lowercase hyphenated UUID", ErrInvalid, s)
	}
	id, err := uuid.Parse(s)
	if err != nil {
		return fmt.Errorf("%w: stable id %q: %w", ErrInvalid, s, err)
	}
	if id.Version() != 7 || id.Variant() != uuid.RFC4122 {
		return fmt.Errorf("%w: stable id %q must be a version 7 UUID with the RFC 4122 variant", ErrInvalid, s)
	}
	return nil
}
