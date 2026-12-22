package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
)

// adminFixture adds to the project routes an administration route that names a
// project, and a route needing both the admin right and a grant.
type adminFixture struct {
	*accessFixture
}

func newAdminFixture(t *testing.T) *adminFixture {
	t.Helper()
	f := &adminFixture{accessFixture: newAccessFixture(t, nil)}
	f.server.handleAdmin(http.MethodPost, "/test/projects/{slug}", queryParams{"one": single}, false,
		func(w http.ResponseWriter, r *http.Request) {
			f.ran++
			if _, _, ok := requestProject(r.Context()); ok {
				t.Error("an administration route has a project")
			}
			if _, ok := requestService(r.Context()); ok {
				t.Error("an administration route has a project's service")
			}
			w.WriteHeader(http.StatusNoContent)
		})
	f.server.handleProjectAdmin(http.MethodPost, "/hooks", queryParams{"one": single}, false,
		func(w http.ResponseWriter, r *http.Request) {
			f.ran++
			if _, role, ok := requestProject(r.Context()); !ok || role != domain.RoleWrite {
				t.Errorf("project role %q, %t; want write", role, ok)
			}
			if svc, ok := requestService(r.Context()); !ok || svc == nil {
				t.Error("no service in the context")
			}
			w.WriteHeader(http.StatusNoContent)
		})
	return f
}

func (f *adminFixture) administer(slug, authorization string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.request(http.MethodPost, "/v1/test/projects/"+slug, authorization)
}

func (f *adminFixture) hooks(slug, authorization string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.request(http.MethodPost, "/v1/projects/"+slug+"/hooks", authorization)
}

func (f *adminFixture) setAdmin(p domain.Principal, admin bool) {
	f.t.Helper()
	if err := f.store.SetPrincipalAdmin(f.t.Context(), p.ID, admin); err != nil {
		f.t.Fatal(err)
	}
}

// wantRan checks that the request reached its route.
func (f *adminFixture) wantRan(w *httptest.ResponseRecorder) {
	f.t.Helper()
	if w.Code != http.StatusNoContent {
		f.t.Errorf("got %d %s, want 204", w.Code, w.Body)
	}
}

func wantNotAdmin(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	detail := wantError(t, w, http.StatusForbidden, codeForbidden)
	if want := "a server administrator is needed: forbidden"; detail.Message != want {
		t.Errorf("message = %q, want %q", detail.Message, want)
	}
}

func TestAdminRoute(t *testing.T) {
	t.Parallel()
	f := newAdminFixture(t)
	alpha := f.project("alpha")
	_, asAdmin := f.user("root", true)
	writer, asWriter := f.user("writer", false)
	f.grant(writer, alpha, domain.RoleWrite)

	// The admin needs no grant, and the route decides what a missing target is.
	f.wantRan(f.administer("alpha", asAdmin))
	f.wantRan(f.administer("missing", asAdmin))

	ran := f.ran
	existing, missing := f.administer("alpha", asWriter), f.administer("missing", asWriter)
	wantNotAdmin(t, existing)
	wantNotAdmin(t, missing)
	if got, want := withoutRequestID(existing), withoutRequestID(missing); got != want {
		t.Errorf("existing target answers %s, missing target %s", got, want)
	}
	wantUnauthenticated(t, f.request(http.MethodPost, "/v1/test/projects/alpha"))
	wantUnauthenticated(t, f.request(http.MethodPost, "/v1/test/projects/missing"))
	if f.ran != ran {
		t.Error("the handler ran")
	}
}

func TestAdminRightChangesApplyToTheNextRequest(t *testing.T) {
	t.Parallel()
	f := newAdminFixture(t)
	alpha := f.project("alpha")
	p, as := f.user("root", true)
	f.grant(p, alpha, domain.RoleWrite)

	f.wantRan(f.administer("alpha", as))
	f.wantRan(f.hooks("alpha", as))
	f.setAdmin(p, false)
	wantNotAdmin(t, f.administer("alpha", as))
	wantNotAdmin(t, f.hooks("alpha", as))
	f.setAdmin(p, true)
	f.wantRan(f.administer("alpha", as))
	f.wantRan(f.hooks("alpha", as))

	now := f.clock.Now()
	if err := f.store.SetPrincipalDisabled(t.Context(), p.ID, &now); err != nil {
		t.Fatal(err)
	}
	wantUnauthenticated(t, f.administer("alpha", as))
	wantUnauthenticated(t, f.hooks("alpha", as))
}

func TestProjectAdminRouteNeedsBoth(t *testing.T) {
	t.Parallel()
	f := newAdminFixture(t)
	alpha := f.project("alpha")
	ungranted, asUngranted := f.user("ungranted", true)
	readingAdmin, asReadingAdmin := f.user("reading-admin", true)
	writingAdmin, asWritingAdmin := f.user("writing-admin", true)
	writer, asWriter := f.user("writer", false)
	reader, asReader := f.user("reader", false)
	_, asOutsider := f.user("outsider", false)
	f.grant(readingAdmin, alpha, domain.RoleRead)
	f.grant(writingAdmin, alpha, domain.RoleWrite)
	f.grant(writer, alpha, domain.RoleWrite)
	f.grant(reader, alpha, domain.RoleRead)

	f.wantRan(f.hooks("alpha", asWritingAdmin))
	ran := f.ran
	needsWrite := `project "alpha" needs write access: forbidden`
	for _, as := range []string{asReadingAdmin, asReader} {
		if detail := wantError(t, f.hooks("alpha", as), http.StatusForbidden, codeForbidden); detail.Message != needsWrite {
			t.Errorf("message = %q, want %q", detail.Message, needsWrite)
		}
	}
	wantNotAdmin(t, f.hooks("alpha", asWriter))
	wantNoProject(t, f.hooks("alpha", asUngranted), "alpha")
	wantNoProject(t, f.hooks("alpha", asOutsider), "alpha")
	wantNoProject(t, f.hooks("missing", asWritingAdmin), "missing")
	wantUnauthenticated(t, f.request(http.MethodPost, "/v1/projects/alpha/hooks"))
	if f.ran != ran {
		t.Error("the handler ran")
	}

	// The admin right gives no access to the plan, with or without the route's own grant.
	wantNoProject(t, f.read("alpha", asUngranted), "alpha")
	wantNoProject(t, f.write("alpha", asUngranted), "alpha")
	wantNoProject(t, f.request(http.MethodGet, "/v1/projects/alpha", asUngranted), "alpha")
	f.grant(ungranted, alpha, domain.RoleWrite)
	f.wantRan(f.hooks("alpha", asUngranted))
}

func TestAdminIsCheckedBeforeTheRequest(t *testing.T) {
	t.Parallel()
	f := newAdminFixture(t)
	alpha := f.project("alpha")
	p, as := f.user("alice", false)
	f.grant(p, alpha, domain.RoleWrite)
	badRequests := func() []*httptest.ResponseRecorder {
		return []*httptest.ResponseRecorder{
			f.request(http.MethodPost, "/v1/test/projects/alpha?nope=1", as),
			f.request(http.MethodPost, "/v1/projects/alpha/hooks?nope=1", as),
		}
	}

	for _, w := range badRequests() {
		wantNotAdmin(t, w)
	}
	f.setAdmin(p, true)
	for _, w := range badRequests() {
		wantError(t, w, http.StatusBadRequest, codeInvalid)
	}
	if f.ran != 0 {
		t.Error("the handler ran")
	}
}
