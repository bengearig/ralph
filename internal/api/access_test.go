package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

// accessFixture is the API with a read and a write route of a project, which
// answer the project and role in the context.
type accessFixture struct {
	*authFixture
	// ran counts the requests that reach a route.
	ran int
}

func newAccessFixture(t *testing.T, wrap func(store.IdentityStore) store.IdentityStore) *accessFixture {
	t.Helper()
	f := &accessFixture{authFixture: newAuthFixture(t, wrap)}
	cfg := defaultConfig(t)
	f.server.services = appservice.NewFactory(f.store, cfg, nil)
	h := func(w http.ResponseWriter, r *http.Request) {
		f.ran++
		project, role, ok := requestProject(r.Context())
		if !ok {
			t.Error("no project in the context")
		}
		if svc, ok := requestService(r.Context()); !ok || svc == nil {
			t.Error("no service in the context")
		} else if view, err := svc.GetProject(r.Context()); err != nil || view.Slug != project.Slug {
			t.Errorf("service of project %q, %v; want %q", view.Slug, err, project.Slug)
		}
		_, _ = fmt.Fprintf(w, "%d %s %s", project.ID, project.Slug, role)
	}
	f.server.handleProject(http.MethodGet, "", domain.RoleRead, nil, false, h)
	f.server.handleProject(http.MethodGet, "/things/{id}", domain.RoleRead, queryParams{"one": single}, false, h)
	f.server.handleProject(http.MethodPost, "/things", domain.RoleWrite, nil, false, h)
	return f
}

func (f *accessFixture) project(slug string) domain.Project {
	f.t.Helper()
	p := domain.Project{Slug: slug, Name: slug}
	if err := f.store.CreateProject(f.t.Context(), &p); err != nil {
		f.t.Fatal(err)
	}
	return p
}

// user creates a principal and returns it with the header that authenticates it.
func (f *accessFixture) user(name string, admin bool) (domain.Principal, string) {
	f.t.Helper()
	p := domain.Principal{Name: name, Kind: domain.PrincipalAPIKey, Admin: admin}
	if err := f.store.CreatePrincipal(f.t.Context(), &p); err != nil {
		f.t.Fatal(err)
	}
	key, _ := f.key(p, nil)
	return p, "Bearer " + key
}

func (f *accessFixture) grant(p domain.Principal, project domain.Project, role domain.Role) {
	f.t.Helper()
	g := domain.Grant{PrincipalID: p.ID, ProjectID: project.ID, Role: role}
	if err := f.store.SetGrant(f.t.Context(), &g); err != nil {
		f.t.Fatal(err)
	}
}

func (f *accessFixture) read(slug, authorization string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.request(http.MethodGet, "/v1/projects/"+slug+"/things/1", authorization)
}

func (f *accessFixture) write(slug, authorization string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.request(http.MethodPost, "/v1/projects/"+slug+"/things", authorization)
}

func (f *accessFixture) wantAccess(w *httptest.ResponseRecorder, project domain.Project, role domain.Role) {
	f.t.Helper()
	want := fmt.Sprintf("%d %s %s", project.ID, project.Slug, role)
	if w.Code != http.StatusOK || w.Body.String() != want {
		f.t.Errorf("got %d %s, want 200 %s", w.Code, w.Body, want)
	}
}

func wantNoProject(t *testing.T, w *httptest.ResponseRecorder, slug string) {
	t.Helper()
	detail := wantError(t, w, http.StatusNotFound, codeNotFound)
	if want := fmt.Sprintf("project %q: not found", slug); detail.Message != want {
		t.Errorf("message = %q, want %q", detail.Message, want)
	}
}

// withoutRequestID is all of a response that does not differ between requests.
func withoutRequestID(w *httptest.ResponseRecorder) string {
	id := w.Header().Get(requestIDHeader)
	header := w.Header().Clone()
	header.Del(requestIDHeader)
	return fmt.Sprintf("%d %v %s", w.Code, header, strings.ReplaceAll(w.Body.String(), id, ""))
}

func TestProjectAccess(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t, nil)
	alpha, beta := f.project("alpha"), f.project("beta")
	reader, asReader := f.user("reader", false)
	writer, asWriter := f.user("writer", false)
	f.grant(reader, alpha, domain.RoleRead)
	f.grant(writer, alpha, domain.RoleWrite)
	f.grant(reader, beta, domain.RoleWrite)

	f.wantAccess(f.read("alpha", asReader), alpha, domain.RoleRead)
	f.wantAccess(f.request(http.MethodGet, "/v1/projects/alpha", asReader), alpha, domain.RoleRead)
	f.wantAccess(f.read("alpha", asWriter), alpha, domain.RoleWrite)
	f.wantAccess(f.write("alpha", asWriter), alpha, domain.RoleWrite)
	f.wantAccess(f.write("beta", asReader), beta, domain.RoleWrite)
	wantNoProject(t, f.read("beta", asWriter), "beta")
	wantNoProject(t, f.write("beta", asWriter), "beta")

	ran := f.ran
	detail := wantError(t, f.write("alpha", asReader), http.StatusForbidden, codeForbidden)
	if want := `project "alpha" needs write access: forbidden`; detail.Message != want {
		t.Errorf("message = %q, want %q", detail.Message, want)
	}
	if f.ran != ran {
		t.Error("the handler ran")
	}
}

func TestNoProjectAccessHidesExistence(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t, nil)
	_, asOutsider := f.user("outsider", false)
	requests := func() []*httptest.ResponseRecorder {
		return []*httptest.ResponseRecorder{
			f.read("secret", asOutsider),
			f.write("secret", asOutsider),
			f.request(http.MethodGet, "/v1/projects/secret", asOutsider),
		}
	}

	unknown := requests()
	f.project("secret")
	for i, w := range requests() {
		wantNoProject(t, unknown[i], "secret")
		if got, want := withoutRequestID(w), withoutRequestID(unknown[i]); got != want {
			t.Errorf("existing project answers %s, unknown slug %s", got, want)
		}
	}
	// Only the slug the caller sent is echoed, however it is written.
	wantNoProject(t, f.read("SECRET", asOutsider), "SECRET")
	wantNoProject(t, f.read("a%20%22b", asOutsider), `a "b`)
	if f.ran != 0 {
		t.Error("the handler ran")
	}
}

func TestAdminNeedsAGrant(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t, nil)
	alpha := f.project("alpha")
	admin, asAdmin := f.user("root", true)

	wantNoProject(t, f.read("alpha", asAdmin), "alpha")
	wantNoProject(t, f.write("alpha", asAdmin), "alpha")
	f.grant(admin, alpha, domain.RoleRead)
	f.wantAccess(f.read("alpha", asAdmin), alpha, domain.RoleRead)
	wantError(t, f.write("alpha", asAdmin), http.StatusForbidden, codeForbidden)
}

func TestGrantChangesApplyToTheNextRequest(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t, nil)
	alpha := f.project("alpha")
	p, as := f.user("alice", false)

	wantNoProject(t, f.read("alpha", as), "alpha")
	f.grant(p, alpha, domain.RoleWrite)
	f.wantAccess(f.write("alpha", as), alpha, domain.RoleWrite)
	f.grant(p, alpha, domain.RoleRead)
	wantError(t, f.write("alpha", as), http.StatusForbidden, codeForbidden)
	f.wantAccess(f.read("alpha", as), alpha, domain.RoleRead)
	if err := f.store.DeleteGrant(t.Context(), p.ID, alpha.ID); err != nil {
		t.Fatal(err)
	}
	wantNoProject(t, f.read("alpha", as), "alpha")
	wantNoProject(t, f.write("alpha", as), "alpha")
}

func TestProjectRouteWithoutAKey(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t, nil)
	f.project("alpha")

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		existing := f.request(method, "/v1/projects/alpha/things")
		missing := f.request(method, "/v1/projects/nope/things")
		wantUnauthenticated(t, existing)
		wantUnauthenticated(t, missing)
		if got, want := withoutRequestID(existing), withoutRequestID(missing); got != want {
			t.Errorf("existing project answers %s, unknown slug %s", got, want)
		}
	}
	if f.ran != 0 {
		t.Error("the handler ran")
	}
}

func TestAccessIsCheckedBeforeTheRequest(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t, nil)
	alpha := f.project("alpha")
	p, as := f.user("alice", false)
	badQuery := func() *httptest.ResponseRecorder {
		return f.request(http.MethodPost, "/v1/projects/alpha/things?nope=1", as)
	}

	wantNoProject(t, badQuery(), "alpha")
	f.grant(p, alpha, domain.RoleRead)
	wantError(t, badQuery(), http.StatusForbidden, codeForbidden)
	f.grant(p, alpha, domain.RoleWrite)
	wantError(t, badQuery(), http.StatusBadRequest, codeInvalid)
	if f.ran != 0 {
		t.Error("the handler ran")
	}
	f.wantAccess(f.request(http.MethodGet, "/v1/projects/alpha/things/1?one=a", as), alpha, domain.RoleWrite)
}

type failingProjects struct{ err error }

func (p failingProjects) GetProjectBySlug(context.Context, string) (domain.Project, error) {
	return domain.Project{}, p.err
}

type failingGrants struct {
	store.IdentityStore
	err error
}

func (g failingGrants) GetGrant(context.Context, int64, int64) (domain.Grant, error) {
	return domain.Grant{}, g.err
}

func TestStoreFailureWhileAuthorizing(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		err    error
		status int
		code   string
	}{
		"broken":      {errors.New("disk gone"), 500, codeInternal},
		"busy":        {store.ErrBusy, 503, codeBusy},
		"invalid row": {domain.ErrInvalid, 500, codeInternal},
	} {
		for _, lookup := range []string{"project", "grant"} {
			t.Run(lookup+" "+name, func(t *testing.T) {
				t.Parallel()
				var wrap func(store.IdentityStore) store.IdentityStore
				if lookup == "grant" {
					wrap = func(st store.IdentityStore) store.IdentityStore { return failingGrants{st, tt.err} }
				}
				f := newAccessFixture(t, wrap)
				if lookup == "project" {
					f.server.projects = failingProjects{tt.err}
				}
				f.project("alpha")
				_, as := f.user("alice", false)
				wantError(t, f.read("alpha", as), tt.status, tt.code)
				if f.ran != 0 {
					t.Error("the handler ran")
				}
			})
		}
	}
}

func TestNoProjectStore(t *testing.T) {
	t.Parallel()
	s := newServer(testOptions(io.Discard))
	s.handleProject(http.MethodGet, "", domain.RoleRead, nil, false, func(http.ResponseWriter, *http.Request) {
		t.Error("the handler ran")
	})
	w := serve(t, s.handler(), http.MethodGet, "/v1/projects/alpha", "", "")
	wantError(t, w, http.StatusInternalServerError, codeInternal)
}

func TestProjectRouteNeedsAnAccess(t *testing.T) {
	t.Parallel()
	for _, access := range []domain.Role{"", "admin"} {
		t.Run(string(access), func(t *testing.T) {
			t.Parallel()
			defer func() {
				if recover() == nil {
					t.Errorf("registered a route requiring %q", access)
				}
			}()
			newServer(testOptions(io.Discard)).handleProject(http.MethodGet, "", access, nil, false, nil)
		})
	}
}

func defaultConfig(t *testing.T) *config.Config {
	t.Helper()
	loaded, err := config.Load(config.Sources{Environ: []string{"RALPH_EMBEDDINGS__PROVIDER=none"}})
	if err != nil {
		t.Fatal(err)
	}
	return loaded.Config
}

type failingFactory struct{ err error }

func (f failingFactory) Service(int64, domain.Principal) (*service.Service, error) {
	return nil, f.err
}

func TestProjectRouteWithoutAService(t *testing.T) {
	t.Parallel()
	for name, factory := range map[string]ServiceFactory{
		"no factory":      nil,
		"failing factory": failingFactory{fmt.Errorf("%w: secret detail", domain.ErrInvalid)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newAccessFixture(t, nil)
			f.server.services = factory
			alpha := f.project("alpha")
			p, as := f.user("alice", false)
			f.grant(p, alpha, domain.RoleRead)

			detail := wantError(t, f.read("alpha", as), http.StatusInternalServerError, codeInternal)
			if detail.Message != messageInternal || f.ran != 0 {
				t.Errorf("message %q, ran %d times", detail.Message, f.ran)
			}
			// Access is judged before the service is built.
			wantNoProject(t, f.read("beta", as), "beta")
			wantError(t, f.write("alpha", as), http.StatusForbidden, codeForbidden)
		})
	}
}

// Two projects behind one handler: each request's service shows its own
// project only.
func TestProjectRoutesServeTheirOwnProject(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t, nil)
	f.server.handleProject(http.MethodPost, "/initiatives", domain.RoleWrite, nil, false, func(w http.ResponseWriter, r *http.Request) {
		svc, _ := requestService(r.Context())
		if _, err := svc.CreateInitiative(r.Context(), service.InitiativeInput{Title: "Shared", Brief: r.PathValue("slug")}); err != nil {
			f.server.fail(w, r, err)
		}
	})
	f.server.handleProject(http.MethodGet, "/initiatives/{id}", domain.RoleRead, nil, false, func(w http.ResponseWriter, r *http.Request) {
		svc, _ := requestService(r.Context())
		id, err := domain.ParseID(domain.KindInitiative, r.PathValue("id"))
		var view service.InitiativeView
		if err == nil {
			view, err = svc.GetInitiative(r.Context(), id)
		}
		if err != nil {
			f.server.fail(w, r, err)
			return
		}
		_, _ = io.WriteString(w, view.Slug+" "+view.Brief)
	})
	p, as := f.user("alice", false)
	for _, slug := range []string{"alpha", "beta"} {
		f.grant(p, f.project(slug), domain.RoleWrite)
		if w := f.request(http.MethodPost, "/v1/projects/"+slug+"/initiatives", as); w.Code != http.StatusOK {
			t.Fatalf("create in %s: %d %s", slug, w.Code, w.Body)
		}
	}

	if w := f.request(http.MethodGet, "/v1/projects/alpha/initiatives/I-1", as); w.Body.String() != "shared alpha" {
		t.Errorf("own initiative: %d %s", w.Code, w.Body)
	}
	other := wantError(t, f.request(http.MethodGet, "/v1/projects/alpha/initiatives/I-2", as), http.StatusNotFound, codeNotFound)
	missing := wantError(t, f.request(http.MethodGet, "/v1/projects/alpha/initiatives/I-9", as), http.StatusNotFound, codeNotFound)
	if other.Message != "initiative 2: not found" || missing.Message != "initiative 9: not found" {
		t.Errorf("messages %q and %q tell them apart", other.Message, missing.Message)
	}
}
