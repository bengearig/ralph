package domain

import (
	"fmt"
	"strconv"
	"strings"
)

// MaxSlugLen is the longest slug in canonical form.
const MaxSlugLen = 60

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
	if len(s) > MaxSlugLen {
		s = strings.TrimRight(s[:MaxSlugLen], "-")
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

// SuffixSlug returns slug followed by -n, shortening slug so that the result is
// still a canonical slug.
func SuffixSlug(slug string, n int) string {
	suffix := "-" + strconv.Itoa(n)
	if len(slug)+len(suffix) > MaxSlugLen {
		slug = strings.TrimRight(slug[:MaxSlugLen-len(suffix)], "-")
	}
	return slug + suffix
}
