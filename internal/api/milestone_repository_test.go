package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

// addRepositories adds repositories to the project; the first one it ever gets
// is its primary.
func (f *planFixture) addRepositories(p domain.Project, names ...string) {
	f.t.Helper()
	for _, name := range names {
		if _, err := f.svc(p).AddRepository(f.t.Context(), service.RepositoryInput{Name: name}); err != nil {
			f.t.Fatal(err)
		}
	}
}

func TestMilestoneRepositoryField(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	initiative := f.initiative("alpha", "Shop").ID
	f.addRepositories(f.alpha, "main", "api")
	f.addRepositories(f.beta, "main", "foreign")

	w := f.do(http.MethodPost, milestonesPath, `{"initiative_id":"`+initiative+`","title":"Here"}`)
	here := decoded[service.MilestoneView](t, w, http.StatusCreated)
	if strings.Contains(w.Body.String(), "repository") {
		t.Errorf("unset repository is sent: %s", w.Body)
	}
	w = f.do(http.MethodPost, milestonesPath, `{"initiative_id":"`+initiative+`","title":"There","repository":"api"}`)
	there := decoded[service.MilestoneView](t, w, http.StatusCreated)
	if there.Repository != "api" || f.getMilestone(there.ID).Repository != "api" {
		t.Errorf("created in %q", there.Repository)
	}
	target := milestonesPath + "/" + here.ID
	for _, c := range []struct{ body, want string }{
		{`{"repository":"api"}`, "api"},
		{`{"repository":null,"title":"Still"}`, "api"},
		{`{"repository":""}`, ""},
	} {
		got := decoded[service.MilestoneView](t, f.do(http.MethodPatch, target, c.body), http.StatusOK)
		if got.Repository != c.want {
			t.Errorf("PATCH %s: repository %q, want %q", c.body, got.Repository, c.want)
		}
	}
	for _, name := range []string{"nope", "foreign"} {
		wantError(t, f.do(http.MethodPost, milestonesPath,
			`{"initiative_id":"`+initiative+`","title":"Bad","repository":"`+name+`"}`), http.StatusBadRequest, codeInvalid)
		wantError(t, f.do(http.MethodPatch, target, `{"repository":"`+name+`"}`), http.StatusBadRequest, codeInvalid)
	}

	id, err := domain.ParseID(domain.KindMilestone, there.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc(f.alpha).RecordMilestoneGit(t.Context(), id, domain.MilestoneGit{Branch: "b"}); err != nil {
		t.Fatal(err)
	}
	wantError(t, f.do(http.MethodPatch, milestonesPath+"/"+there.ID, `{"repository":""}`), http.StatusConflict, codeConflict)
}

func TestOneOffRepositoryField(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	f.addRepositories(f.alpha, "main", "api")
	create := func(body string) service.TaskView {
		t.Helper()
		return decoded[service.TaskView](t, f.do(http.MethodPost, oneOffsPath, body), http.StatusCreated)
	}
	plain := create(`{"title":"Plain"}`)
	there := create(`{"title":"There","repository":"api"}`)
	other := create(`{"title":"Other","repository":"api"}`)
	if plain.Repository != "" || there.Repository != "api" {
		t.Errorf("repositories = %q, %q", plain.Repository, there.Repository)
	}
	wantError(t, f.do(http.MethodPost, oneOffsPath, `{"title":"Bad","repository":"nope"}`), http.StatusBadRequest, codeInvalid)

	convert := func(task, body string) service.ConvertedOneOff {
		t.Helper()
		return decoded[service.ConvertedOneOff](t, f.do(http.MethodPost, convertPath(task), body), http.StatusOK)
	}
	wantError(t, f.do(http.MethodPost, convertPath(there.ID), `{"repository":"nope"}`), http.StatusBadRequest, codeInvalid)
	wantError(t, f.do(http.MethodPost, convertPath(there.ID), `{"unknown":1}`), http.StatusBadRequest, codeInvalid)
	wantError(t, f.do(http.MethodPost, convertPath(there.ID), `null`), http.StatusBadRequest, codeInvalid)
	// No body keeps the task's repository.
	if got := convert(there.ID, "").Milestone.Repository; got != "api" {
		t.Errorf("converted without a body: %q", got)
	}
	if got := convert(plain.ID, `{"repository":"api"}`).Milestone.Repository; got != "api" {
		t.Errorf("converted into api: %q", got)
	}
	if got := convert(other.ID, `{"repository":""}`).Milestone.Repository; got != "" {
		t.Errorf("converted to the primary: %q", got)
	}
}
