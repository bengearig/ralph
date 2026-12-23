package api

import (
	"net/http"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/identity"
)

func TestIdentityRoutesNeedAnAdmin(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	writer, asWriter := f.user("writer", false)
	f.grant(writer, f.alpha, domain.RoleWrite)
	f.log.Reset()
	before := func() string {
		t.Helper()
		var state string
		for _, target := range []string{"/v1/principals", "/v1/keys", "/v1/grants", "/v1/projects"} {
			w := f.do(http.MethodGet, target, "")
			if w.Code != http.StatusOK {
				t.Fatalf("%s: %d %s", target, w.Code, w.Body)
			}
			state += w.Body.String()
		}
		return state
	}
	// Records the first use of both keys, which the state shows.
	wantNotAdmin(t, f.request(http.MethodGet, "/v1/keys", asWriter))
	before()
	unchanged := before()

	routes := func(principal, prefix, project string) []struct{ method, target, body string } {
		return []struct{ method, target, body string }{
			{http.MethodGet, "/v1/principals", ""},
			{http.MethodPost, "/v1/principals", `{"name":"` + principal + `"}`},
			{http.MethodGet, "/v1/principals/" + principal, ""},
			{http.MethodPatch, "/v1/principals/" + principal, `{"admin":true}`},
			{http.MethodPost, "/v1/principals/" + principal + "/disable", ""},
			{http.MethodPost, "/v1/principals/" + principal + "/enable", ""},
			{http.MethodGet, "/v1/principals/" + principal + "/keys", ""},
			{http.MethodPost, "/v1/principals/" + principal + "/keys", `{"name":"k"}`},
			{http.MethodGet, "/v1/keys", ""},
			{http.MethodPost, "/v1/keys/" + prefix + "/revoke", ""},
			{http.MethodGet, "/v1/grants", ""},
			{http.MethodPut, "/v1/grants/" + principal + "/" + project, `{"role":"write"}`},
			{http.MethodDelete, "/v1/grants/" + principal + "/" + project, ""},
			{http.MethodGet, "/v1/projects", ""},
			{http.MethodPost, "/v1/projects", `{"name":"` + principal + `"}`},
			{http.MethodGet, "/v1/admin/projects/" + project, ""},
			{http.MethodPatch, "/v1/projects/" + project, `{"name":"renamed"}`},
			{http.MethodPost, "/v1/projects/" + project + "/repositories", `{"name":"app"}`},
			{http.MethodPatch, "/v1/projects/" + project + "/repositories/R-1", `{"name":"moved"}`},
			{http.MethodPost, "/v1/projects/" + project + "/repositories/R-1/primary", ""},
			{http.MethodDelete, "/v1/projects/" + project + "/repositories/R-1", ""},
		}
	}
	existing := routes("writer", f.rootKey.Prefix, "alpha")
	missing := routes("nobody", "aaaaaaaa", "nothing")
	secret := asWriter[len("Bearer "):]
	for i, r := range existing {
		t.Run(r.method+" "+r.target, func(t *testing.T) {
			for _, tt := range []struct{ method, target, body string }{r, missing[i]} {
				wantNotAdmin(t, f.send(secret, tt.method, tt.target, tt.body))
				wantUnauthenticated(t, f.send("", tt.method, tt.target, tt.body))
			}
		})
	}
	if got := before(); got != unchanged {
		t.Errorf("a refused request changed %s to %s", unchanged, got)
	}
}

func TestAdminRightIsNotAGrantOverTheAPI(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	f.addPrincipal("ops", true)
	ops := f.addKey("ops")
	wantError(t, f.send(ops.Secret, http.MethodGet, "/v1/projects/alpha", ""), http.StatusNotFound, codeNotFound)
	if w := f.send(ops.Secret, http.MethodGet, "/v1/principals", ""); w.Code != http.StatusOK {
		t.Errorf("an admin made over the API: %d %s", w.Code, w.Body)
	}
	decoded[identity.Principal](t, f.do(http.MethodPatch, "/v1/principals/ops", `{"admin":false}`), http.StatusOK)
	wantNotAdmin(t, f.send(ops.Secret, http.MethodGet, "/v1/principals", ""))
}
