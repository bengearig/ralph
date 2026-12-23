package api

import (
	"encoding/base64"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/service"
)

const cardJobsPath = "/v1/projects/alpha/card-jobs"

// jiraConfig is a server with a task manager that a reconcile can be applied to.
func jiraConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg := defaultConfig(t)
	cfg.TaskManager.Provider = config.TaskManagerJira
	cfg.TaskManager.Jira.CanceledStatus = "Cancelled"
	return cfg
}

func newCardJobFixture(t *testing.T, cfg *config.Config) *planFixture {
	t.Helper()
	f := newPlanFixture(t)
	f.server.services = appservice.NewFactory(f.store, cfg, nil)
	return f
}

func (f *planFixture) queue(path, body string) service.CardJobView {
	f.t.Helper()
	return decoded[service.CardJobView](f.t, f.do(http.MethodPost, path, body), http.StatusAccepted)
}

func TestQueueCardJobs(t *testing.T) {
	t.Parallel()
	f := newCardJobFixture(t, jiraConfig(t))
	in := f.initiative("alpha", "Shop")

	got := f.queue(cardJobsPath+"/sync", `{}`)
	if got.ID == 0 || got.CreatedAt == "" {
		t.Errorf("job = %+v, want an ID and a creation time", got)
	}
	want := service.CardJobView{ID: got.ID, Kind: "sync", State: "queued", RequestedBy: "root", CreatedAt: got.CreatedAt}
	if !sameCardJob(got, want) {
		t.Errorf("job = %+v, want %+v", got, want)
	}

	one := f.queue(cardJobsPath+"/sync", `{"initiative_id":"`+strings.ToLower(in.ID)+`","include_archived":true}`)
	if one.Params != (service.CardJobParamsView{InitiativeID: in.ID, IncludeArchived: true}) {
		t.Errorf("params = %+v", one.Params)
	}
	dry := f.queue(cardJobsPath+"/reconcile", `{}`)
	apply := f.queue(cardJobsPath+"/reconcile", `{"created_after":"2030-01-02","apply":true}`)
	if apply.Kind != "reconcile" || apply.Params != (service.CardJobParamsView{CreatedAfter: "2030-01-02", Apply: true}) {
		t.Errorf("apply job = %+v", apply)
	}
	ids := []int64{got.ID, one.ID, dry.ID, apply.ID}
	if len(slices.Compact(slices.Clone(ids))) != len(ids) {
		t.Fatalf("job IDs = %v, want each request its own job", ids)
	}

	for path, c := range map[string]struct {
		body string
		id   int64
	}{
		cardJobsPath + "/sync":      {`{"include_archived":false}`, got.ID},
		cardJobsPath + "/reconcile": {`{"apply":true,"created_after":"2030-01-02"}`, apply.ID},
	} {
		if again := f.queue(path, c.body); again.ID != c.id {
			t.Errorf("POST %s %s queued job %d, want the queued job %d", path, c.body, again.ID, c.id)
		}
	}

	// A job that is no longer queued is not returned for a new request.
	claimed, ok, err := f.store.ClaimCardJob(t.Context(), f.alpha.ID, f.server.now(), 1)
	if err != nil || !ok || claimed.ID != got.ID {
		t.Fatalf("claim = %+v, %t, %v", claimed, ok, err)
	}
	if next := f.queue(cardJobsPath+"/sync", `{}`); next.ID == got.ID {
		t.Error("a running job was returned for a new request")
	}
}

func sameCardJob(a, b service.CardJobView) bool {
	return a.ID == b.ID && a.Kind == b.Kind && a.Params == b.Params && a.State == b.State && a.Error == b.Error &&
		string(a.Report) == string(b.Report) && a.RequestedBy == b.RequestedBy && a.CreatedAt == b.CreatedAt &&
		a.StartedAt == b.StartedAt && a.FinishedAt == b.FinishedAt
}

func TestReadCardJobs(t *testing.T) {
	t.Parallel()
	f := newCardJobFixture(t, jiraConfig(t))
	first := f.queue(cardJobsPath+"/sync", `{}`)
	second := f.queue(cardJobsPath+"/reconcile", `{}`)
	third := f.queue(cardJobsPath+"/sync", `{"include_archived":true}`)
	other := f.queue("/v1/projects/beta/card-jobs/sync", `{}`)
	path := func(j service.CardJobView) string { return cardJobsPath + "/" + strconv.FormatInt(j.ID, 10) }

	w := f.send(f.readerSecret, http.MethodGet, path(second), "")
	if got := decoded[service.CardJobView](t, w, http.StatusOK); !sameCardJob(got, second) || w.Header().Get("ETag") == "" {
		t.Errorf("job = %+v with ETag %q, want %+v", got, w.Header().Get("ETag"), second)
	}

	want := []int64{third.ID, second.ID, first.ID}
	for _, query := range []string{"", "?limit=1", "?limit=2", "?limit=3"} {
		var got []int64
		target := cardJobsPath + query
		for target != "" {
			p := decoded[page[service.CardJobView]](t, f.send(f.readerSecret, http.MethodGet, target, ""), http.StatusOK)
			for _, j := range p.Items {
				got = append(got, j.ID)
			}
			target = ""
			if p.NextCursor != "" {
				target = cardJobsPath + query + "&cursor=" + p.NextCursor
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q pages %v, want %v", query, got, want)
		}
	}

	wantError(t, f.do(http.MethodGet, path(other), ""), http.StatusNotFound, codeNotFound)
	wantError(t, f.do(http.MethodGet, cardJobsPath+"/999", ""), http.StatusNotFound, codeNotFound)
	cursor := func(list, key string) string {
		return cardJobsPath + "?cursor=" + base64.RawURLEncoding.EncodeToString([]byte(list+cursorSeparator+key))
	}
	for _, target := range []string{
		cardJobsPath + "/0", cardJobsPath + "/x", cardJobsPath + "?state=queued", cardJobsPath + "?limit=0",
		cursor("cards", "1"), cursor("card-jobs", "x"), cursor("card-jobs", strconv.FormatInt(other.ID, 10)),
	} {
		wantError(t, f.do(http.MethodGet, target, ""), http.StatusBadRequest, codeInvalid)
	}
}

func TestCardJobAccess(t *testing.T) {
	t.Parallel()
	f := newCardJobFixture(t, jiraConfig(t))
	for _, target := range []string{cardJobsPath + "/sync", cardJobsPath + "/reconcile"} {
		wantError(t, f.send(f.readerSecret, http.MethodPost, target, `{}`), http.StatusForbidden, codeForbidden)
		wantError(t, f.send("", http.MethodPost, target, `{}`), http.StatusUnauthorized, codeUnauthenticated)
	}
	wantError(t, f.send("", http.MethodGet, cardJobsPath, ""), http.StatusUnauthorized, codeUnauthenticated)
	wantError(t, f.send(f.readerSecret, http.MethodGet, "/v1/projects/beta/card-jobs", ""), http.StatusNotFound, codeNotFound)
	if got := list[service.CardJobView](f.identityFixture, cardJobsPath).Items; len(got) != 0 {
		t.Errorf("refused requests queued %+v", got)
	}
}

func TestQueueCardJobValidation(t *testing.T) {
	t.Parallel()
	f := newCardJobFixture(t, jiraConfig(t))
	f.initiative("alpha", "Shop")
	other := f.initiative("beta", "Elsewhere")
	old := f.initiative("alpha", "Old")
	decoded[service.InitiativeView](t, f.do(http.MethodPost, initiativesPath+"/"+old.ID+"/archive", `{}`), http.StatusOK)

	for _, c := range []struct{ kind, body, message string }{
		{"sync", `{"initiative_id":"M-1"}`, "not a initiative ID"},
		{"sync", `{"initiative_id":""}`, "not a initiative ID"},
		{"sync", `{"initiative_id":"` + old.ID + `"}`, "is archived"},
		{"sync", `{"verbose":true}`, "verbose"},
		{"sync", ``, "Content-Type"},
		{"reconcile", `{"created_after":"2030-1-2"}`, "not a date"},
		{"reconcile", `{"apply":true}`, "needs a created-after date"},
		{"reconcile", `{"apply":true,"created_after":"0001-01-01"}`, "needs a created-after date"},
		{"reconcile", `{"dry_run":true}`, "dry_run"},
	} {
		detail := wantError(t, f.do(http.MethodPost, cardJobsPath+"/"+c.kind, c.body), http.StatusBadRequest, codeInvalid)
		if !strings.Contains(detail.Message, c.message) {
			t.Errorf("%s %s: message %q, want %q", c.kind, c.body, detail.Message, c.message)
		}
	}
	for _, id := range []string{other.ID, "I-999"} {
		wantError(t, f.do(http.MethodPost, cardJobsPath+"/sync", `{"initiative_id":"`+id+`"}`),
			http.StatusNotFound, codeNotFound)
	}
	if got := list[service.CardJobView](f.identityFixture, cardJobsPath).Items; len(got) != 0 {
		t.Errorf("refused requests queued %+v", got)
	}
	f.queue(cardJobsPath+"/sync", `{"initiative_id":"`+old.ID+`","include_archived":true}`)
}

func TestQueueCardJobWithoutTheSettings(t *testing.T) {
	t.Parallel()
	none := defaultConfig(t)
	none.TaskManager.Provider = config.TaskManagerNone
	noStatus := jiraConfig(t)
	noStatus.TaskManager.Jira.CanceledStatus = ""

	for _, c := range []struct {
		cfg                 *config.Config
		kind, body, setting string
	}{
		{none, "sync", `{}`, "task_manager.provider"},
		{none, "reconcile", `{}`, "task_manager.provider"},
		{noStatus, "reconcile", `{"apply":true,"created_after":"2030-01-02"}`, "task_manager.jira.canceled_status"},
	} {
		f := newCardJobFixture(t, c.cfg)
		detail := wantError(t, f.do(http.MethodPost, cardJobsPath+"/"+c.kind, c.body), http.StatusBadRequest, codeInvalid)
		if !strings.Contains(detail.Message, c.setting) {
			t.Errorf("%s: message %q, want it to name %s", c.kind, detail.Message, c.setting)
		}
		if got := list[service.CardJobView](f.identityFixture, cardJobsPath).Items; len(got) != 0 {
			t.Errorf("a refused request queued %+v", got)
		}
	}
}
