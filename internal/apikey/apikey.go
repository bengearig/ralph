// Package apikey generates and checks the API keys a server authenticates.
package apikey

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/domain"
)

const (
	scheme      = "ralph"
	prefixBytes = 5
	secretBytes = 32
	day         = 24 * time.Hour
)

var (
	encoding   = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)
	keyPattern = regexp.MustCompile(`^` + scheme + `_([a-z2-7]{8})_[a-z2-7]{52}$`)
	// Any case and any length of secret: a mistyped key is still mostly secret.
	secretPattern = regexp.MustCompile(`(?i)(` + scheme + `_[a-z2-7]{8})_[a-z2-7]+`)
)

// Generate returns a new key read from random, which should be crypto/rand.Reader,
// with the prefix that identifies it and the hash to store.
func Generate(random io.Reader) (key, prefix, hash string, err error) {
	var b [prefixBytes + secretBytes]byte
	if _, err := io.ReadFull(random, b[:]); err != nil {
		return "", "", "", fmt.Errorf("generating an API key: %w", err)
	}
	prefix = encoding.EncodeToString(b[:prefixBytes])
	key = scheme + "_" + prefix + "_" + encoding.EncodeToString(b[prefixBytes:])
	return key, prefix, hashKey(key), nil
}

// Parse returns the prefix of key. The error never quotes key.
func Parse(key string) (prefix string, err error) {
	m := keyPattern.FindStringSubmatch(key)
	if m == nil {
		return "", fmt.Errorf("%w: not a ralph API key", domain.ErrInvalid)
	}
	return m[1], nil
}

// Redact returns s with the secret of every key in it left out. Prefixes stay.
func Redact(s string) string {
	return secretPattern.ReplaceAllString(s, "${1}_REDACTED")
}

// Matches reports whether hash is the stored hash of key, in constant time.
func Matches(key, hash string) bool {
	return subtle.ConstantTimeCompare([]byte(hashKey(key)), []byte(hash)) == 1
}

func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// ParseExpiry parses how long a key lasts: whole days such as "90d", or a Go
// duration. It must be positive. The error never quotes s, which may be a key
// given by mistake.
func ParseExpiry(s string) (time.Duration, error) {
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.ParseUint(days, 10, 64)
		if err == nil && n > 0 && n <= uint64(math.MaxInt64/day) {
			return time.Duration(n) * day, nil
		}
	} else if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d, nil
	}
	return 0, fmt.Errorf("%w: expiry must be a positive number of days such as 90d, or a duration such as 12h",
		domain.ErrInvalid)
}
