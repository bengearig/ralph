package api

import (
	"bytes"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

func TestDeleteProject(t *testing.T) {
	t.Parallel()
	f := newArchiveFixture(t)
	var logs bytes.Buffer
	f.server.log = slog.New(slog.NewTextHandler(&logs, nil))
	beta := f.project("beta")
	f.grant(f.root, beta, domain.RoleWrite)
	other := f.getAnyProject("beta")
	const target = "/v1/projects/alpha"
	const confirmed = target + "?confirm=alpha"

	for _, dryRun := range []string{"", "&dry_run=true"} {
		detail := wantError(t, f.do(http.MethodDelete, confirmed+dryRun, ""), http.StatusConflict, codeConflict)
		if !strings.Contains(detail.Message, "archive it first") {
			t.Errorf("message = %q", detail.Message)
		}
	}
	f.archive("alpha")
	before := f.getAnyProject("alpha")
	for _, query := range []string{
		"", "?confirm=", "?confirm=beta", "?confirm=Alpha", "?dry_run=true", "?confirm=beta&dry_run=true",
		"?confirm=alpha&dry_run=yes", "?confirm=alpha&dry_run=", "?confirm=alpha&force=true", "?confirm=alpha&confirm=alpha",
	} {
		wantError(t, f.do(http.MethodDelete, target+query, ""), http.StatusBadRequest, codeInvalid)
	}
	wantError(t, f.do(http.MethodDelete, confirmed, `{}`), http.StatusBadRequest, codeInvalid)
	wantNotAdmin(t, f.send(f.bobSecret, http.MethodDelete, confirmed, ""))
	wantNotAdmin(t, f.send(f.bobSecret, http.MethodDelete, "/v1/projects/nothing?confirm=nothing", ""))
	wantError(t, f.do(http.MethodDelete, "/v1/projects/nothing?confirm=nothing", ""), http.StatusNotFound, codeNotFound)
	for _, query := range []string{"", "&dry_run=true"} {
		wantError(t, f.do(http.MethodDelete, confirmed+query, "", "If-Match", `"stale"`),
			http.StatusPreconditionFailed, codeVersionMismatch)
	}

	preview := decoded[service.DeleteView](t, f.do(http.MethodDelete, confirmed+"&dry_run=true", ""), http.StatusOK)
	want := service.DeleteView{ID: "P-1", Kind: "project", Deleted: map[string]int{"repositories": 2, "grants": 2}}
	if !reflect.DeepEqual(preview, want) {
		t.Errorf("dry run = %+v, want %+v", preview, want)
	}
	if after := f.getAnyProject("alpha"); !reflect.DeepEqual(after, before) {
		t.Errorf("a dry run or a refusal left %+v, want %+v", after, before)
	}
	if strings.Contains(logs.String(), "project deleted") {
		t.Errorf("logged a delete that did not happen:\n%s", logs.String())
	}

	tag := f.do(http.MethodGet, "/v1/admin/projects/alpha", "").Header().Get("ETag")
	w := f.do(http.MethodDelete, confirmed+"&dry_run=false", "", "If-Match", tag)
	if got := decoded[service.DeleteView](t, w, http.StatusOK); !reflect.DeepEqual(got, want) {
		t.Errorf("delete = %+v, want %+v", got, want)
	}
	if line := logs.String(); !strings.Contains(line, `msg="project deleted"`) ||
		!strings.Contains(line, "project=alpha by=root") {
		t.Errorf("log lacks the delete and its caller:\n%s", line)
	}

	wantError(t, f.do(http.MethodDelete, confirmed, ""), http.StatusNotFound, codeNotFound)
	wantError(t, f.do(http.MethodGet, "/v1/admin/projects/alpha", ""), http.StatusNotFound, codeNotFound)
	wantError(t, f.send(f.bobSecret, http.MethodGet, target, ""), http.StatusNotFound, codeNotFound)
	if after := f.getAnyProject("beta"); !reflect.DeepEqual(after, other) {
		t.Errorf("the other project is %+v, want %+v", after, other)
	}

	created := decoded[service.ProjectView](t,
		f.do(http.MethodPost, "/v1/projects", `{"name":"alpha"}`), http.StatusCreated)
	if created.Slug != "alpha" || created.ID == want.ID || created.ArchivedAt != "" || len(created.Repositories) != 0 {
		t.Errorf("reused the slug as %+v", created)
	}
	// The principals and keys stay, without the old grants.
	wantError(t, f.send(f.bobSecret, http.MethodGet, target, ""), http.StatusNotFound, codeNotFound)
}

// A request that found its project before the delete must answer not found.
func TestRequestUnderWayForADeletedProject(t *testing.T) {
	t.Parallel()
	calls := map[string]func(*http.Request, *service.Service) error{
		"read": func(r *http.Request, svc *service.Service) error {
			_, err := svc.GetProject(r.Context())
			return err
		},
		"plan write": func(r *http.Request, svc *service.Service) error {
			_, err := svc.CreateInitiative(r.Context(), service.InitiativeInput{Title: "Late"})
			return err
		},
		"repository binding": func(r *http.Request, svc *service.Service) error {
			_, err := svc.AddRepository(r.Context(), service.RepositoryInput{Name: "late"})
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newArchiveFixture(t)
			f.server.handleProject(http.MethodGet, "/late", domain.RoleRead, nil, false,
				func(w http.ResponseWriter, r *http.Request) {
					project, _, _ := requestProject(r.Context())
					svc, _ := requestService(r.Context())
					if _, err := f.store.DeleteProject(r.Context(), project.ID); err != nil {
						t.Error(err)
					}
					f.server.fail(w, r, call(r, svc))
				})
			wantError(t, f.do(http.MethodGet, "/v1/projects/alpha/late", ""), http.StatusNotFound, codeNotFound)
		})
	}
}
