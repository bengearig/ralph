package api

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

const alphaRepositories = "/v1/projects/alpha/repositories"

func (f *identityFixture) addRepository(body string) service.RepositoryView {
	f.t.Helper()
	return decoded[service.RepositoryView](f.t, f.do(http.MethodPost, alphaRepositories, body), http.StatusCreated)
}

// repositories lists alpha's repositories as "name" or, for the primary, "name*".
func (f *identityFixture) repositories() []string {
	f.t.Helper()
	var out []string
	for _, r := range f.getAnyProject("alpha").Repositories {
		if r.Primary {
			r.Name += "*"
		}
		out = append(out, r.Name)
	}
	return out
}

func (f *identityFixture) wantRepositories(want ...string) {
	f.t.Helper()
	if got := f.repositories(); !slices.Equal(got, want) {
		f.t.Errorf("repositories = %v, want %v", got, want)
	}
}

func TestRepositoryBindings(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	f.log.Reset()

	app := f.addRepository(`{"name":"app","remote_url":"https://example.com/app.git","primary":false}`)
	if !app.Primary || app.BaseBranch != "main" || !strings.HasPrefix(app.ID, "R-") {
		t.Errorf("first repository %+v, want the primary on main", app)
	}
	lib := f.addRepository(`{"name":"lib","base_branch":"trunk"}`)
	if lib.Primary || lib.BaseBranch != "trunk" {
		t.Errorf("second repository %+v", lib)
	}
	web := f.addRepository(`{"name":"web","primary":true}`)
	if !web.Primary {
		t.Errorf("repository added as primary %+v", web)
	}
	f.wantRepositories("web*", "app", "lib")

	target := alphaRepositories + "/" + lib.ID
	w := f.do(http.MethodPatch, target, `{"name":"core","remote_url":"u"}`)
	core := decoded[service.RepositoryView](t, w, http.StatusOK)
	if want := (service.RepositoryView{ID: lib.ID, Name: "core", RemoteURL: "u", BaseBranch: "trunk"}); core != want {
		t.Errorf("updated to %+v, want %+v", core, want)
	}
	if same := decoded[service.RepositoryView](t, f.do(http.MethodPatch, target, `{}`), http.StatusOK); same != core {
		t.Errorf("an empty patch changed %+v to %+v", core, same)
	}

	// A bare number and a lower-case prefix name the same repository.
	lower := alphaRepositories + "/" + strings.ToLower(core.ID) + "/primary"
	if got := decoded[service.RepositoryView](t, f.do(http.MethodPost, lower, ""), http.StatusOK); !got.Primary {
		t.Errorf("set primary %+v", got)
	}
	f.wantRepositories("core*", "app", "web")

	bare := alphaRepositories + "/" + strings.TrimPrefix(app.ID, "R-")
	if w := f.do(http.MethodDelete, bare, ""); w.Code != http.StatusNoContent || w.Body.Len() != 0 {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
	f.wantRepositories("core*", "web")
	wantError(t, f.do(http.MethodDelete, bare, ""), http.StatusNotFound, codeNotFound)

	log := f.log.String()
	for _, want := range []string{"repository added", "repository updated", "primary repository set", "repository removed", "root"} {
		if !strings.Contains(log, want) {
			t.Errorf("the log lacks %q: %s", want, log)
		}
	}
	if strings.Contains(log, "example.com") {
		t.Errorf("the log holds the remote URL: %s", log)
	}
}

func TestRepositoryRefusals(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	app := f.addRepository(`{"name":"app"}`)
	lib := f.addRepository(`{"name":"lib"}`)

	detail := wantError(t, f.do(http.MethodDelete, alphaRepositories+"/"+app.ID, ""), http.StatusConflict, codeConflict)
	if !strings.Contains(detail.Message, "is the primary repository") {
		t.Errorf("message = %q", detail.Message)
	}

	repositoryID, err := domain.ParseID(domain.KindRepository, lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	initiative := domain.Initiative{ProjectID: f.alpha.ID, Slug: "plan", Title: "Plan"}
	if err := f.store.CreateInitiative(t.Context(), &initiative); err != nil {
		t.Fatal(err)
	}
	milestone := domain.Milestone{InitiativeID: initiative.ID, RepositoryID: &repositoryID, Slug: "one", Title: "One", Position: 1}
	if err := f.store.CreateMilestone(t.Context(), &milestone); err != nil {
		t.Fatal(err)
	}
	detail = wantError(t, f.do(http.MethodDelete, alphaRepositories+"/"+lib.ID, ""), http.StatusConflict, codeConflict)
	if want := fmt.Sprintf("is used by M-%d", milestone.ID); !strings.Contains(detail.Message, want) {
		t.Errorf("message = %q, want %q in it", detail.Message, want)
	}

	wantError(t, f.do(http.MethodPost, alphaRepositories, `{"name":"app"}`), http.StatusConflict, codeConflict)
	wantError(t, f.do(http.MethodPatch, alphaRepositories+"/"+lib.ID, `{"name":"app"}`), http.StatusConflict, codeConflict)
	f.wantRepositories("app*", "lib")

	// Another project's repository is missing, as one that does not exist is.
	f.project("beta")
	for _, target := range []string{"/v1/projects/beta/repositories/" + app.ID, alphaRepositories + "/R-999"} {
		wantError(t, f.do(http.MethodPatch, target, `{"name":"x"}`), http.StatusNotFound, codeNotFound)
		wantError(t, f.do(http.MethodPost, target+"/primary", ""), http.StatusNotFound, codeNotFound)
		wantError(t, f.do(http.MethodDelete, target, ""), http.StatusNotFound, codeNotFound)
	}
	wantError(t, f.do(http.MethodPost, "/v1/projects/nothing/repositories", `{"name":"x"}`),
		http.StatusNotFound, codeNotFound)
	f.wantRepositories("app*", "lib")

	for name, tt := range map[string]struct{ method, target, body string }{
		"no body":              {http.MethodPost, alphaRepositories, ""},
		"no name":              {http.MethodPost, alphaRepositories, `{}`},
		"blank name":           {http.MethodPost, alphaRepositories, `{"name":" "}`},
		"unknown field":        {http.MethodPost, alphaRepositories, `{"name":"x","id":"R-9"}`},
		"blank new name":       {http.MethodPatch, alphaRepositories + "/" + lib.ID, `{"name":" "}`},
		"blank base branch":    {http.MethodPatch, alphaRepositories + "/" + lib.ID, `{"base_branch":""}`},
		"patch of primary":     {http.MethodPatch, alphaRepositories + "/" + lib.ID, `{"primary":true}`},
		"wrong ID prefix":      {http.MethodDelete, alphaRepositories + "/M-1", ""},
		"not an ID":            {http.MethodPost, alphaRepositories + "/app/primary", ""},
		"primary with a body":  {http.MethodPost, alphaRepositories + "/" + lib.ID + "/primary", `{}`},
		"delete with a query":  {http.MethodDelete, alphaRepositories + "/" + lib.ID + "?force=true", ""},
		"patch without a body": {http.MethodPatch, alphaRepositories + "/" + lib.ID, ""},
	} {
		t.Run(name, func(t *testing.T) {
			wantError(t, f.do(tt.method, tt.target, tt.body), http.StatusBadRequest, codeInvalid)
		})
	}
	f.wantRepositories("app*", "lib")
}

func TestRepositoryRemoteURLWithCredentials(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	app := f.addRepository(`{"name":"app","remote_url":"https://example.com/app.git"}`)
	want := f.getAnyProject("alpha")
	f.log.Reset()

	const remote = `"remote_url":"https://s3cr3t-token@example.com/app.git"`
	for _, r := range []struct{ method, target, body string }{
		{http.MethodPost, alphaRepositories, `{"name":"lib",` + remote + `}`},
		{http.MethodPatch, alphaRepositories + "/" + app.ID, `{` + remote + `}`},
	} {
		w := f.do(r.method, r.target, r.body)
		wantError(t, w, http.StatusBadRequest, codeInvalid)
		if strings.Contains(w.Body.String(), "s3cr3t") {
			t.Errorf("%s: the response holds the token: %s", r.method, w.Body)
		}
	}
	if log := f.log.String(); strings.Contains(log, "s3cr3t") {
		t.Errorf("the log holds the token: %s", log)
	}
	if got := f.getAnyProject("alpha"); !slices.Equal(got.Repositories, want.Repositories) {
		t.Errorf("repositories = %+v, want %+v", got.Repositories, want.Repositories)
	}
}

func TestMembersReadAProjectButCannotChangeIt(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	app := f.addRepository(`{"name":"app"}`)
	lib := f.addRepository(`{"name":"lib"}`)
	want := f.getAnyProject("alpha")

	for name, role := range map[string]domain.Role{"reader": domain.RoleRead, "writer": domain.RoleWrite} {
		member, authorization := f.user(name, false)
		f.grant(member, f.alpha, role)
		secret := strings.TrimPrefix(authorization, "Bearer ")

		w := f.send(secret, http.MethodGet, "/v1/projects/alpha", "")
		got := decoded[service.ProjectView](t, w, http.StatusOK)
		if got.Name != want.Name || !slices.Equal(got.Repositories, want.Repositories) {
			t.Errorf("%s reads %+v, want %+v", name, got, want)
		}
		if tag := w.Header().Get("ETag"); tag != entityTag(w.Body.Bytes()) {
			t.Errorf("%s: ETag = %q", name, tag)
		}
		for _, r := range []struct{ method, target, body string }{
			{http.MethodPost, "/v1/projects", `{"name":"mine"}`},
			{http.MethodPatch, "/v1/projects/alpha", `{"name":"mine"}`},
			{http.MethodPost, alphaRepositories, `{"name":"mine"}`},
			{http.MethodPatch, alphaRepositories + "/" + lib.ID, `{"name":"mine"}`},
			{http.MethodPost, alphaRepositories + "/" + lib.ID + "/primary", ""},
			{http.MethodDelete, alphaRepositories + "/" + lib.ID, ""},
			{http.MethodDelete, alphaRepositories + "/" + app.ID, ""},
		} {
			wantNotAdmin(t, f.send(secret, r.method, r.target, r.body))
		}
	}
	if got := f.getAnyProject("alpha"); got.Name != want.Name || !slices.Equal(got.Repositories, want.Repositories) {
		t.Errorf("a member changed %+v to %+v", want, got)
	}
}
