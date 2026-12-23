package api

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/identity"
)

// wantTag checks that w sends the tag that a GET of the principal does.
func (f *identityFixture) wantTag(w *httptest.ResponseRecorder, name string) string {
	f.t.Helper()
	read := f.do(http.MethodGet, "/v1/principals/"+name, "")
	tag := w.Header().Get("ETag")
	if tag == "" || tag != read.Header().Get("ETag") || tag != entityTag(read.Body.Bytes()) {
		f.t.Errorf("ETag = %q, a GET sends %q for %s", tag, read.Header().Get("ETag"), read.Body)
	}
	if w.Body.String() != read.Body.String() {
		f.t.Errorf("body = %s, a GET sends %s", w.Body, read.Body)
	}
	return tag
}

func TestCreateGetAndListPrincipals(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)

	w := f.do(http.MethodPost, "/v1/principals", `{"name":"alice"}`)
	alice := decoded[identity.Principal](t, w, http.StatusCreated)
	if alice.Name != "alice" || alice.Kind != "api_key" || alice.Admin || alice.CreatedAt == "" || alice.DisabledAt != "" {
		t.Errorf("created %+v", alice)
	}
	f.wantTag(w, "alice")
	if ops := f.addPrincipal("ops", true); !ops.Admin {
		t.Errorf("created %+v, want an admin", ops)
	}
	if got := f.getPrincipal("alice"); got != alice {
		t.Errorf("got %+v, want %+v", got, alice)
	}

	all := list[identity.Principal](f, "/v1/principals")
	var names []string
	for _, p := range all.Items {
		names = append(names, p.Name)
	}
	if want := []string{"root", "alice", "ops"}; !slices.Equal(names, want) || all.NextCursor != "" {
		t.Errorf("listed %v, cursor %q; want %v", names, all.NextCursor, want)
	}

	detail := wantError(t, f.do(http.MethodPost, "/v1/principals", `{"name":"alice","admin":true}`),
		http.StatusConflict, codeConflict)
	if want := "a principal with that name already exists: conflict"; detail.Message != want {
		t.Errorf("message = %q, want %q", detail.Message, want)
	}
	if f.getPrincipal("alice").Admin {
		t.Error("the refused create changed the principal")
	}
	wantError(t, f.do(http.MethodGet, "/v1/principals/nobody", ""), http.StatusNotFound, codeNotFound)
}

func TestPrincipalValidation(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	f.addPrincipal("alice", false)

	for name, tt := range map[string]struct{ method, target, body string }{
		"no body":             {http.MethodPost, "/v1/principals", ""},
		"no name":             {http.MethodPost, "/v1/principals", `{}`},
		"null name":           {http.MethodPost, "/v1/principals", `{"name":null}`},
		"bad name":            {http.MethodPost, "/v1/principals", `{"name":"No Spaces"}`},
		"unknown field":       {http.MethodPost, "/v1/principals", `{"name":"bob","kind":"x"}`},
		"admin not a boolean": {http.MethodPost, "/v1/principals", `{"name":"bob","admin":"yes"}`},
		"patch without body":  {http.MethodPatch, "/v1/principals/alice", ""},
		"patch of the name":   {http.MethodPatch, "/v1/principals/alice", `{"name":"bob"}`},
		"patch of wrong type": {http.MethodPatch, "/v1/principals/alice", `{"admin":1}`},
		"unknown parameter":   {http.MethodGet, "/v1/principals/alice?limit=1", ""},
		"disable with body":   {http.MethodPost, "/v1/principals/alice/disable", `{}`},
		"enable with body":    {http.MethodPost, "/v1/principals/alice/enable", `{}`},
	} {
		t.Run(name, func(t *testing.T) {
			wantError(t, f.do(tt.method, tt.target, tt.body), http.StatusBadRequest, codeInvalid)
		})
	}
	if got := list[identity.Principal](f, "/v1/principals"); len(got.Items) != 2 {
		t.Errorf("principals = %+v", got.Items)
	}
	if p := f.getPrincipal("alice"); p.Admin || p.DisabledAt != "" {
		t.Errorf("alice = %+v", p)
	}
}

func TestSetAdminDisableAndEnable(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	f.addPrincipal("alice", false)
	key := f.addKey("alice")

	for _, tt := range []struct {
		body  string
		admin bool
	}{
		{`{"admin":true}`, true}, {`{}`, true}, {`{"admin":null}`, true},
		{`{"admin":false}`, false}, {`{"admin":false}`, false},
	} {
		w := f.do(http.MethodPatch, "/v1/principals/alice", tt.body)
		if p := decoded[identity.Principal](t, w, http.StatusOK); p.Admin != tt.admin {
			t.Errorf("PATCH %s: %+v", tt.body, p)
		}
		f.wantTag(w, "alice")
	}

	w := f.do(http.MethodPost, "/v1/principals/alice/disable", "")
	off := decoded[identity.Principal](t, w, http.StatusOK)
	if off.DisabledAt == "" || w.Header().Get("ETag") != "" {
		t.Errorf("disabled %+v, ETag %q", off, w.Header().Get("ETag"))
	}
	wantUnauthenticated(t, f.whoami("Bearer "+key.Secret))
	f.clock.advance(3600e9)
	again := decoded[identity.Principal](t, f.do(http.MethodPost, "/v1/principals/alice/disable", ""), http.StatusOK)
	if again != off {
		t.Errorf("disabled again: %+v, want %+v", again, off)
	}
	for range 2 {
		on := decoded[identity.Principal](t, f.do(http.MethodPost, "/v1/principals/alice/enable", ""), http.StatusOK)
		if on.DisabledAt != "" {
			t.Errorf("enabled %+v", on)
		}
	}
	f.wantOK(f.whoami("Bearer "+key.Secret), "alice")

	for _, tt := range []struct{ method, target, body string }{
		{http.MethodPatch, "/v1/principals/nobody", `{"admin":true}`},
		{http.MethodPatch, "/v1/principals/nobody", `{}`},
		{http.MethodPost, "/v1/principals/nobody/disable", ""},
		{http.MethodPost, "/v1/principals/nobody/enable", ""},
	} {
		wantError(t, f.do(tt.method, tt.target, tt.body), http.StatusNotFound, codeNotFound)
	}
}

func TestPrincipalIfMatch(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	f.addPrincipal("alice", false)
	patch := func(admin, ifMatch string) *httptest.ResponseRecorder {
		t.Helper()
		return f.do(http.MethodPatch, "/v1/principals/alice", `{"admin":`+admin+`}`, "If-Match", ifMatch)
	}
	first := f.do(http.MethodGet, "/v1/principals/alice", "").Header().Get("ETag")

	decoded[identity.Principal](t, patch("true", first), http.StatusOK)
	for name, stale := range map[string]string{
		"old": first, "weak": "W/" + f.wantTag(f.do(http.MethodGet, "/v1/principals/alice", ""), "alice"),
		"empty": "", "unquoted": "nonsense",
	} {
		t.Run(name, func(t *testing.T) {
			wantError(t, patch("false", stale), http.StatusPreconditionFailed, codeVersionMismatch)
			if !f.getPrincipal("alice").Admin {
				t.Error("the refused update changed the principal")
			}
		})
	}
	current := f.do(http.MethodGet, "/v1/principals/alice", "").Header().Get("ETag")
	decoded[identity.Principal](t, patch("false", first+", "+current), http.StatusOK)
	decoded[identity.Principal](t, patch("true", "*"), http.StatusOK)
	wantError(t, f.do(http.MethodPatch, "/v1/principals/nobody", `{"admin":true}`, "If-Match", "*"),
		http.StatusNotFound, codeNotFound)

	for _, tt := range []struct{ method, target, body string }{
		{http.MethodGet, "/v1/principals/alice", ""},
		{http.MethodPost, "/v1/principals/alice/disable", ""},
		{http.MethodPost, "/v1/principals", `{"name":"bob"}`},
		{http.MethodGet, "/v1/keys", ""},
		{http.MethodPut, "/v1/grants/alice/alpha", `{"role":"read"}`},
	} {
		wantError(t, f.do(tt.method, tt.target, tt.body, "If-Match", "*"), http.StatusBadRequest, codeInvalid)
	}
}

func TestConcurrentUpdatesWithOneTag(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	f.addPrincipal("alice", false)
	tag := f.do(http.MethodGet, "/v1/principals/alice", "").Header().Get("ETag")

	codes := make([]int, 8)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() {
			codes[i] = f.do(http.MethodPatch, "/v1/principals/alice", `{"admin":true}`, "If-Match", tag).Code
		})
	}
	wg.Wait()
	slices.Sort(codes)
	want := slices.Repeat([]int{http.StatusPreconditionFailed}, len(codes))
	want[0] = http.StatusOK
	if !slices.Equal(codes, want) {
		t.Errorf("statuses = %v, want %v", codes, want)
	}
}
