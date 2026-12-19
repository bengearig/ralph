package domain

import (
	"fmt"
	"strings"
)

const maxSlugLen = 60

// Slugify turns a title into a slug of lowercase ASCII letters and digits joined by single dashes.
func Slugify(title string) string {
	var b strings.Builder
	dash := false
	for _, c := range strings.ToLower(title) {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(c)
		} else {
			dash = true
		}
	}
	s := b.String()
	if len(s) > maxSlugLen {
		s = strings.TrimRight(s[:maxSlugLen], "-")
	}
	return s
}

// ValidateSlug returns an error wrapping ErrInvalid unless s is a non-empty slug in canonical form.
func ValidateSlug(s string) error {
	if s == "" {
		return fmt.Errorf("%w: slug must not be empty", ErrInvalid)
	}
	if Slugify(s) != s {
		return fmt.Errorf("%w: slug %q must use lowercase letters and digits separated by single dashes", ErrInvalid, s)
	}
	return nil
}
