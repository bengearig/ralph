package store

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
)

// StoreIDMetaKey is the metadata key that holds the store identifier.
const StoreIDMetaKey = "store_id"

const (
	storeIDAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	storeIDLength   = 3
	storeIDAttempts = 100
)

// GenerateStoreID returns a random identifier, each character drawn uniformly
// from the alphabet by rejection sampling.
func GenerateStoreID() (string, error) {
	n := len(storeIDAlphabet)
	limit := 256 - 256%n
	out := make([]byte, 0, storeIDLength)
	buf := make([]byte, 16)
	for len(out) < storeIDLength {
		if _, err := rand.Read(buf); err != nil {
			return "", fmt.Errorf("generate store identifier: %w", err)
		}
		for _, b := range buf {
			if int(b) >= limit {
				continue
			}
			out = append(out, storeIDAlphabet[int(b)%n])
			if len(out) == storeIDLength {
				break
			}
		}
	}
	return string(out), nil
}

// StoreID returns the stored identifier, or an error wrapping ErrNotFound when
// there is none. It never creates one.
func StoreID(ctx context.Context, st Store) (string, error) {
	id, err := st.GetMeta(ctx, StoreIDMetaKey)
	if err != nil {
		return "", fmt.Errorf("store identifier: %w", err)
	}
	return id, nil
}

// EnsureStoreID returns the stored identifier, generating and keeping one when
// there is none. The result is not cached: the call may run inside a
// transaction that rolls back.
func EnsureStoreID(ctx context.Context, st Store) (string, error) {
	return EnsureStoreIDAvoiding(ctx, st, nil, nil)
}

// EnsureFreeStoreID is EnsureStoreID with a new identifier that is not in
// taken. A stored one is returned even when taken, since it may already be in
// use. A nil generate means GenerateStoreID.
func EnsureFreeStoreID(ctx context.Context, st Store, generate func() (string, error), taken map[string]bool) (string, error) {
	return EnsureStoreIDAvoiding(ctx, st, generate, func() (map[string]bool, error) { return taken, nil })
}

// EnsureStoreIDAvoiding is EnsureFreeStoreID with the taken identifiers read
// only when one has to be generated. A nil taken means none are.
func EnsureStoreIDAvoiding(ctx context.Context, st Store, generate func() (string, error), taken func() (map[string]bool, error)) (string, error) {
	id, err := st.GetMeta(ctx, StoreIDMetaKey)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return "", err
	}
	var used map[string]bool
	if taken != nil {
		if used, err = taken(); err != nil {
			return "", err
		}
	}
	if generate == nil {
		generate = GenerateStoreID
	}
	for range storeIDAttempts {
		gen, err := generate()
		if err != nil {
			return "", err
		}
		if !used[gen] {
			return st.SetMetaIfAbsent(ctx, StoreIDMetaKey, gen)
		}
	}
	return "", fmt.Errorf("no free store identifier found in %d attempts", storeIDAttempts)
}
