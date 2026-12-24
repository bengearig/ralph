package api

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

const oneOffsPath = "/v1/projects/alpha/one-off-tasks"

func convertPath(task string) string { return tasksPath + "/" + task + "/convert" }

// quick creates a TODO one-off in the project.
func (f *planFixture) quick(slug, title string) service.TaskView {
	f.t.Helper()
	w := f.do(http.MethodPost, "/v1/projects/"+slug+"/one-off-tasks",
		`{"title":"`+title+`","description":"d","acceptance_criteria":"c"}`)
	return decoded[service.TaskView](f.t, w, http.StatusCreated)
}

func (f *planFixture) oneOffIDs(query string) []string {
	f.t.Helper()
	var ids []string
	for _, v := range list[service.TaskView](f.identityFixture, oneOffsPath+query).Items {
		ids = append(ids, v.ID)
	}
	return ids
}

// hiddenParents are the display IDs of the initiatives and milestones that hold
// alpha's one-offs.
func (f *planFixture) hiddenParents() (initiatives, milestones []string) {
	f.t.Helper()
	is, err := f.store.ListInitiatives(f.t.Context(),
		store.InitiativeFilter{ProjectID: f.alpha.ID, Implicit: store.ImplicitOnly})
	if err != nil {
		f.t.Fatal(err)
	}
	ms, err := f.store.ListMilestones(f.t.Context(),
		store.MilestoneFilter{ProjectID: f.alpha.ID, Implicit: store.ImplicitOnly})
	if err != nil {
		f.t.Fatal(err)
	}
	for _, i := range is {
		initiatives = append(initiatives, domain.FormatID(domain.KindInitiative, i.ID))
	}
	for _, m := range ms {
		milestones = append(milestones, domain.FormatID(domain.KindMilestone, m.ID))
	}
	return initiatives, milestones
}

func TestCreateOneOffTask(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)

	w := f.do(http.MethodPost, oneOffsPath, `{"title":" Fix ","description":" d ","acceptance_criteria":" c "}`)
	full := decoded[service.TaskView](t, w, http.StatusCreated)
	if !full.OneOff || full.MilestoneID != "" || full.Title != "Fix" || full.Description != "d" ||
		full.AcceptanceCriteria != "c" || full.Status != string(domain.StatusTodo) || full.Position != 1 {
		t.Errorf("created %+v", full)
	}
	f.wantTaskTagged(w, full.ID)

	w = f.do(http.MethodPost, oneOffsPath, `{"title":"Fix"}`)
	bare := decoded[service.TaskView](t, w, http.StatusCreated)
	if !bare.OneOff || bare.MilestoneID != "" || bare.Status != string(domain.StatusProposed) || bare.ID == full.ID {
		t.Errorf("created %+v", bare)
	}
	f.wantTaskTagged(w, bare.ID)
}

func TestListOneOffTasks(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	if empty := list[service.TaskView](f.identityFixture, oneOffsPath); empty.Items == nil || len(empty.Items) != 0 {
		t.Errorf("an empty project lists %+v", empty)
	}
	_, milestone := f.board("alpha")
	var want []string
	for i := range 3 {
		want = append(want, f.quick("alpha", "Fix "+strconv.Itoa(i)).ID)
		f.ready("alpha", milestone, "Planned "+strconv.Itoa(i))
	}
	elsewhere := f.quick("beta", "Elsewhere").ID
	decoded[service.TaskView](t,
		f.do(http.MethodPost, tasksPath+"/"+want[0]+"/notes", `{"body":"Seen"}`), http.StatusCreated)

	for _, query := range []string{"", "?include_archived=true", "?include_archived=false"} {
		if got := f.oneOffIDs(query); !slices.Equal(got, want) {
			t.Errorf("list %q = %v, want %v without %s", query, got, want, elsewhere)
		}
	}
	for _, v := range list[service.TaskView](f.identityFixture, oneOffsPath).Items {
		if !v.OneOff || v.MilestoneID != "" || v.Notes != nil {
			t.Errorf("listed %+v", v)
		}
	}
	id := func(v service.TaskView) string { return v.ID }
	for _, limit := range []int{1, 2, 3, 500} {
		if got := walk(f.identityFixture, oneOffsPath, limit, id); !slices.Equal(got, want) {
			t.Errorf("limit %d: %v, want %v", limit, got, want)
		}
	}
	other := list[service.TaskView](f.identityFixture, tasksPath+"?limit=1")
	for _, query := range []string{
		"?limit=0", "?limit=501", "?limit=x", "?cursor=%21", "?cursor=" + other.NextCursor,
		"?include_archived=yes", "?initiative_id=I-1", "?limit=1&limit=2",
	} {
		wantError(t, f.do(http.MethodGet, oneOffsPath+query, ""), http.StatusBadRequest, codeInvalid)
	}
}

func TestCreatedOneOffThroughTaskRoutes(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	id := f.quick("alpha", "Fix").ID
	one := tasksPath + "/" + id

	if listed := f.taskIDs(""); !slices.Equal(listed, []string{id}) {
		t.Errorf("tasks = %v, want %s", listed, id)
	}
	w := f.do(http.MethodPatch, one, `{"title":"Repair"}`)
	if v := decoded[service.TaskView](t, w, http.StatusOK); v.Title != "Repair" || !v.OneOff || v.MilestoneID != "" {
		t.Errorf("updated to %+v", v)
	}
	f.wantTaskTagged(w, id)
	noted := decoded[service.TaskView](t, f.do(http.MethodPost, one+"/notes", `{"body":"Seen"}`), http.StatusCreated)
	if len(noted.Notes) != 1 {
		t.Fatalf("noted %+v", noted)
	}
	decoded[service.DeleteView](t, f.do(http.MethodDelete, notesPath+"/"+noted.Notes[0].ID, ""), http.StatusOK)
	if v := f.move(id, domain.StatusInProgress, domain.StatusDone); v.Status != string(domain.StatusDone) || !v.OneOff {
		t.Errorf("moved to %+v", v)
	}

	wantError(t, f.do(http.MethodDelete, one, ""), http.StatusConflict, codeNeedsForce)
	preview := decoded[service.DeleteView](t, f.do(http.MethodDelete, one+"?force=true&dry_run=true", ""), http.StatusOK)
	f.getTask(id)
	gone := decoded[service.DeleteView](t, f.do(http.MethodDelete, one+"?force=true", ""), http.StatusOK)
	if gone.ID != id || asJSON(t, gone) != asJSON(t, preview) {
		t.Errorf("deleted %+v, previewed %+v", gone, preview)
	}
	wantError(t, f.do(http.MethodGet, one, ""), http.StatusNotFound, codeNotFound)
	if initiatives, milestones := f.hiddenParents(); len(initiatives)+len(milestones) != 0 {
		t.Errorf("the delete left %v and %v", initiatives, milestones)
	}
	if got := f.oneOffIDs(""); len(got) != 0 {
		t.Errorf("one-offs = %v", got)
	}
}

func TestConvertOneOffTask(t *testing.T) {
	t.Parallel()
	for name, statuses := range map[string][]domain.Status{
		"todo": nil,
		"done": {domain.StatusInProgress, domain.StatusDone},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newPlanFixture(t)
			id := f.quick("alpha", "Fix").ID
			f.move(id, statuses...)
			keep := f.quick("alpha", "Keep").ID
			initiatives, milestones := f.hiddenParents()

			w := f.do(http.MethodPost, convertPath(strings.ToLower(id)), "")
			got := decoded[service.ConvertedOneOff](t, w, http.StatusOK)
			if got.Initiative.ID != initiatives[0] || got.Milestone.ID != milestones[0] ||
				got.Milestone.InitiativeID != got.Initiative.ID || got.Task.ID != id || got.Task.OneOff ||
				got.Task.MilestoneID != got.Milestone.ID {
				t.Errorf("converted %+v", got)
			}
			if w.Header().Get("ETag") != "" {
				t.Errorf("ETag = %q", w.Header().Get("ETag"))
			}
			if read := f.getTask(id); asJSON(t, read) != asJSON(t, got.Task) {
				t.Errorf("a GET sends %+v, the conversion %+v", read, got.Task)
			}
			f.get(got.Initiative.ID)
			f.getMilestone(got.Milestone.ID)
			if listed := f.listed(""); len(listed) != 1 || listed[0].ID != got.Initiative.ID {
				t.Errorf("initiatives = %+v", listed)
			}
			if left := f.oneOffIDs(""); !slices.Equal(left, []string{keep}) {
				t.Errorf("one-offs = %v, want %s", left, keep)
			}
			wantError(t, f.do(http.MethodPost, convertPath(id), ""), http.StatusBadRequest, codeInvalid)
		})
	}
}

func TestOneOffValidation(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	_, milestone := f.board("alpha")
	planned := f.ready("alpha", milestone, "Planned").ID
	id := f.quick("alpha", "Fix").ID
	before := f.taskState()

	for _, body := range []string{
		``, `{}`, `{"title":""}`, `{"title":"  "}`, `{"title":null}`, `{"title":1}`,
		`{"title":"x","description":"d"}`, `{"title":"x","acceptance_criteria":"c"}`,
		`{"title":"x","description":" ","acceptance_criteria":"c"}`,
		`{"title":"x","milestone_id":"` + milestone + `"}`, `{"title":"x"} {}`,
	} {
		wantError(t, f.do(http.MethodPost, oneOffsPath, body), http.StatusBadRequest, codeInvalid)
	}
	for _, w := range []*httptest.ResponseRecorder{
		f.do(http.MethodPost, oneOffsPath+"?dry_run=true", `{"title":"x"}`),
		f.do(http.MethodPost, oneOffsPath, `{"title":"x"}`, ifMatchHeader, "*"),
		f.do(http.MethodPost, convertPath(id), `{"title":"x"}`),
		f.do(http.MethodPost, convertPath(id)+"?dry_run=true", ""),
		f.do(http.MethodPost, convertPath(id), "", ifMatchHeader, "*"),
		f.do(http.MethodPost, convertPath(planned), ""),
		f.do(http.MethodPost, convertPath(milestone), ""),
		f.do(http.MethodPost, convertPath("x"), ""),
	} {
		wantError(t, w, http.StatusBadRequest, codeInvalid)
	}
	if after := f.taskState(); after != before {
		t.Errorf("a refused request changed %s to %s", before, after)
	}
}

func TestOneOffOfAnotherProject(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	elsewhere := f.quick("beta", "Elsewhere").ID
	one := tasksPath + "/" + elsewhere

	for _, c := range []struct{ method, target, body string }{
		{http.MethodPost, convertPath(elsewhere), ""},
		{http.MethodPost, convertPath("T-999"), ""},
		{http.MethodGet, one, ""},
		{http.MethodPatch, one, `{"title":"x"}`},
		{http.MethodDelete, one, ""},
		{http.MethodPost, one + "/status", `{"status":"CANCELLED"}`},
		{http.MethodPost, one + "/notes", `{"body":"x"}`},
	} {
		wantError(t, f.do(c.method, c.target, c.body), http.StatusNotFound, codeNotFound)
	}
	if got := f.oneOffIDs(""); len(got) != 0 {
		t.Errorf("alpha lists %v", got)
	}
	v := decoded[service.TaskView](t, f.do(http.MethodGet, "/v1/projects/beta/tasks/"+elsewhere, ""), http.StatusOK)
	if !v.OneOff || v.Title != "Elsewhere" || v.Status != string(domain.StatusTodo) || len(v.Notes) != 0 {
		t.Errorf("beta's one-off = %+v", v)
	}
}

func TestOneOffAccess(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	id := f.quick("alpha", "Fix").ID
	before := f.taskState()

	if w := f.send(f.readerSecret, http.MethodGet, oneOffsPath, ""); w.Code != http.StatusOK {
		t.Errorf("GET with a read grant: %d %s", w.Code, w.Body)
	}
	wantError(t, f.send(f.readerSecret, http.MethodPost, oneOffsPath, `{"title":"x"}`),
		http.StatusForbidden, codeForbidden)
	wantError(t, f.send(f.readerSecret, http.MethodPost, convertPath(id), ""), http.StatusForbidden, codeForbidden)
	wantError(t, f.send(f.readerSecret, http.MethodGet, "/v1/projects/beta/one-off-tasks", ""),
		http.StatusNotFound, codeNotFound)
	wantError(t, f.send("", http.MethodGet, oneOffsPath, ""), http.StatusUnauthorized, codeUnauthenticated)
	if after := f.taskState(); after != before {
		t.Errorf("a refused request changed %s to %s", before, after)
	}
}

func TestOneOffParentsAreNotFound(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	_, real := f.board("alpha")
	f.quick("alpha", "Fix")
	initiatives, milestones := f.hiddenParents()
	initiative, milestone := initiatives[0], milestones[0]
	i, m := initiativesPath+"/"+initiative, milestonesPath+"/"+milestone
	before := f.taskState()

	for _, c := range []struct{ method, target, body string }{
		{http.MethodGet, i, ""},
		{http.MethodPatch, i, `{"title":"x"}`},
		{http.MethodDelete, i + "?force=true", ""},
		{http.MethodDelete, i + "?dry_run=true", ""},
		{http.MethodPost, i + "/archive", `{}`},
		{http.MethodPost, i + "/unarchive", ""},
		{http.MethodGet, m, ""},
		{http.MethodPatch, m, `{"title":"x"}`},
		{http.MethodDelete, m + "?force=true", ""},
		{http.MethodDelete, m + "?dry_run=true", ""},
		{http.MethodGet, m + "/next-task", ""},
		{http.MethodGet, milestonesPath + "?initiative_id=" + initiative, ""},
		{http.MethodGet, statusPath + "?initiative_id=" + initiative, ""},
		{http.MethodGet, tasksPath + "?initiative_id=" + initiative, ""},
		{http.MethodGet, tasksPath + "?milestone_id=" + milestone, ""},
		{http.MethodPost, milestonesPath, `{"initiative_id":"` + initiative + `","title":"x"}`},
		{http.MethodPost, tasksPath, `{"milestone_id":"` + milestone + `","title":"x"}`},
	} {
		t.Run(c.method+" "+c.target, func(t *testing.T) {
			wantError(t, f.do(c.method, c.target, c.body), http.StatusNotFound, codeNotFound)
		})
	}
	wantError(t, f.do(http.MethodPatch, milestonesPath+"/"+real, `{"depends_on":["`+milestone+`"]}`),
		http.StatusBadRequest, codeInvalid)
	if after := f.taskState(); after != before {
		t.Errorf("a refused request changed %s to %s", before, after)
	}
}

func TestOneOffResponsesHideTheParents(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	shop, cart := f.board("alpha")
	planned := f.ready("alpha", cart, "Planned").ID

	var seen []string
	call := func(status int, method, target, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := f.do(method, target, body)
		if w.Code != status {
			t.Fatalf("%s %s: %d %s, want %d", method, target, w.Code, w.Body, status)
		}
		seen = append(seen, method+" "+target+": "+w.Body.String())
		return w
	}

	const full = `{"title":"Shop","description":"d","acceptance_criteria":"c"}`
	id := decoded[service.TaskView](t, call(http.StatusCreated, http.MethodPost, oneOffsPath, full), http.StatusCreated).ID
	doomed := decoded[service.TaskView](t,
		call(http.StatusCreated, http.MethodPost, oneOffsPath, `{"title":"Cart"}`), http.StatusCreated).ID
	initiatives, milestones := f.hiddenParents()

	one := tasksPath + "/" + id
	call(http.StatusBadRequest, http.MethodPost, oneOffsPath, `{"title":"x","description":"d"}`)
	call(http.StatusOK, http.MethodGet, oneOffsPath, "")
	call(http.StatusOK, http.MethodGet, one, "")
	call(http.StatusOK, http.MethodPatch, one, `{"title":"Repair"}`)
	call(http.StatusOK, http.MethodPost, one+"/status", `{"status":"IN_PROGRESS"}`)
	call(http.StatusBadRequest, http.MethodPost, one+"/status", `{"status":"BLOCKED"}`)
	call(http.StatusConflict, http.MethodPost, one+"/status", `{"status":"CANCELLED"}`)
	call(http.StatusCreated, http.MethodPost, one+"/notes", `{"body":"Seen"}`)
	call(http.StatusConflict, http.MethodDelete, one, "")
	call(http.StatusOK, http.MethodDelete, tasksPath+"/"+doomed+"?dry_run=true", "")
	call(http.StatusOK, http.MethodDelete, tasksPath+"/"+doomed, "")
	call(http.StatusNotFound, http.MethodPost, convertPath(doomed), "")
	call(http.StatusBadRequest, http.MethodPost, convertPath(planned), "")
	call(http.StatusOK, http.MethodGet, tasksPath, "")
	call(http.StatusOK, http.MethodGet, initiativesPath+"?include_archived=true", "")
	call(http.StatusOK, http.MethodGet, milestonesPath+"?include_archived=true", "")
	call(http.StatusOK, http.MethodGet, statusPath+"?include_archived=true", "")
	call(http.StatusOK, http.MethodGet, statusPath+"?initiative_id="+shop, "")

	var numbers []string
	for _, hidden := range slices.Concat(initiatives, milestones) {
		kind := "initiative"
		if strings.HasPrefix(hidden, "M-") {
			kind = "milestone"
		}
		numbers = append(numbers, hidden, kind+" "+bareID(hidden))
	}
	shown := regexp.MustCompile(`\b(?:` + strings.Join(numbers, "|") + `)\b`)
	for _, response := range seen {
		if found := shown.FindString(response); found != "" {
			t.Errorf("%s is shown by %s", found, response)
		}
	}

	w := call(http.StatusOK, http.MethodPost, convertPath(id), "")
	if !shown.MatchString(w.Body.String()) {
		t.Errorf("the scan finds no parent in the conversion: %s", w.Body)
	}
}
