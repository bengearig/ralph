package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

const bindPath = alphaRepositories + "/bind"

func bindBody(name, remote string) string {
	// Marshaling a map of strings cannot fail.
	data, _ := json.Marshal(map[string]string{"name": name, "remote_url": remote})
	return string(data)
}

// bindFixture has a principal of each role on alpha.
type bindFixture struct {
	*identityFixture
	writer, reader string
}

func newBindFixture(t *testing.T) *bindFixture {
	t.Helper()
	f := &bindFixture{identityFixture: newIdentityFixture(t, nil)}
	for role, secret := range map[domain.Role]*string{domain.RoleWrite: &f.writer, domain.RoleRead: &f.reader} {
		p := f.principal("bind-" + string(role))
		f.grant(p, f.alpha, role)
		*secret, _ = f.key(p, nil)
	}
	return f
}

func (f *bindFixture) bind(secret, name, remote string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.send(secret, http.MethodPost, bindPath, bindBody(name, remote))
}

func (f *bindFixture) bound(status int, secret, name, remote string) service.RepositoryView {
	f.t.Helper()
	return decoded[service.RepositoryView](f.t, f.bind(secret, name, remote), status)
}

func (f *bindFixture) views() []service.RepositoryView {
	f.t.Helper()
	return f.getAnyProject("alpha").Repositories
}

func TestBindRepository(t *testing.T) {
	t.Parallel()
	f := newBindFixture(t)
	f.log.Reset()

	app := f.bound(http.StatusCreated, f.writer, " app ", " https://example.com/o/app.git ")
	want := service.RepositoryView{
		ID: app.ID, Name: "app", RemoteURL: "https://example.com/o/app.git", BaseBranch: "main", Primary: true,
	}
	if app != want {
		t.Errorf("the first repository = %+v, want %+v", app, want)
	}
	lib := decoded[service.RepositoryView](t, f.send(f.writer, http.MethodPost, bindPath,
		`{"name":"lib","remote_url":"git@example.com:o/lib","base_branch":"trunk"}`), http.StatusCreated)
	if lib.Primary || lib.BaseBranch != "trunk" || lib.RemoteURL != "git@example.com:o/lib" {
		t.Errorf("the second repository = %+v", lib)
	}

	// A match is returned as it is, whatever name it was asked for under.
	for _, name := range []string{"app", "other", "lib"} {
		if got := f.bound(http.StatusOK, f.writer, name, "git@example.com:o/app"); got != app {
			t.Errorf("bind as %q = %+v, want %+v", name, got, app)
		}
	}

	web := f.addRepository(`{"name":"web","base_branch":"dev"}`)
	completed := decoded[service.RepositoryView](t, f.send(f.writer, http.MethodPost, bindPath,
		`{"name":"web","remote_url":"https://example.com/o/web","base_branch":"ignored"}`), http.StatusOK)
	web.RemoteURL = "https://example.com/o/web"
	if completed != web {
		t.Errorf("completed = %+v, want %+v", completed, web)
	}

	for _, secret := range []string{f.writer, f.reader} {
		detail := wantError(t, f.bind(secret, "lib", "https://example.com/o/elsewhere"), http.StatusConflict, codeConflict)
		if !strings.Contains(detail.Message, "choose another name") || strings.Contains(detail.Message, "example.com") {
			t.Errorf("message = %q", detail.Message)
		}
	}
	if got := f.views(); !slices.Equal(got, []service.RepositoryView{app, lib, web}) {
		t.Errorf("repositories = %+v", got)
	}

	log := f.log.String()
	for _, want := range []string{"repository added", "repository updated", "bind-write"} {
		if !strings.Contains(log, want) {
			t.Errorf("the log lacks %q: %s", want, log)
		}
	}
	if strings.Contains(log, "example.com") {
		t.Errorf("the log holds a remote URL: %s", log)
	}
}

func TestBindRepositoryComparesURLForms(t *testing.T) {
	t.Parallel()
	f := newBindFixture(t)
	app := f.bound(http.StatusCreated, f.writer, "app", "git@example.com:Owner/App.git")

	for _, remote := range []string{
		"git@example.com:Owner/App",
		"example.com:Owner/App.git",
		"ssh://git@example.com/Owner/App.git",
		"ssh://git@EXAMPLE.com:22/Owner/App",
		"https://example.com/Owner/App",
		"http://Example.COM/Owner/App.git/",
	} {
		if got := f.bound(http.StatusOK, f.reader, "app", remote); got != app {
			t.Errorf("%s = %+v, want %+v", remote, got, app)
		}
	}
	for _, remote := range []string{
		"https://example.org/Owner/App",
		"https://example.com/owner/App",
		"https://example.com/Owner/app",
		"https://example.com/Owner/App/more",
	} {
		wantError(t, f.bind(f.writer, "app", remote), http.StatusConflict, codeConflict)
	}
}

func TestBindRepositoryPrefersTheNameThenThePrimary(t *testing.T) {
	t.Parallel()
	f := newBindFixture(t)
	const remote = `"remote_url":"https://example.com/o/r"`
	f.addRepository(`{"name":"first"}`)
	second := f.addRepository(`{"name":"second",` + remote + `}`)
	third := f.addRepository(`{"name":"third","primary":true,` + remote + `}`)
	second.Primary = false

	for name, want := range map[string]service.RepositoryView{"second": second, "third": third, "first": third, "new": third} {
		if got := f.bound(http.StatusOK, f.reader, name, "git@example.com:o/r"); got != want {
			t.Errorf("bind as %q = %+v, want %+v", name, got, want)
		}
	}
}

func TestBindRepositoryAccess(t *testing.T) {
	t.Parallel()
	f := newBindFixture(t)
	app := f.addRepository(`{"name":"app","remote_url":"https://example.com/o/app"}`)
	f.addRepository(`{"name":"web"}`)
	want := f.views()

	if got := f.bound(http.StatusOK, f.reader, "app", "git@example.com:o/app"); got != app {
		t.Errorf("a reader's match = %+v, want %+v", got, app)
	}
	for _, name := range []string{"lib", "web"} {
		wantError(t, f.bind(f.reader, name, "https://example.com/o/"+name), http.StatusForbidden, codeForbidden)
	}
	// Neither an administrator without a grant nor a stranger learns of the project.
	stranger, _ := f.key(f.principal("stranger"), nil)
	for _, secret := range []string{f.rootSecret, stranger} {
		wantError(t, f.bind(secret, "app", "https://example.com/o/app"), http.StatusNotFound, codeNotFound)
	}
	wantUnauthenticated(t, f.bind("", "app", "https://example.com/o/app"))
	if got := f.views(); !slices.Equal(got, want) {
		t.Errorf("a refused request changed %+v to %+v", want, got)
	}
}

func TestBindRepositoryRefusals(t *testing.T) {
	t.Parallel()
	f := newBindFixture(t)
	f.addRepository(`{"name":"app","remote_url":"https://example.com/o/app"}`)
	f.addRepository(`{"name":"web"}`)
	want := f.views()
	f.log.Reset()

	for _, remote := range []string{
		"https://s3cr3t@example.com/o/app",
		"https://user:s3cr3t@example.com/o/new",
		"https://example.com/o/app?token=s3cr3t",
		"https://example.com/o/app#s3cr3t",
		"ssh://git:s3cr3t@example.com/o/app",
		"user:s3cr3t@example.com:o/app",
		"/home/s3cr3t/repo",
		"file:///home/s3cr3t/repo",
		"s3cr3t://example.com/o/app",
		"https://example.com",
		"https://exa mple.com/s3cr3t",
		"   ",
	} {
		// A bad URL is refused whoever sends it, before the name is looked at.
		for _, r := range []struct{ secret, name string }{{f.writer, "web"}, {f.writer, "lib"}, {f.reader, "app"}} {
			w := f.bind(r.secret, r.name, remote)
			wantError(t, w, http.StatusBadRequest, codeInvalid)
			if strings.Contains(w.Body.String(), "s3cr3t") {
				t.Errorf("%q: the response repeats the URL: %s", remote, w.Body)
			}
		}
	}
	for _, body := range []string{
		"", `{}`, `{"name":"x"}`, `{"remote_url":"https://example.com/o/x"}`,
		bindBody(" ", "https://example.com/o/x"), `{"name":"x","remote_url":"https://example.com/o/x","primary":true}`,
	} {
		wantError(t, f.send(f.writer, http.MethodPost, bindPath, body), http.StatusBadRequest, codeInvalid)
	}
	if log := f.log.String(); strings.Contains(log, "s3cr3t") {
		t.Errorf("the log holds the URL: %s", log)
	}
	if got := f.views(); !slices.Equal(got, want) {
		t.Errorf("repositories = %+v, want %+v", got, want)
	}
}

func TestBindRepositoryConcurrently(t *testing.T) {
	t.Parallel()
	f := newBindFixture(t)
	const clones = 8
	responses := make([]*httptest.ResponseRecorder, clones)
	var wg sync.WaitGroup
	for i := range responses {
		wg.Go(func() {
			// Half under one name, half each under its own.
			name := "app"
			if i%2 == 1 {
				name = fmt.Sprintf("app-%d", i)
			}
			responses[i] = f.bind(f.writer, name, "https://example.com/o/app")
		})
	}
	wg.Wait()

	repositories := f.views()
	if len(repositories) != 1 {
		t.Fatalf("repositories = %+v, want one", repositories)
	}
	var added int
	for _, w := range responses {
		status := http.StatusOK
		if w.Code == http.StatusCreated {
			added, status = added+1, http.StatusCreated
		}
		if got := decoded[service.RepositoryView](t, w, status); got != repositories[0] {
			t.Errorf("answered %+v, want %+v", got, repositories[0])
		}
	}
	if added != 1 {
		t.Errorf("%d requests added a repository, want one", added)
	}
}
