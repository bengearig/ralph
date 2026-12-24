package domain

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const maxClaimText = 255

// MilestoneClaim keeps a second run off a milestone. It never lapses.
type MilestoneClaim struct {
	MilestoneID int64
	// Holder identifies the clone that claimed.
	Holder string
	// Host names the holder's machine to a person.
	Host string
	// Work is the ID of what is run: the milestone's, or a one-off task's.
	Work string
	// PrincipalID is zero without an actor. Principal is its name, set on read.
	PrincipalID int64
	Principal   string
	StartedAt   time.Time
}

// Validate returns an error wrapping ErrInvalid for the first problem with c.
func (c MilestoneClaim) Validate() error {
	if c.MilestoneID <= 0 {
		return fmt.Errorf("%w: a claim needs a milestone", ErrInvalid)
	}
	for _, f := range []struct{ name, value string }{
		{"holder", c.Holder},
		{"host", c.Host},
		{"work", c.Work},
	} {
		if err := RequireText(f.name, f.value); err != nil {
			return err
		}
		if len(f.value) > maxClaimText || !utf8.ValidString(f.value) || strings.ContainsFunc(f.value, unicode.IsControl) {
			return fmt.Errorf("%w: %s must be at most %d bytes of text without control characters",
				ErrInvalid, f.name, maxClaimText)
		}
	}
	return nil
}
