package api

import (
	"net/http"
	"slices"
	"testing"

	"github.com/bengearig/ralph/internal/identity"
	"github.com/bengearig/ralph/internal/store"
)

func grantNames(grants []identity.Grant) []string {
	out := make([]string, len(grants))
	for i, g := range grants {
		out[i] = g.Principal + " " + g.Project + " " + g.Role
	}
	return out
}

func TestSetListAndRemoveGrants(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	f.project("beta")
	f.addPrincipal("alice", false)
	f.addPrincipal("bob", false)
	key := f.addKey("alice")
	set := func(principal, project, role string) identity.Grant {
		t.Helper()
		return decoded[identity.Grant](t,
			f.do(http.MethodPut, "/v1/grants/"+principal+"/"+project, `{"role":"`+role+`"}`), http.StatusOK)
	}

	first := set("alice", "alpha", "read")
	want := identity.Grant{Principal: "alice", Project: "alpha", Role: "read", CreatedAt: first.CreatedAt, CreatedBy: "root"}
	if first != want || first.CreatedAt == "" {
		t.Errorf("set %+v, want %+v", first, want)
	}
	wantError(t, f.send(key.Secret, http.MethodGet, "/v1/projects/beta", ""), http.StatusNotFound, codeNotFound)
	f.clock.advance(3600e9)
	for range 2 {
		changed := set("alice", "alpha", "write")
		want.Role = "write"
		if changed != want {
			t.Errorf("changed %+v, want %+v", changed, want)
		}
	}
	set("bob", "alpha", "read")
	set("alice", "beta", "read")

	for query, want := range map[string][]string{
		"":                              {"alice alpha write", "alice beta read", "bob alpha read"},
		"?principal=alice":              {"alice alpha write", "alice beta read"},
		"?project=alpha":                {"alice alpha write", "bob alpha read"},
		"?principal=bob&project=alpha":  {"bob alpha read"},
		"?principal=root":               {},
		"?project=beta&principal=alice": {"alice beta read"},
	} {
		if got := grantNames(list[identity.Grant](f, "/v1/grants"+query).Items); !slices.Equal(got, want) {
			t.Errorf("grants%s = %v, want %v", query, got, want)
		}
	}

	w := f.do(http.MethodDelete, "/v1/grants/alice/beta", "")
	if w.Code != http.StatusNoContent || w.Body.Len() != 0 {
		t.Errorf("remove: %d %s", w.Code, w.Body)
	}
	wantError(t, f.send(key.Secret, http.MethodGet, "/v1/projects/beta", ""), http.StatusNotFound, codeNotFound)
	detail := wantError(t, f.do(http.MethodDelete, "/v1/grants/alice/beta", ""), http.StatusNotFound, codeNotFound)
	if want := "the principal has no grant on the project: not found"; detail.Message != want {
		t.Errorf("message = %q, want %q", detail.Message, want)
	}
	if w := f.send(key.Secret, http.MethodGet, "/v1/projects/alpha", ""); w.Code != http.StatusOK {
		t.Errorf("the remaining grant: %d %s", w.Code, w.Body)
	}
}

func TestGrantValidationAndMissingTargets(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	f.addPrincipal("alice", false)

	for name, tt := range map[string]struct{ method, target, body string }{
		"no body":            {http.MethodPut, "/v1/grants/alice/alpha", ""},
		"no role":            {http.MethodPut, "/v1/grants/alice/alpha", `{}`},
		"unknown role":       {http.MethodPut, "/v1/grants/alice/alpha", `{"role":"admin"}`},
		"unknown field":      {http.MethodPut, "/v1/grants/alice/alpha", `{"role":"read","project":"b"}`},
		"remove with a body": {http.MethodDelete, "/v1/grants/alice/alpha", `{}`},
		"empty principal":    {http.MethodGet, "/v1/grants?principal=", ""},
		"empty project":      {http.MethodGet, "/v1/grants?project=", ""},
		"unknown filter":     {http.MethodGet, "/v1/grants?role=read", ""},
		"repeated filter":    {http.MethodGet, "/v1/grants?project=alpha&project=alpha", ""},
	} {
		t.Run(name, func(t *testing.T) {
			wantError(t, f.do(tt.method, tt.target, tt.body), http.StatusBadRequest, codeInvalid)
		})
	}
	for name, tt := range map[string]struct{ method, target, body string }{
		"set for no principal":    {http.MethodPut, "/v1/grants/nobody/alpha", `{"role":"read"}`},
		"set on no project":       {http.MethodPut, "/v1/grants/alice/nothing", `{"role":"read"}`},
		"remove for no principal": {http.MethodDelete, "/v1/grants/nobody/alpha", ""},
		"remove on no project":    {http.MethodDelete, "/v1/grants/alice/nothing", ""},
		"remove of no grant":      {http.MethodDelete, "/v1/grants/alice/alpha", ""},
		"list of no principal":    {http.MethodGet, "/v1/grants?principal=nobody", ""},
		"list of no project":      {http.MethodGet, "/v1/grants?project=nothing", ""},
	} {
		t.Run(name, func(t *testing.T) {
			wantError(t, f.do(tt.method, tt.target, tt.body), http.StatusNotFound, codeNotFound)
		})
	}
	grants, err := f.store.ListGrants(t.Context(), store.GrantFilter{})
	if err != nil || len(grants) != 0 {
		t.Errorf("grants = %v, %v", grants, err)
	}
}
