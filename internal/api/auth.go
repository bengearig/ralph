package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/apikey"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

const lastUseInterval = time.Minute

// unknownKeyHash is compared when there is no key to compare with, so that an
// unknown prefix costs the same hashing as a wrong secret. No key hashes to it.
var unknownKeyHash = strings.Repeat("0", 64)

type principalKey struct{}

// principal returns who the request of ctx was authenticated as.
func principal(ctx context.Context) (domain.Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(domain.Principal)
	return p, ok
}

// rejection is why credentials were refused. It is for the log only: every
// rejected request gets the same answer.
type rejection struct {
	reason string
	// prefix is that of a well-formed key, else empty.
	prefix string
}

func (e *rejection) Error() string { return e.reason }

// withAuthentication requires a usable API key for every request but a health
// check and a read of the API description, unknown routes included.
func (s *server) withAuthentication(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pattern := s.mux.Handler(r); pattern == healthRoute || pattern == openAPIRoute {
			next.ServeHTTP(w, r)
			return
		}
		p, err := s.authenticate(r)
		if refused, ok := errors.AsType[*rejection](err); ok {
			attrs := []slog.Attr{slog.String("reason", refused.reason), slog.String("request_id", requestID(r.Context()))}
			if refused.prefix != "" {
				attrs = append(attrs, slog.String("key_prefix", refused.prefix))
			}
			s.log.LogAttrs(r.Context(), slog.LevelInfo, "request unauthenticated", attrs...)
			s.fail(w, r, ErrUnauthenticated)
			return
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, p)))
	})
}

// authenticate returns the principal of the request's key and records the use of
// the key. The error is a *rejection unless the store failed.
func (s *server) authenticate(r *http.Request) (domain.Principal, error) {
	ctx := r.Context()
	key, prefix, err := bearerKey(r.Header)
	if err != nil {
		return domain.Principal{}, err
	}
	if s.identity == nil {
		return domain.Principal{}, errors.New("no identity store configured")
	}
	stored, err := s.identity.GetAPIKeyByPrefix(ctx, prefix)
	if errors.Is(err, store.ErrNotFound) {
		apikey.Matches(key, unknownKeyHash)
		return domain.Principal{}, &rejection{reason: "unknown key", prefix: prefix}
	}
	if err != nil {
		return domain.Principal{}, storeFailure("authenticating", err)
	}
	now := s.now()
	switch {
	case !apikey.Matches(key, stored.Hash):
		return domain.Principal{}, &rejection{reason: "wrong secret", prefix: prefix}
	case stored.RevokedAt != nil:
		return domain.Principal{}, &rejection{reason: "key revoked", prefix: prefix}
	case !stored.Usable(now):
		return domain.Principal{}, &rejection{reason: "key expired", prefix: prefix}
	}
	p, err := s.identity.GetPrincipal(ctx, stored.PrincipalID)
	if err != nil {
		return domain.Principal{}, storeFailure("authenticating", err)
	}
	if p.DisabledAt != nil {
		return domain.Principal{}, &rejection{reason: "principal disabled", prefix: prefix}
	}
	s.recordUse(ctx, stored, now)
	return p, nil
}

// bearerKey returns the key in the Authorization header and its prefix.
func bearerKey(h http.Header) (key, prefix string, err error) {
	values := h.Values("Authorization")
	switch {
	case len(values) == 0:
		return "", "", &rejection{reason: "no Authorization header"}
	case len(values) > 1:
		return "", "", &rejection{reason: "several Authorization headers"}
	}
	scheme, key, _ := strings.Cut(values[0], " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return "", "", &rejection{reason: "not the Bearer scheme"}
	}
	key = strings.TrimLeft(key, " ")
	prefix, err = apikey.Parse(key)
	if err != nil {
		return "", "", &rejection{reason: "malformed key"}
	}
	return key, prefix, nil
}

// storeFailure keeps only store.ErrBusy matchable: a missing or invalid row met
// while checking access is the server's fault, not a 404 or a 400.
func storeFailure(doing string, err error) error {
	if errors.Is(err, store.ErrBusy) {
		return fmt.Errorf("%s: %w", doing, err)
	}
	return errors.New(doing + ": " + err.Error())
}

// recordUse notes that key was used, at most once per lastUseInterval. A failure
// is only logged.
func (s *server) recordUse(ctx context.Context, key domain.APIKey, now time.Time) {
	if !lastUseStale(key, now) {
		return
	}
	s.lastUse.Lock()
	defer s.lastUse.Unlock()
	// A concurrent request may have recorded the use since key was read.
	current, err := s.identity.GetAPIKeyByPrefix(ctx, key.Prefix)
	if err == nil && lastUseStale(current, now) {
		err = s.identity.TouchAPIKey(ctx, current.ID, now)
	}
	if err != nil {
		s.log.WarnContext(ctx, "recording the last use of a key failed",
			"error", err, "key_prefix", key.Prefix, "request_id", requestID(ctx))
	}
}

func lastUseStale(key domain.APIKey, now time.Time) bool {
	return key.LastUsedAt == nil || now.Sub(*key.LastUsedAt) >= lastUseInterval
}
