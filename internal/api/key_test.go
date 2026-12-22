package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/apikey"
	"github.com/bengearig/ralph/internal/identity"
)

func prefixes(keys []identity.Key) []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = k.Prefix
	}
	return out
}

func TestCreateAndListKeys(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	f.addPrincipal("alice", false)

	w := f.do(http.MethodPost, "/v1/principals/alice/keys", `{"name":"ci","expires":"90d"}`)
	first := decoded[identity.NewKey](t, w, http.StatusCreated)
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	want := identity.Key{
		Prefix: first.Prefix, Name: "ci", Principal: "alice", State: identity.KeyActive,
		CreatedAt: first.CreatedAt, CreatedBy: "root",
		ExpiresAt: f.clock.Now().Add(90 * 24 * time.Hour).Format(time.RFC3339),
	}
	if first.Key != want || first.CreatedAt == "" {
		t.Errorf("created %+v, want %+v", first.Key, want)
	}
	if prefix, err := apikey.Parse(first.Secret); err != nil || prefix != first.Prefix {
		t.Errorf("the key has prefix %q, %v", prefix, err)
	}
	f.wantOK(f.whoami("Bearer "+first.Secret), "alice")

	// A key name need not be unique.
	second := f.addKey("alice")
	if second.Name != first.Name || second.Prefix == first.Prefix || second.ExpiresAt != "" {
		t.Errorf("second key %+v", second.Key)
	}

	alice := list[identity.Key](f, "/v1/principals/alice/keys")
	if got, want := prefixes(alice.Items), []string{first.Prefix, second.Prefix}; !slices.Equal(got, want) {
		t.Errorf("alice's keys = %v, want %v", got, want)
	}
	if alice.Items[0].LastUsedAt == "" {
		t.Error("no last use of the used key")
	}
	all := list[identity.Key](f, "/v1/keys")
	if got, want := prefixes(all.Items), []string{f.rootKey.Prefix, first.Prefix, second.Prefix}; !slices.Equal(got, want) {
		t.Errorf("keys = %v, want %v", got, want)
	}
	if all.Items[0].CreatedBy != "" {
		t.Errorf("a key made without a caller has the author %q", all.Items[0].CreatedBy)
	}
	f.addPrincipal("bare", false)
	if w := f.do(http.MethodGet, "/v1/principals/bare/keys", ""); w.Body.String() != `{"items":[]}` {
		t.Errorf("no keys: %d %s", w.Code, w.Body)
	}
}

func TestKeyValidation(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	f.addPrincipal("alice", false)

	for name, body := range map[string]string{
		"no body":        "",
		"no name":        `{}`,
		"blank name":     `{"name":"  "}`,
		"bad expiry":     `{"name":"k","expires":"soon"}`,
		"past expiry":    `{"name":"k","expires":"-1h"}`,
		"unknown field":  `{"name":"k","principal":"root"}`,
		"expiry integer": `{"name":"k","expires":90}`,
	} {
		t.Run(name, func(t *testing.T) {
			w := f.do(http.MethodPost, "/v1/principals/alice/keys", body)
			wantError(t, w, http.StatusBadRequest, codeInvalid)
		})
	}
	wantError(t, f.do(http.MethodPost, "/v1/principals/alice/keys/", `{"name":"k"}`), http.StatusNotFound, codeNotFound)
	wantError(t, f.do(http.MethodPost, "/v1/keys/"+f.rootKey.Prefix+"/revoke", `{}`), http.StatusBadRequest, codeInvalid)
	wantError(t, f.do(http.MethodPost, "/v1/principals/nobody/keys", `{"name":"k"}`), http.StatusNotFound, codeNotFound)
	wantError(t, f.do(http.MethodGet, "/v1/principals/nobody/keys", ""), http.StatusNotFound, codeNotFound)
	wantError(t, f.do(http.MethodPost, "/v1/keys/aaaaaaaa/revoke", ""), http.StatusNotFound, codeNotFound)
	if got := list[identity.Key](f, "/v1/keys"); len(got.Items) != 1 {
		t.Errorf("keys = %+v", got.Items)
	}
}

func TestRevokeKey(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	f.addPrincipal("alice", false)
	key := f.addKey("alice")
	f.wantOK(f.whoami("Bearer "+key.Secret), "alice")

	target := "/v1/keys/" + key.Prefix + "/revoke"
	revoked := decoded[identity.Key](t, f.do(http.MethodPost, target, ""), http.StatusOK)
	if revoked.State != identity.KeyRevoked || revoked.RevokedBy != "root" || revoked.RevokedAt == "" {
		t.Errorf("revoked %+v", revoked)
	}
	wantUnauthenticated(t, f.whoami("Bearer "+key.Secret))

	// Another admin repeating it changes neither the time nor the author.
	f.addPrincipal("ops", true)
	ops := f.addKey("ops")
	f.clock.advance(time.Hour)
	again := decoded[identity.Key](t, f.send(ops.Secret, http.MethodPost, target, ""), http.StatusOK)
	if again != revoked {
		t.Errorf("revoked again: %+v, want %+v", again, revoked)
	}
}

func TestTheCallerIsTheAuthor(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	f.addPrincipal("ops", true)
	f.addPrincipal("alice", false)
	ops := f.addKey("ops")

	key := decoded[identity.NewKey](t,
		f.send(ops.Secret, http.MethodPost, "/v1/principals/alice/keys", `{"name":"k"}`), http.StatusCreated)
	grant := decoded[identity.Grant](t,
		f.send(ops.Secret, http.MethodPut, "/v1/grants/alice/alpha", `{"role":"read"}`), http.StatusOK)
	revoked := decoded[identity.Key](t,
		f.send(ops.Secret, http.MethodPost, "/v1/keys/"+key.Prefix+"/revoke", ""), http.StatusOK)
	if ops.CreatedBy != "root" || key.CreatedBy != "ops" || grant.CreatedBy != "ops" || revoked.RevokedBy != "ops" {
		t.Errorf("authors: %q %q %q %q", ops.CreatedBy, key.CreatedBy, grant.CreatedBy, revoked.RevokedBy)
	}
}

func TestChangesAreLoggedWithCallerAndTarget(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	type step struct {
		msg    string
		target map[string]any
		change func() (requestID string)
	}
	var key identity.NewKey
	var steps []step
	add := func(msg string, target map[string]any, change func() string) {
		steps = append(steps, step{msg, target, change})
	}
	request := func(method, target, body string, status int) func() string {
		return func() string {
			t.Helper()
			w := f.do(method, target, body)
			if w.Code != status {
				t.Fatalf("%s %s = %d %s", method, target, w.Code, w.Body)
			}
			if w.Header().Get("Cache-Control") == "no-store" {
				key = decoded[identity.NewKey](t, w, status)
			}
			return w.Header().Get(requestIDHeader)
		}
	}
	alice := map[string]any{"principal": "alice"}
	add("principal created", alice, request(http.MethodPost, "/v1/principals", `{"name":"alice"}`, 201))
	add("principal admin right changed", alice, request(http.MethodPatch, "/v1/principals/alice", `{"admin":true}`, 200))
	add("principal disabled", alice, request(http.MethodPost, "/v1/principals/alice/disable", "", 200))
	add("principal enabled", alice, request(http.MethodPost, "/v1/principals/alice/enable", "", 200))
	add("API key created", alice, request(http.MethodPost, "/v1/principals/alice/keys", `{"name":"k"}`, 201))
	add("API key revoked", alice, func() string {
		return request(http.MethodPost, "/v1/keys/"+key.Prefix+"/revoke", "", 200)()
	})
	granted := map[string]any{"principal": "alice", "project": "alpha"}
	add("grant set", granted, request(http.MethodPut, "/v1/grants/alice/alpha", `{"role":"write"}`, 200))
	add("grant removed", granted, request(http.MethodDelete, "/v1/grants/alice/alpha", "", 204))

	for _, step := range steps {
		f.log.Reset()
		id := step.change()
		lines := logLines(t, f.log, step.msg)
		if len(lines) != 1 || lines[0]["by"] != "root" || lines[0]["request_id"] != id {
			t.Errorf("%s: logged %v", step.msg, lines)
			continue
		}
		for name, value := range step.target {
			if lines[0][name] != value {
				t.Errorf("%s: %s = %v, want %v", step.msg, name, lines[0][name], value)
			}
		}
		if strings.HasPrefix(step.msg, "API key") && lines[0]["key_prefix"] != key.Prefix {
			t.Errorf("%s: key_prefix = %v", step.msg, lines[0]["key_prefix"])
		}
	}
}

func TestOnlyTheCreatedKeyIsEverSent(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	f.addPrincipal("alice", true)
	key := f.addKey("alice")
	stored, err := f.store.GetAPIKeyByPrefix(t.Context(), key.Prefix)
	if err != nil {
		t.Fatal(err)
	}
	secrets := []string{
		key.Secret[strings.LastIndex(key.Secret, "_")+1:], stored.Hash,
		f.rootSecret[strings.LastIndex(f.rootSecret, "_")+1:], f.rootKey.Hash,
	}
	check := func(what, text string) {
		t.Helper()
		for _, s := range secrets {
			if strings.Contains(strings.ToLower(text), s) {
				t.Errorf("%s holds a key or hash: %s", what, text)
			}
		}
	}

	f.wantOK(f.whoami("Bearer "+key.Secret), "alice")
	for _, tt := range []struct {
		method, target, body string
		status               int
	}{
		{http.MethodGet, "/v1/principals", "", 200},
		{http.MethodGet, "/v1/principals/alice", "", 200},
		{http.MethodGet, "/v1/principals/alice/keys", "", 200},
		{http.MethodGet, "/v1/keys", "", 200},
		{http.MethodPut, "/v1/grants/alice/alpha", `{"role":"read"}`, 200},
		{http.MethodGet, "/v1/grants", "", 200},
		// The whole key given by mistake where something else goes.
		{http.MethodPost, "/v1/keys/" + key.Secret + "/revoke", "", 404},
		{http.MethodPost, "/v1/keys/" + strings.ToUpper(key.Secret) + "/revoke", "", 404},
		{http.MethodGet, "/v1/principals/" + key.Secret, "", 404},
		{http.MethodPost, "/v1/principals/" + key.Secret + "/keys", `{"name":"k"}`, 404},
		{http.MethodPut, "/v1/grants/alice/" + key.Secret, `{"role":"read"}`, 404},
		{http.MethodGet, "/v1/grants?principal=" + key.Secret, "", 404},
		{http.MethodPost, "/v1/principals", `{"name":"` + key.Secret + `"}`, 400},
		{http.MethodPost, "/v1/principals/alice/keys", `{"name":"k","expires":"` + key.Secret + `"}`, 400},
		{http.MethodPut, "/v1/grants/alice/alpha", `{"role":"` + key.Secret + `"}`, 400},
		{http.MethodPost, "/v1/keys/" + key.Prefix + "/revoke", "", 200},
	} {
		w := f.do(tt.method, tt.target, tt.body)
		if w.Code != tt.status {
			t.Errorf("%s %s = %d %s, want %d", tt.method, tt.target, w.Code, w.Body, tt.status)
		}
		header, err := json.Marshal(w.Header())
		if err != nil {
			t.Fatal(err)
		}
		check(tt.method+" "+tt.target+" response", w.Body.String()+string(header))
	}
	check("the log", f.log.String())
}
