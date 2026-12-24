package domain

import "strings"

// CleanText replaces invalid UTF-8 in s with U+FFFD and removes NUL, which
// PostgreSQL cannot hold.
func CleanText(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "")
}
