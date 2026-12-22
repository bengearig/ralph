package api

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

func (f *identityFixture) addProject(body string) service.ProjectView {
	f.t.Helper()
	return decoded[service.ProjectView](f.t, f.do(http.MethodPost, "/v1/projects", body), http.StatusCreated)
}

func (f *identityFixture) getAnyProject(slug string) service.ProjectView {
	f.t.Helper()
	return decoded[service.ProjectView](f.t, f.do(http.MethodGet, "/v1/admin/projects/"+slug, ""), http.StatusOK)
}

// wantProjectTag checks that w sends what an administrator's GET of the project
// does, with its tag.
func (f *identityFixture) wantProjectTag(w *httptest.ResponseRecorder, slug string) string {
	f.t.Helper()
	read := f.do(http.MethodGet, "/v1/admin/projects/"+slug, "")
	tag := w.Header().Get("ETag")
	if tag == "" || tag != read.Header().Get("ETag") || tag != entityTag(read.Body.Bytes()) {
		f.t.Errorf("ETag = %q, a GET sends %q for %s", tag, read.Header().Get("ETag"), read.Body)
	}
	if w.Body.String() != read.Body.String() {
		f.t.Errorf("body = %s, a GET sends %s", w.Body, read.Body)
	}
	return tag
}

func slugs(views []service.ProjectView) []string {
	out := make([]string, len(views))
	for i, v := range views {
		out[i] = v.Slug
	}
	return out
}

func TestCreateGetAndListProjects(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)

	w := f.do(http.MethodPost, "/v1/projects", `{"name":" Web Shop "}`)
	shop := decoded[service.ProjectView](t, w, http.StatusCreated)
	if shop.Slug != "web-shop" || shop.Name != "Web Shop" || !strings.HasPrefix(shop.ID, "P-") {
		t.Errorf("created %+v", shop)
	}
	if !strings.Contains(w.Body.String(), `"repositories":[]`) {
		t.Errorf("body = %s, want no repository", w.Body)
	}
	f.wantProjectTag(w, "web-shop")
	if v := f.addProject(`{"name":"Web Shop","slug":"shop-2"}`); v.Slug != "shop-2" || v.Name != "Web Shop" {
		t.Errorf("created %+v", v)
	}
	if v := f.addProject(`{"name":"Docs","slug":null}`); v.Slug != "docs" {
		t.Errorf("created %+v", v)
	}

	all := list[service.ProjectView](f, "/v1/projects")
	if want := []string{"alpha", "web-shop", "shop-2", "docs"}; !slices.Equal(slugs(all.Items), want) || all.NextCursor != "" {
		t.Errorf("listed %v, cursor %q; want %v", slugs(all.Items), all.NextCursor, want)
	}
	first := list[service.ProjectView](f, "/v1/projects?limit=3")
	rest := list[service.ProjectView](f, "/v1/projects?limit=3&cursor="+first.NextCursor)
	if len(first.Items) != 3 || !slices.Equal(slugs(rest.Items), []string{"docs"}) || rest.NextCursor != "" {
		t.Errorf("pages %v then %v", slugs(first.Items), slugs(rest.Items))
	}

	wantError(t, f.do(http.MethodGet, "/v1/admin/projects/nothing", ""), http.StatusNotFound, codeNotFound)
	// The administrator has no grant.
	wantError(t, f.do(http.MethodGet, "/v1/projects/web-shop", ""), http.StatusNotFound, codeNotFound)
}

func TestProjectValidation(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)

	for name, tt := range map[string]struct{ method, target, body string }{
		"no body":                {http.MethodPost, "/v1/projects", ""},
		"no name":                {http.MethodPost, "/v1/projects", `{}`},
		"blank name":             {http.MethodPost, "/v1/projects", `{"name":"  "}`},
		"no slug from the name":  {http.MethodPost, "/v1/projects", `{"name":"!!!"}`},
		"empty slug":             {http.MethodPost, "/v1/projects", `{"name":"x","slug":""}`},
		"invalid slug":           {http.MethodPost, "/v1/projects", `{"name":"x","slug":"Not A Slug"}`},
		"unknown field":          {http.MethodPost, "/v1/projects", `{"name":"x","id":"P-9"}`},
		"rename to blank":        {http.MethodPatch, "/v1/projects/alpha", `{"name":" "}`},
		"rename to empty":        {http.MethodPatch, "/v1/projects/alpha", `{"name":""}`},
		"patch of the slug":      {http.MethodPatch, "/v1/projects/alpha", `{"slug":"beta"}`},
		"patch without a body":   {http.MethodPatch, "/v1/projects/alpha", ""},
		"unknown parameter":      {http.MethodGet, "/v1/admin/projects/alpha?force=true", ""},
		"list limit of nothing":  {http.MethodGet, "/v1/projects?limit=0", ""},
		"list cursor of another": {http.MethodGet, "/v1/projects?cursor=eA", ""},
	} {
		t.Run(name, func(t *testing.T) {
			wantError(t, f.do(tt.method, tt.target, tt.body), http.StatusBadRequest, codeInvalid)
		})
	}
	if got := list[service.ProjectView](f, "/v1/projects"); len(got.Items) != 1 || got.Items[0].Name != "alpha" {
		t.Errorf("projects = %+v", got.Items)
	}
}

func TestDuplicateProjectSlug(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	for _, body := range []string{`{"name":"Alpha"}`, `{"name":"Other","slug":"alpha"}`} {
		detail := wantError(t, f.do(http.MethodPost, "/v1/projects", body), http.StatusConflict, codeConflict)
		if want := `the slug "alpha" is taken: conflict`; detail.Message != want {
			t.Errorf("message = %q, want %q", detail.Message, want)
		}
	}
	if got := list[service.ProjectView](f, "/v1/projects"); len(got.Items) != 1 {
		t.Errorf("projects = %+v, want no suffixed one", got.Items)
	}
}

func TestRenameProject(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	before := f.getAnyProject("alpha")
	tag := f.do(http.MethodGet, "/v1/admin/projects/alpha", "").Header().Get("ETag")
	f.log.Reset()

	w := f.do(http.MethodPatch, "/v1/projects/alpha", `{"name":" Beta Release "}`, ifMatchHeader, tag)
	got := decoded[service.ProjectView](t, w, http.StatusOK)
	if got.Name != "Beta Release" || got.Slug != "alpha" || got.ID != before.ID {
		t.Errorf("renamed to %+v", got)
	}
	f.wantProjectTag(w, "alpha")
	if lines := logLines(t, f.log, "project renamed"); len(lines) != 1 || lines[0]["by"] != "root" || lines[0]["project"] != "alpha" {
		t.Errorf("logged %v", lines)
	}
	wantError(t, f.do(http.MethodGet, "/v1/admin/projects/beta-release", ""), http.StatusNotFound, codeNotFound)

	wantError(t, f.do(http.MethodPatch, "/v1/projects/alpha", `{"name":"Stale"}`, ifMatchHeader, tag),
		http.StatusPreconditionFailed, codeVersionMismatch)
	f.log.Reset()
	for _, body := range []string{`{}`, `{"name":null}`, `{"name":"Beta Release"}`} {
		same := decoded[service.ProjectView](t, f.do(http.MethodPatch, "/v1/projects/alpha", body), http.StatusOK)
		if same.Name != "Beta Release" {
			t.Errorf("%s: %+v", body, same)
		}
	}
	if strings.Contains(f.log.String(), "project renamed") {
		t.Error("a patch that changes nothing was logged as a rename")
	}
	wantError(t, f.do(http.MethodPatch, "/v1/projects/nothing", `{"name":"x"}`), http.StatusNotFound, codeNotFound)
}

func TestNewProjectWithoutARepositoryCanBePlanned(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	f.addProject(`{"name":"Empty"}`)
	project, err := f.store.GetProjectBySlug(t.Context(), "empty")
	if err != nil {
		t.Fatal(err)
	}
	svc, err := f.server.services.Service(project.ID, f.root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()

	initiative, err := svc.CreateInitiative(ctx, service.InitiativeInput{Title: "Plan"})
	if err != nil {
		t.Fatalf("CreateInitiative: %v", err)
	}
	id := func(kind domain.Kind, s string) int64 {
		n, err := domain.ParseID(kind, s)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	in := service.MilestoneInput{InitiativeID: id(domain.KindInitiative, initiative.ID), Title: "First"}
	first, err := svc.CreateMilestone(ctx, in)
	if err != nil {
		t.Fatalf("CreateMilestone: %v", err)
	}
	in.Title, in.DependsOn = "Second", []int64{id(domain.KindMilestone, first.ID)}
	if _, err := svc.CreateMilestone(ctx, in); err != nil {
		t.Fatalf("CreateMilestone with a dependency: %v", err)
	}
	if _, err := svc.GetMilestone(ctx, id(domain.KindMilestone, first.ID)); err != nil {
		t.Errorf("GetMilestone: %v", err)
	}
	if _, err := svc.Status(ctx, 0, service.ListOptions{}); err != nil {
		t.Errorf("Status: %v", err)
	}
}
