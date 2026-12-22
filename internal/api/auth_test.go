package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/apikey"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

// testKey authenticates against stubIdentity, for the tests of everything else.
var testKey, testPrefix, testHash = newStubKey()

func newStubKey() (key, prefix, hash string) {
	key, prefix, hash, err := apikey.Generate(rand.Reader)
	if err != nil {
		panic(err)
	}
	return key, prefix, hash
}

type stubIdentity struct{ store.IdentityStore }

func (stubIdentity) GetAPIKeyByPrefix(_ context.Context, prefix string) (domain.APIKey, error) {
	if prefix != testPrefix {
		return domain.APIKey{}, store.ErrNotFound
	}
	return domain.APIKey{ID: 1, PrincipalID: 1, Prefix: testPrefix, Hash: testHash}, nil
}

func (stubIdentity) GetPrincipal(context.Context, int64) (domain.Principal, error) {
	return domain.Principal{ID: 1, Name: "stub", Kind: domain.PrincipalAPIKey}, nil
}

func (stubIdentity) TouchAPIKey(context.Context, int64, time.Time) error { return nil }

func authorize(r *http.Request) { r.Header.Set("Authorization", "Bearer "+testKey) }

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// authFixture is the API over a real identity store, with a route that answers
// the name of the authenticated principal.
type authFixture struct {
	t       *testing.T
	store   *sqlite.Store
	clock   *testClock
	log     *bytes.Buffer
	server  *server
	handler http.Handler
	// seen is the principal of the latest request to reach the route.
	seen domain.Principal
}

// newAuthFixture lets wrap stand between the API and the store.
func newAuthFixture(t *testing.T, wrap func(store.IdentityStore) store.IdentityStore) *authFixture {
	t.Helper()
	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "server.db"), sqlite.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	f := &authFixture{
		t:     t,
		store: st,
		clock: &testClock{now: time.Date(2030, 1, 2, 3, 4, 5, 6, time.UTC)},
		log:   &bytes.Buffer{},
	}
	opts := testOptions(f.log)
	opts.Identity, opts.Projects, opts.Now = st, st, f.clock.Now
	if wrap != nil {
		opts.Identity = wrap(st)
	}
	s := newServer(opts)
	s.mux.HandleFunc("GET /test/whoami", func(w http.ResponseWriter, r *http.Request) {
		p, ok := principal(r.Context())
		if !ok {
			t.Error("no principal in the context")
		}
		f.seen = p
		_, _ = io.WriteString(w, p.Name)
	})
	f.server, f.handler = s, s.handler()
	return f
}

func (f *authFixture) principal(name string) domain.Principal {
	f.t.Helper()
	p := domain.Principal{Name: name, Kind: domain.PrincipalAPIKey}
	if err := f.store.CreatePrincipal(f.t.Context(), &p); err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *authFixture) key(p domain.Principal, expires *time.Time) (string, domain.APIKey) {
	f.t.Helper()
	key, prefix, hash, err := apikey.Generate(rand.Reader)
	if err != nil {
		f.t.Fatal(err)
	}
	k := domain.APIKey{PrincipalID: p.ID, Name: "test", Prefix: prefix, Hash: hash, ExpiresAt: expires}
	if err := f.store.CreateAPIKey(f.t.Context(), &k); err != nil {
		f.t.Fatal(err)
	}
	return key, k
}

func (f *authFixture) revoke(k domain.APIKey) {
	f.t.Helper()
	if err := f.store.RevokeAPIKey(f.t.Context(), k.ID, f.clock.Now(), nil); err != nil {
		f.t.Fatal(err)
	}
}

func (f *authFixture) lastUse(k domain.APIKey) *time.Time {
	f.t.Helper()
	got, err := f.store.GetAPIKeyByPrefix(f.t.Context(), k.Prefix)
	if err != nil {
		f.t.Fatal(err)
	}
	return got.LastUsedAt
}

// request sends one Authorization header for each value.
func (f *authFixture) request(method, target string, authorization ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequestWithContext(f.t.Context(), method, target, nil)
	for _, v := range authorization {
		req.Header.Add("Authorization", v)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, req)
	return w
}

func (f *authFixture) whoami(authorization ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.request(http.MethodGet, "/test/whoami", authorization...)
}

func (f *authFixture) wantOK(w *httptest.ResponseRecorder, name string) {
	f.t.Helper()
	if w.Code != http.StatusOK || w.Body.String() != name {
		f.t.Fatalf("got %d %s, want 200 %s", w.Code, w.Body, name)
	}
}

func wantUnauthenticated(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	detail := wantError(t, w, http.StatusUnauthorized, codeUnauthenticated)
	if detail.Message != ErrUnauthenticated.Error() {
		t.Errorf("message = %q, want %q", detail.Message, ErrUnauthenticated)
	}
	if got := w.Header().Get("WWW-Authenticate"); got != "Bearer" {
		t.Errorf("WWW-Authenticate = %q", got)
	}
}

func TestAuthenticated(t *testing.T) {
	t.Parallel()
	f := newAuthFixture(t, nil)
	p := f.principal("alice")
	f.principal("bob")
	key, _ := f.key(p, nil)
	later := f.clock.Now().Add(time.Nanosecond)
	expiring, _ := f.key(p, &later)

	for name, header := range map[string]string{
		"canonical":      "Bearer " + key,
		"lower case":     "bearer " + key,
		"upper case":     "BEARER " + key,
		"several spaces": "Bearer   " + key,
		"not yet due":    "Bearer " + expiring,
	} {
		t.Run(name, func(t *testing.T) {
			f.seen = domain.Principal{}
			f.wantOK(f.whoami(header), "alice")
			if f.seen.ID != p.ID || f.seen.Name != p.Name {
				t.Errorf("principal = %+v, want %+v", f.seen, p)
			}
		})
	}
}

func TestRejected(t *testing.T) {
	t.Parallel()
	f := newAuthFixture(t, nil)
	p := f.principal("alice")
	key, k := f.key(p, nil)
	secret := key[strings.LastIndex(key, "_")+1:]

	revoked, revokedKey := f.key(p, nil)
	f.revoke(revokedKey)
	now := f.clock.Now()
	expired, expiredKey := f.key(p, &now)
	off := f.principal("off")
	disabled, disabledKey := f.key(off, nil)
	if err := f.store.SetPrincipalDisabled(t.Context(), off.ID, &now); err != nil {
		t.Fatal(err)
	}
	unknown, unknownPrefix, _, err := apikey.Generate(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	other := "b"
	if strings.HasPrefix(secret, other) {
		other = "c"
	}
	wrong := "ralph_" + k.Prefix + "_" + other + secret[1:]

	for _, tt := range []struct {
		name    string
		headers []string
		reason  string
		prefix  string
	}{
		{"missing header", nil, "no Authorization header", ""},
		{"empty header", []string{""}, "not the Bearer scheme", ""},
		{"other scheme", []string{"Basic " + key}, "not the Bearer scheme", ""},
		{"key without a scheme", []string{key}, "not the Bearer scheme", ""},
		{"two headers", []string{"Bearer " + key, "Bearer " + key}, "several Authorization headers", ""},
		{"scheme without a key", []string{"Bearer"}, "malformed key", ""},
		{"malformed key", []string{"Bearer " + key + "x"}, "malformed key", ""},
		{"two keys", []string{"Bearer " + key + " " + key}, "malformed key", ""},
		{"unknown prefix", []string{"Bearer " + unknown}, "unknown key", unknownPrefix},
		{"wrong secret", []string{"Bearer " + wrong}, "wrong secret", k.Prefix},
		{"revoked key", []string{"Bearer " + revoked}, "key revoked", revokedKey.Prefix},
		{"expired key", []string{"Bearer " + expired}, "key expired", expiredKey.Prefix},
		{"disabled principal", []string{"Bearer " + disabled}, "principal disabled", disabledKey.Prefix},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f.log.Reset()
			f.seen = domain.Principal{}
			w := f.whoami(tt.headers...)
			wantUnauthenticated(t, w)
			if f.seen.ID != 0 {
				t.Error("the handler ran")
			}
			lines := logLines(t, f.log, "request unauthenticated")
			if len(lines) != 1 || lines[0]["reason"] != tt.reason ||
				lines[0]["request_id"] != w.Header().Get(requestIDHeader) {
				t.Fatalf("logged %v, want reason %q", lines, tt.reason)
			}
			if got, _ := lines[0]["key_prefix"].(string); got != tt.prefix {
				t.Errorf("key_prefix = %q, want %q", got, tt.prefix)
			}
			// wrong shares all but the first character of the secret.
			for _, s := range []string{key, secret[1:], revoked, expired, disabled, unknown} {
				if strings.Contains(f.log.String(), s) {
					t.Errorf("the log holds a key or secret: %s", f.log)
				}
			}
		})
	}

	for _, k := range []domain.APIKey{k, revokedKey, expiredKey, disabledKey} {
		if got := f.lastUse(k); got != nil {
			t.Errorf("a rejected request recorded a use of %s at %v", k.Prefix, got)
		}
	}
}

func TestEveryRouteButHealthNeedsAKey(t *testing.T) {
	t.Parallel()
	f := newAuthFixture(t, nil)
	key, _ := f.key(f.principal("alice"), nil)

	for _, tt := range []struct{ method, target string }{
		{http.MethodGet, "/nope"},
		{http.MethodGet, "/v1/health/"},
		{http.MethodPost, "/v1/health"},
		{http.MethodPost, "/test/whoami"},
		{http.MethodOptions, "*"},
	} {
		wantUnauthenticated(t, f.request(tt.method, tt.target))
	}
	wantError(t, f.request(http.MethodGet, "/nope", "Bearer "+key), http.StatusNotFound, codeNotFound)
	wantError(t, f.request(http.MethodPost, "/test/whoami", "Bearer "+key),
		http.StatusMethodNotAllowed, codeMethodNotAllowed)

	for _, authorization := range [][]string{nil, {"Bearer nonsense"}} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			if w := f.request(method, "/v1/health", authorization...); w.Code != http.StatusOK {
				t.Errorf("%s health with %v: %d %s", method, authorization, w.Code, w.Body)
			}
		}
	}
}

func TestChangesApplyToTheNextRequest(t *testing.T) {
	t.Parallel()
	f := newAuthFixture(t, nil)
	p := f.principal("alice")
	key, k := f.key(p, nil)
	expiresAt := f.clock.Now().Add(time.Hour)
	expiring, _ := f.key(p, &expiresAt)

	f.wantOK(f.whoami("Bearer "+key), "alice")
	f.revoke(k)
	wantUnauthenticated(t, f.whoami("Bearer "+key))

	f.wantOK(f.whoami("Bearer "+expiring), "alice")
	now := f.clock.Now()
	if err := f.store.SetPrincipalDisabled(t.Context(), p.ID, &now); err != nil {
		t.Fatal(err)
	}
	wantUnauthenticated(t, f.whoami("Bearer "+expiring))
	if err := f.store.SetPrincipalDisabled(t.Context(), p.ID, nil); err != nil {
		t.Fatal(err)
	}
	f.wantOK(f.whoami("Bearer "+expiring), "alice")
	f.clock.advance(time.Hour)
	wantUnauthenticated(t, f.whoami("Bearer "+expiring))
}

func TestLastUse(t *testing.T) {
	t.Parallel()
	f := newAuthFixture(t, nil)
	p := f.principal("alice")
	key, k := f.key(p, nil)
	_, unused := f.key(p, nil)
	use := func(want time.Time) {
		t.Helper()
		f.wantOK(f.whoami("Bearer "+key), "alice")
		if got := f.lastUse(k); got == nil || !got.Equal(want) {
			t.Errorf("last use = %v, want %v", got, want)
		}
	}

	first := f.clock.Now()
	use(first)
	f.clock.advance(time.Minute - time.Nanosecond)
	use(first)
	f.clock.advance(time.Nanosecond)
	use(first.Add(time.Minute))
	if got := f.lastUse(unused); got != nil {
		t.Errorf("unused key has a last use of %v", got)
	}
}

// faultyIdentity fails the calls it has an error for and counts the recorded uses.
type faultyIdentity struct {
	store.IdentityStore
	getKey, getPrincipal, touch error

	mu      sync.Mutex
	touches int
}

func (s *faultyIdentity) GetAPIKeyByPrefix(ctx context.Context, prefix string) (domain.APIKey, error) {
	if s.getKey != nil {
		return domain.APIKey{}, s.getKey
	}
	return s.IdentityStore.GetAPIKeyByPrefix(ctx, prefix)
}

func (s *faultyIdentity) GetPrincipal(ctx context.Context, id int64) (domain.Principal, error) {
	if s.getPrincipal != nil {
		return domain.Principal{}, s.getPrincipal
	}
	return s.IdentityStore.GetPrincipal(ctx, id)
}

func (s *faultyIdentity) TouchAPIKey(ctx context.Context, id int64, at time.Time) error {
	s.mu.Lock()
	s.touches++
	s.mu.Unlock()
	if s.touch != nil {
		return s.touch
	}
	return s.IdentityStore.TouchAPIKey(ctx, id, at)
}

func newFaultyFixture(t *testing.T, faults *faultyIdentity) *authFixture {
	t.Helper()
	return newAuthFixture(t, func(st store.IdentityStore) store.IdentityStore {
		faults.IdentityStore = st
		return faults
	})
}

func TestStoreFailureWhileAuthenticating(t *testing.T) {
	t.Parallel()
	broken := errors.New("disk gone")
	for name, tt := range map[string]struct {
		faults *faultyIdentity
		status int
		code   string
	}{
		"key lookup":       {&faultyIdentity{getKey: broken}, 500, codeInternal},
		"principal lookup": {&faultyIdentity{getPrincipal: broken}, 500, codeInternal},
		"busy key lookup":  {&faultyIdentity{getKey: store.ErrBusy}, 503, codeBusy},
		"busy principal":   {&faultyIdentity{getPrincipal: store.ErrBusy}, 503, codeBusy},
		"principal gone":   {&faultyIdentity{getPrincipal: store.ErrNotFound}, 500, codeInternal},
		"invalid row":      {&faultyIdentity{getKey: domain.ErrInvalid}, 500, codeInternal},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFaultyFixture(t, tt.faults)
			key, _ := f.key(f.principal("alice"), nil)
			w := f.whoami("Bearer " + key)
			wantError(t, w, tt.status, tt.code)
			if got := w.Header().Get("WWW-Authenticate"); got != "" {
				t.Errorf("WWW-Authenticate = %q", got)
			}
			if f.seen.ID != 0 || tt.faults.touches != 0 {
				t.Errorf("handler principal %d, touches %d", f.seen.ID, tt.faults.touches)
			}
			if strings.Contains(f.log.String(), key) {
				t.Errorf("the log holds the key: %s", f.log)
			}
		})
	}
}

func TestNoIdentityStore(t *testing.T) {
	t.Parallel()
	var log bytes.Buffer
	opts := testOptions(&log)
	opts.Identity = nil
	w := serve(t, New(opts), http.MethodGet, "/nope", "", "")
	wantError(t, w, http.StatusInternalServerError, codeInternal)
}

func TestFailureToRecordUse(t *testing.T) {
	t.Parallel()
	faults := &faultyIdentity{touch: errors.New("read-only disk")}
	f := newFaultyFixture(t, faults)
	key, k := f.key(f.principal("alice"), nil)

	f.wantOK(f.whoami("Bearer "+key), "alice")
	lines := logLines(t, f.log, "recording the last use of a key failed")
	if len(lines) != 1 || lines[0]["error"] != "read-only disk" || lines[0]["key_prefix"] != k.Prefix {
		t.Errorf("logged %v", lines)
	}
	if strings.Contains(f.log.String(), key) {
		t.Errorf("the log holds the key: %s", f.log)
	}
}

func TestConcurrentRequestsRecordOneUse(t *testing.T) {
	t.Parallel()
	faults := &faultyIdentity{}
	st := newFaultyFixture(t, faults)
	key, _ := st.key(st.principal("alice"), nil)

	// The fixture's route keeps the last principal, so these use an unknown route.
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if w := st.request(http.MethodGet, "/nope", "Bearer "+key); w.Code != http.StatusNotFound {
				t.Errorf("got %d %s", w.Code, w.Body)
			}
		})
	}
	wg.Wait()
	if faults.touches != 1 {
		t.Errorf("recorded %d uses, want 1", faults.touches)
	}
}
