package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/identity"
	"github.com/bengearig/ralph/internal/store"
)

// identityFixture is the API with a usable administrator, root, and the project
// alpha.
type identityFixture struct {
	*accessFixture
	root       domain.Principal
	rootKey    domain.APIKey
	rootSecret string
	alpha      domain.Project
}

func newIdentityFixture(t *testing.T, wrap func(store.IdentityStore) store.IdentityStore) *identityFixture {
	t.Helper()
	f := &identityFixture{accessFixture: &accessFixture{authFixture: newAuthFixture(t, wrap)}}
	f.server.administration = f.store
	f.server.services = appservice.NewFactory(f.store, defaultConfig(t), nil)
	f.server.maxBodyBytes = 1 << 16
	f.root = domain.Principal{Name: "root", Kind: domain.PrincipalAPIKey, Admin: true}
	if err := f.store.CreatePrincipal(t.Context(), &f.root); err != nil {
		t.Fatal(err)
	}
	f.rootSecret, f.rootKey = f.key(f.root, nil)
	f.alpha = f.project("alpha")
	return f
}

// send makes a request with the key. header holds pairs of a name and a value.
func (f *identityFixture) send(secret, method, target, body string, header ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequestWithContext(f.t.Context(), method, target, reader)
	req.Header.Set("Authorization", "Bearer "+secret)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i < len(header); i += 2 {
		req.Header.Add(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, req)
	return w
}

// do sends a request as root.
func (f *identityFixture) do(method, target, body string, header ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.send(f.rootSecret, method, target, body, header...)
}

// decoded checks the status and returns the body, refusing unknown fields.
func decoded[T any](t *testing.T, w *httptest.ResponseRecorder, status int) T {
	t.Helper()
	if w.Code != status {
		t.Fatalf("got %d %s, want %d", w.Code, w.Body, status)
	}
	if got := w.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q", got)
	}
	var v T
	dec := json.NewDecoder(strings.NewReader(w.Body.String()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("body %q: %v", w.Body, err)
	}
	return v
}

func (f *identityFixture) addPrincipal(name string, admin bool) identity.Principal {
	f.t.Helper()
	body, err := json.Marshal(map[string]any{"name": name, "admin": admin})
	if err != nil {
		f.t.Fatal(err)
	}
	return decoded[identity.Principal](f.t, f.do(http.MethodPost, "/v1/principals", string(body)), http.StatusCreated)
}

func (f *identityFixture) addKey(principal string) identity.NewKey {
	f.t.Helper()
	return decoded[identity.NewKey](f.t,
		f.do(http.MethodPost, "/v1/principals/"+principal+"/keys", `{"name":"ci"}`), http.StatusCreated)
}

func (f *identityFixture) getPrincipal(name string) identity.Principal {
	f.t.Helper()
	return decoded[identity.Principal](f.t, f.do(http.MethodGet, "/v1/principals/"+name, ""), http.StatusOK)
}

func list[T any](f *identityFixture, target string) page[T] {
	f.t.Helper()
	return decoded[page[T]](f.t, f.do(http.MethodGet, target, ""), http.StatusOK)
}
