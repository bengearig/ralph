package api

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

const (
	tasksPath = "/v1/projects/alpha/tasks"
	notesPath = "/v1/projects/alpha/notes"
)

func nextTaskPath(milestone string) string { return milestonesPath + "/" + milestone + "/next-task" }

// board creates an initiative with one milestone in the project.
func (f *planFixture) board(slug string) (initiative, milestone string) {
	f.t.Helper()
	initiative = f.initiative(slug, "Shop").ID
	return initiative, f.createMilestone(slug, initiative, "Cart").ID
}

// ready creates a task that has what TODO requires.
func (f *planFixture) ready(slug, milestone, title string) service.TaskView {
	f.t.Helper()
	w := f.do(http.MethodPost, "/v1/projects/"+slug+"/tasks",
		`{"milestone_id":"`+milestone+`","title":"`+title+`","description":"d","acceptance_criteria":"c"}`)
	return decoded[service.TaskView](f.t, w, http.StatusCreated)
}

func (f *planFixture) getTask(id string) service.TaskView {
	f.t.Helper()
	return decoded[service.TaskView](f.t, f.do(http.MethodGet, tasksPath+"/"+id, ""), http.StatusOK)
}

// move walks the task through the statuses, giving each a reason.
func (f *planFixture) move(id string, statuses ...domain.Status) service.TaskView {
	f.t.Helper()
	var v service.TaskView
	for _, status := range statuses {
		w := f.do(http.MethodPost, tasksPath+"/"+id+"/status", `{"status":"`+string(status)+`","reason":"why"}`)
		v = decoded[service.TaskView](f.t, w, http.StatusOK)
	}
	return v
}

func (f *planFixture) taskIDs(query string) []string {
	f.t.Helper()
	var ids []string
	for _, v := range list[service.TaskView](f.identityFixture, tasksPath+query).Items {
		ids = append(ids, v.ID)
	}
	return ids
}

// taskState is every task of alpha with its notes, to tell that nothing changed.
func (f *planFixture) taskState() string {
	f.t.Helper()
	var out strings.Builder
	for _, id := range f.taskIDs("?include_archived=true&limit=500") {
		out.WriteString(f.do(http.MethodGet, tasksPath+"/"+id, "").Body.String())
	}
	return out.String()
}

// wantTaskTagged checks that w sends what a GET of the task does, with its tag.
func (f *planFixture) wantTaskTagged(w *httptest.ResponseRecorder, id string) {
	f.t.Helper()
	read := f.do(http.MethodGet, tasksPath+"/"+id, "")
	if tag := w.Header().Get("ETag"); tag == "" || tag != read.Header().Get("ETag") || tag != entityTag(read.Body.Bytes()) {
		f.t.Errorf("ETag = %q, a GET sends %q", tag, read.Header().Get("ETag"))
	}
	if w.Body.String() != read.Body.String() {
		f.t.Errorf("body = %s, a GET sends %s", w.Body, read.Body)
	}
}

func bareID(id string) string {
	_, n, _ := strings.Cut(id, "-")
	return n
}

func TestCreateAndGetTask(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	_, milestone := f.board("alpha")

	w := f.do(http.MethodPost, tasksPath,
		`{"milestone_id":"`+strings.ToLower(milestone)+`","title":" Add ","description":" d ","acceptance_criteria":" c "}`)
	first := decoded[service.TaskView](t, w, http.StatusCreated)
	if first.MilestoneID != milestone || first.Title != "Add" || first.Description != "d" ||
		first.AcceptanceCriteria != "c" || first.Status != string(domain.StatusProposed) || first.Position != 1 ||
		first.OneOff || first.Notes != nil || !strings.HasPrefix(first.ID, "T-") ||
		!slices.Equal(first.AllowedNext, []string{"TODO", "CANCELLED"}) {
		t.Errorf("created %+v", first)
	}
	f.wantTaskTagged(w, first.ID)

	w = f.do(http.MethodPost, tasksPath, `{"milestone_id":`+bareID(milestone)+`,"title":"Pay","position":7}`)
	second := decoded[service.TaskView](t, w, http.StatusCreated)
	if second.Position != 7 || second.Description != "" || second.AcceptanceCriteria != "" {
		t.Errorf("created %+v", second)
	}
	f.wantTaskTagged(w, second.ID)

	for _, id := range []string{first.ID, strings.ToLower(first.ID), bareID(first.ID)} {
		if v := f.getTask(id); !reflect.DeepEqual(v, first) {
			t.Errorf("GET %s = %+v, want %+v", id, v, first)
		}
	}
}

func TestUpdateTask(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	_, milestone := f.board("alpha")
	id := f.ready("alpha", milestone, "Add").ID

	patch := func(body string) service.TaskView {
		t.Helper()
		w := f.do(http.MethodPatch, tasksPath+"/"+id, body)
		v := decoded[service.TaskView](t, w, http.StatusOK)
		f.wantTaskTagged(w, id)
		return v
	}

	got := patch(`{"title":" New ","description":"d2","acceptance_criteria":"c2","position":4}`)
	if got.Title != "New" || got.Description != "d2" || got.AcceptanceCriteria != "c2" || got.Position != 4 {
		t.Errorf("updated to %+v", got)
	}
	got = patch(`{"title":null,"description":null,"acceptance_criteria":null,"position":null}`)
	if got.Title != "New" || got.Description != "d2" || got.AcceptanceCriteria != "c2" || got.Position != 4 {
		t.Errorf("nulls changed it to %+v", got)
	}
	got = patch(`{"description":"","acceptance_criteria":""}`)
	if got.Description != "" || got.AcceptanceCriteria != "" {
		t.Errorf("cleared to %+v", got)
	}

	patch(`{"description":"d","acceptance_criteria":"c"}`)
	number, err := domain.ParseID(domain.KindTask, id)
	if err != nil {
		t.Fatal(err)
	}
	row, err := f.store.GetTask(t.Context(), number)
	if err != nil {
		t.Fatal(err)
	}
	tag := f.do(http.MethodGet, tasksPath+"/"+id, "").Header().Get("ETag")
	for _, body := range []string{`{}`, `{"title":" New ","description":"d"}`} {
		w := f.do(http.MethodPatch, tasksPath+"/"+id, body)
		decoded[service.TaskView](t, w, http.StatusOK)
		if next := w.Header().Get("ETag"); tag == "" || next != tag {
			t.Errorf("PATCH %s: ETag %q, was %q", body, next, tag)
		}
	}
	// The tag has the time to the second only.
	if after, err := f.store.GetTask(t.Context(), number); err != nil || !after.UpdatedAt.Equal(row.UpdatedAt) {
		t.Errorf("updated_at moved from %v to %v, %v", row.UpdatedAt, after.UpdatedAt, err)
	}
	f.move(id, domain.StatusTodo)
	before := f.taskState()
	for _, body := range []string{`{"description":""}`, `{"acceptance_criteria":" "}`} {
		wantError(t, f.do(http.MethodPatch, tasksPath+"/"+id, body), http.StatusBadRequest, codeInvalid)
	}
	if after := f.taskState(); after != before {
		t.Errorf("a refused request changed %s to %s", before, after)
	}
	for _, end := range []domain.Status{domain.StatusInProgress, domain.StatusDone} {
		f.move(id, end)
	}
	wantError(t, f.do(http.MethodPatch, tasksPath+"/"+id, `{"title":"Late"}`), http.StatusBadRequest, codeInvalid)
}

func TestListTasks(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	shop, cart := f.board("alpha")
	pay := f.createMilestone("alpha", shop, "Pay").ID
	docs := f.initiative("alpha", "Docs").ID
	manual := f.createMilestone("alpha", docs, "Manual").ID

	a := f.ready("alpha", cart, "A").ID
	b := f.ready("alpha", cart, "B").ID
	c := f.ready("alpha", pay, "C").ID
	d := f.ready("alpha", manual, "D").ID
	f.move(b, domain.StatusTodo)
	f.move(c, domain.StatusCancelled)
	_, elsewhere := f.board("beta")
	f.ready("beta", elsewhere, "E")

	for query, want := range map[string][]string{
		"":                                         {a, b, c, d},
		"?initiative_id=" + shop:                   {a, b, c},
		"?initiative_id=" + docs:                   {d},
		"?milestone_id=" + cart:                    {a, b},
		"?milestone_id=" + bareID(pay):             {c},
		"?statuses=TODO":                           {b},
		"?statuses=todo&statuses=CANCELLED":        {b, c},
		"?statuses=DONE":                           nil,
		"?statuses=PROPOSED&initiative_id=" + shop: {a},
		"?initiative_id=" + docs + "&milestone_id=" + cart: nil,
		"?include_archived=true":                           {a, b, c, d},
	} {
		if got := f.taskIDs(query); !slices.Equal(got, want) {
			t.Errorf("list %q = %v, want %v", query, got, want)
		}
	}
	for _, v := range list[service.TaskView](f.identityFixture, tasksPath).Items {
		if v.Notes != nil {
			t.Errorf("%s is listed with notes %v", v.ID, v.Notes)
		}
	}
}

func TestTaskPaging(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	shop, cart := f.board("alpha")
	_, other := f.board("alpha")
	var all, todo, carted []string
	for i := range 4 {
		v := f.ready("alpha", cart, "C"+strconv.Itoa(i))
		carted = append(carted, v.ID)
		if i%2 == 0 {
			f.move(v.ID, domain.StatusTodo)
			todo = append(todo, v.ID)
		}
	}
	all = append(all, carted...)
	for i := range 3 {
		all = append(all, f.ready("alpha", other, "O"+strconv.Itoa(i)).ID)
	}
	id := func(v service.TaskView) string { return v.ID }

	for _, limit := range []int{1, 2, 4, 7, 500} {
		for query, want := range map[string][]string{
			"": all, "?milestone_id=" + cart: carted, "?initiative_id=" + shop: carted,
			"?statuses=TODO": todo, "?statuses=TODO&statuses=PROPOSED": all,
		} {
			if got := walk(f.identityFixture, tasksPath+query, limit, id); !slices.Equal(got, want) {
				t.Errorf("limit %d of %q: %v, want %v", limit, query, got, want)
			}
		}
	}
	first := list[service.TaskView](f.identityFixture, tasksPath+"?limit=1")
	wantError(t, f.do(http.MethodGet, tasksPath+"?milestone_id="+other+"&cursor="+first.NextCursor, ""),
		http.StatusBadRequest, codeInvalid)
}

func TestNextTask(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	_, milestone := f.board("alpha")
	target := nextTaskPath(milestone)
	none := func() {
		t.Helper()
		wantError(t, f.do(http.MethodGet, target, ""), http.StatusNotFound, codeNotFound)
	}
	next := func(want string) {
		t.Helper()
		w := f.do(http.MethodGet, target, "")
		if got := decoded[service.TaskView](t, w, http.StatusOK); got.ID != want {
			t.Errorf("next = %s, want %s", got.ID, want)
		}
		f.wantTaskTagged(w, want)
		id, err := domain.ParseID(domain.KindMilestone, milestone)
		if err != nil {
			t.Fatal(err)
		}
		v, err := f.svc(f.alpha).NextTask(t.Context(), id)
		if err != nil || v == nil || v.ID != want {
			t.Errorf("the service chooses %+v, %v", v, err)
		}
	}

	none()
	a := f.ready("alpha", milestone, "A").ID
	b := f.ready("alpha", milestone, "B").ID
	c := f.ready("alpha", milestone, "C").ID
	none()
	f.move(b, domain.StatusTodo)
	f.move(c, domain.StatusTodo)
	next(b)
	decoded[service.TaskView](t, f.do(http.MethodPatch, tasksPath+"/"+c, `{"position":1}`), http.StatusOK)
	next(c)
	f.move(b, domain.StatusInProgress)
	next(b)
	f.move(b, domain.StatusBlocked)
	next(c)
	f.move(c, domain.StatusCancelled)
	f.move(a, domain.StatusTodo, domain.StatusInProgress, domain.StatusDone)
	none()
}

func TestTaskTransitions(t *testing.T) {
	t.Parallel()
	const (
		proposed, todo, doing = domain.StatusProposed, domain.StatusTodo, domain.StatusInProgress
		blocked, cancelled    = domain.StatusBlocked, domain.StatusCancelled
		done                  = domain.StatusDone
	)
	states := map[domain.Status]struct{ reach, allowed []domain.Status }{
		proposed:  {nil, []domain.Status{todo, cancelled}},
		todo:      {[]domain.Status{todo}, []domain.Status{doing, proposed, cancelled}},
		doing:     {[]domain.Status{todo, doing}, []domain.Status{done, todo, blocked, proposed}},
		blocked:   {[]domain.Status{todo, doing, blocked}, []domain.Status{todo, proposed, cancelled}},
		cancelled: {[]domain.Status{cancelled}, nil},
		done:      {[]domain.Status{todo, doing, done}, nil},
	}
	for from, state := range states {
		t.Run(string(from), func(t *testing.T) {
			t.Parallel()
			f := newPlanFixture(t)
			_, milestone := f.board("alpha")
			for _, to := range domain.Statuses() {
				id := f.ready("alpha", milestone, "A").ID
				f.move(id, state.reach...)
				body := `{"status":"` + string(to) + `","reason":"why"}`
				if slices.Contains(state.allowed, to) {
					w := f.do(http.MethodPost, tasksPath+"/"+id+"/status", body)
					got := decoded[service.TaskView](t, w, http.StatusOK)
					if got.Status != string(to) || w.Header().Get("ETag") != "" {
						t.Errorf("%s to %s: %+v, ETag %q", from, to, got, w.Header().Get("ETag"))
					}
					if read := f.getTask(id); !reflect.DeepEqual(read, got) {
						t.Errorf("%s to %s answered %+v, a GET %+v", from, to, got, read)
					}
					continue
				}
				before := f.getTask(id)
				wantError(t, f.do(http.MethodPost, tasksPath+"/"+id+"/status", body),
					http.StatusConflict, codeInvalidTransition)
				if after := f.getTask(id); !reflect.DeepEqual(after, before) {
					t.Errorf("%s to %s changed %+v to %+v", from, to, before, after)
				}
			}
		})
	}
}

func TestTaskTransitionRequirements(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	_, milestone := f.board("alpha")
	for name, fields := range map[string]string{
		"neither":           ``,
		"no criteria":       `,"description":"d"`,
		"no description":    `,"acceptance_criteria":"c"`,
		"blank description": `,"description":" ","acceptance_criteria":"c"`,
	} {
		w := f.do(http.MethodPost, tasksPath, `{"milestone_id":"`+milestone+`","title":"A"`+fields+`}`)
		target := tasksPath + "/" + decoded[service.TaskView](t, w, http.StatusCreated).ID + "/status"
		detail := wantError(t, f.do(http.MethodPost, target, `{"status":"TODO"}`), http.StatusBadRequest, codeInvalid)
		if !strings.Contains(detail.Message, "not articulated enough") {
			t.Errorf("%s: message = %q", name, detail.Message)
		}
	}

	id := f.ready("alpha", milestone, "B").ID
	f.move(id, domain.StatusTodo, domain.StatusInProgress)
	before := f.taskState()
	for _, body := range []string{`{"status":"BLOCKED"}`, `{"status":"BLOCKED","reason":"  "}`} {
		wantError(t, f.do(http.MethodPost, tasksPath+"/"+id+"/status", body), http.StatusBadRequest, codeInvalid)
	}
	if after := f.taskState(); after != before {
		t.Errorf("a refused request changed %s to %s", before, after)
	}
	w := f.do(http.MethodPost, tasksPath+"/"+id+"/status", `{"status":"blocked","reason":" no access "}`)
	got := decoded[service.TaskView](t, w, http.StatusOK)
	if got.BlockedReason != "no access" || got.Notes[len(got.Notes)-1].Kind != string(domain.NoteKickback) {
		t.Errorf("blocked %+v", got)
	}
}

func TestTaskStallThreshold(t *testing.T) {
	t.Parallel()
	for _, threshold := range []int{0, 2, 3} {
		t.Run(strconv.Itoa(threshold), func(t *testing.T) {
			t.Parallel()
			f := newPlanFixture(t)
			cfg := defaultConfig(t)
			cfg.Loop.StallThreshold = threshold
			f.server.services = appservice.NewFactory(f.store, cfg, nil)
			_, milestone := f.board("alpha")
			id := f.ready("alpha", milestone, "A").ID
			f.move(id, domain.StatusTodo)

			for failure := 1; failure <= 4; failure++ {
				got := f.move(id, domain.StatusInProgress, domain.StatusTodo)
				want := domain.StatusTodo
				if failure == threshold {
					want = domain.StatusBlocked
				}
				if got.Status != string(want) || got.FailureCount != failure {
					t.Fatalf("failure %d: %s with %d failures, want %s", failure, got.Status, got.FailureCount, want)
				}
				if want == domain.StatusBlocked {
					if !strings.HasPrefix(got.BlockedReason, "Stall Statute") {
						t.Errorf("blocked_reason = %q", got.BlockedReason)
					}
					return
				}
			}
		})
	}
}

func TestTaskNotes(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	_, milestone := f.board("alpha")
	id := f.ready("alpha", milestone, "A").ID
	target := tasksPath + "/" + id + "/notes"

	var got service.TaskView
	for _, body := range []string{
		`{"body":" first "}`, `{"body":"second","kind":null}`,
		`{"body":"third","kind":"iteration"}`, `{"body":"fourth","kind":"KICKBACK"}`, `{"body":"fifth","kind":"NOTE"}`,
		`{"body":"sixth","kind":"SUGGESTION"}`,
	} {
		w := f.do(http.MethodPost, target, body)
		got = decoded[service.TaskView](t, w, http.StatusCreated)
		if tag := w.Header().Get("ETag"); tag != "" {
			t.Errorf("ETag = %q", tag)
		}
	}
	var notes []string
	for _, n := range got.Notes {
		notes = append(notes, n.Kind+" "+n.Body)
	}
	want := []string{"NOTE first", "NOTE second", "ITERATION third", "KICKBACK fourth", "NOTE fifth", "SUGGESTION sixth"}
	if !slices.Equal(notes, want) {
		t.Errorf("notes = %v, want %v", notes, want)
	}
	if read := f.getTask(id); !reflect.DeepEqual(read, got) {
		t.Errorf("a GET sends %+v, want %+v", read, got)
	}

	note := got.Notes[0].ID
	wantView := service.DeleteView{ID: note, Kind: "note", Deleted: map[string]int{"notes": 1}}
	before := f.taskState()
	preview := decoded[service.DeleteView](t,
		f.do(http.MethodDelete, notesPath+"/"+note+"?dry_run=true", ""), http.StatusOK)
	if !reflect.DeepEqual(preview, wantView) || f.taskState() != before {
		t.Errorf("dry run = %+v, want %+v and nothing changed", preview, wantView)
	}
	deleted := decoded[service.DeleteView](t,
		f.do(http.MethodDelete, notesPath+"/"+strings.ToLower(note), ""), http.StatusOK)
	if !reflect.DeepEqual(deleted, wantView) {
		t.Errorf("delete = %+v, want %+v", deleted, wantView)
	}
	if left := f.getTask(id).Notes; len(left) != len(want)-1 || left[0].Body != "second" {
		t.Errorf("notes = %+v", left)
	}
	wantError(t, f.do(http.MethodDelete, notesPath+"/"+note, ""), http.StatusNotFound, codeNotFound)
}

func TestDeleteTask(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	_, milestone := f.board("alpha")
	idle := f.ready("alpha", milestone, "A").ID
	doing := f.ready("alpha", milestone, "B").ID
	done := f.ready("alpha", milestone, "C").ID
	f.move(doing, domain.StatusTodo, domain.StatusInProgress)
	f.move(done, domain.StatusTodo, domain.StatusInProgress, domain.StatusDone)
	before := f.taskState()

	for _, id := range []string{doing, done} {
		for _, query := range []string{"", "?force=false", "?dry_run=true"} {
			wantError(t, f.do(http.MethodDelete, tasksPath+"/"+id+query, ""), http.StatusConflict, codeNeedsForce)
		}
	}
	for _, id := range []string{idle, doing, done} {
		want := service.DeleteView{ID: id, Kind: "task", Deleted: map[string]int{"tasks": 1}}
		if n := len(f.getTask(id).Notes); n > 0 {
			want.Deleted["notes"] = n
		}
		preview := decoded[service.DeleteView](t,
			f.do(http.MethodDelete, tasksPath+"/"+id+"?dry_run=true&force=true", ""), http.StatusOK)
		if !reflect.DeepEqual(preview, want) {
			t.Errorf("dry run = %+v, want %+v", preview, want)
		}
	}
	if after := f.taskState(); after != before {
		t.Errorf("a dry run or a refusal changed %s to %s", before, after)
	}

	decoded[service.DeleteView](t, f.do(http.MethodDelete, tasksPath+"/"+idle, ""), http.StatusOK)
	for _, id := range []string{doing, done} {
		decoded[service.DeleteView](t, f.do(http.MethodDelete, tasksPath+"/"+id+"?force=true", ""), http.StatusOK)
	}
	if left := f.taskIDs(""); left != nil {
		t.Errorf("left %v", left)
	}
}

func TestTaskValidation(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	_, milestone := f.board("alpha")
	id := f.ready("alpha", milestone, "A").ID
	one := tasksPath + "/" + id
	note := decoded[service.TaskView](t, f.do(http.MethodPost, one+"/notes", `{"body":"n"}`), http.StatusCreated).Notes[0].ID
	oneNote := notesPath + "/" + note
	next := nextTaskPath(milestone)
	before := f.taskState()
	with := func(fields string) string { return `{"milestone_id":"` + milestone + `","title":"x",` + fields + `}` }

	type call struct{ method, target, body string }
	calls := map[string]call{
		"list limit":                   {http.MethodGet, tasksPath + "?limit=0", ""},
		"list cursor of another list":  {http.MethodGet, tasksPath + "?cursor=" + base64.RawURLEncoding.EncodeToString([]byte("milestones\x00"+id)), ""},
		"list include_archived":        {http.MethodGet, tasksPath + "?include_archived=yes", ""},
		"list unknown status":          {http.MethodGet, tasksPath + "?statuses=OPEN", ""},
		"list empty status":            {http.MethodGet, tasksPath + "?statuses=", ""},
		"list one bad status":          {http.MethodGet, tasksPath + "?statuses=TODO&statuses=x", ""},
		"list empty initiative_id":     {http.MethodGet, tasksPath + "?initiative_id=", ""},
		"list wrong initiative prefix": {http.MethodGet, tasksPath + "?initiative_id=M-1", ""},
		"list wrong milestone prefix":  {http.MethodGet, tasksPath + "?milestone_id=I-1", ""},
		"list repeated milestone_id":   {http.MethodGet, tasksPath + "?milestone_id=1&milestone_id=1", ""},
		"list unknown parameter":       {http.MethodGet, tasksPath + "?status=TODO", ""},
		"list with a body":             {http.MethodGet, tasksPath, `{}`},
		"create without a body":        {http.MethodPost, tasksPath, ""},
		"create without a milestone":   {http.MethodPost, tasksPath, `{"title":"x"}`},
		"create with a wrong prefix":   {http.MethodPost, tasksPath, `{"milestone_id":"I-1","title":"x"}`},
		"create without a title":       {http.MethodPost, tasksPath, `{"milestone_id":"` + milestone + `"}`},
		"create with a blank title":    {http.MethodPost, tasksPath, `{"milestone_id":"` + milestone + `","title":" "}`},
		"create with a negative place": {http.MethodPost, tasksPath, with(`"position":-1`)},
		"create with a status":         {http.MethodPost, tasksPath, with(`"status":"TODO"`)},
		"get with a parameter":         {http.MethodGet, one + "?include_archived=true", ""},
		"next with a parameter":        {http.MethodGet, next + "?include_archived=true", ""},
		"next with a body":             {http.MethodGet, next, `{}`},
		"next of a task ID":            {http.MethodGet, nextTaskPath(id), ""},
		"patch without a body":         {http.MethodPatch, one, ""},
		"patch to a blank title":       {http.MethodPatch, one, `{"title":" "}`},
		"patch to position zero":       {http.MethodPatch, one, `{"position":0}`},
		"patch of the status":          {http.MethodPatch, one, `{"status":"TODO"}`},
		"patch of the milestone":       {http.MethodPatch, one, `{"milestone_id":"M-1"}`},
		"patch of the commit":          {http.MethodPatch, one, `{"commit":"abc"}`},
		"status without a body":        {http.MethodPost, one + "/status", ""},
		"status without a status":      {http.MethodPost, one + "/status", `{"reason":"r"}`},
		"status unknown":               {http.MethodPost, one + "/status", `{"status":"OPEN"}`},
		"status with a parameter":      {http.MethodPost, one + "/status?force=true", `{"status":"TODO"}`},
		"note without a body field":    {http.MethodPost, one + "/notes", `{"kind":"NOTE"}`},
		"note with a blank body":       {http.MethodPost, one + "/notes", `{"body":" "}`},
		"note with an unknown kind":    {http.MethodPost, one + "/notes", `{"body":"x","kind":"MEMO"}`},
		"note with an empty kind":      {http.MethodPost, one + "/notes", `{"body":"x","kind":""}`},
		"delete force":                 {http.MethodDelete, one + "?force=yes", ""},
		"delete dry_run":               {http.MethodDelete, one + "?dry_run=", ""},
		"delete with a body":           {http.MethodDelete, one, `{}`},
		"delete a note with force":     {http.MethodDelete, oneNote + "?force=true", ""},
		"delete a note dry_run":        {http.MethodDelete, oneNote + "?dry_run=1", ""},
		"delete a note with a body":    {http.MethodDelete, oneNote, `{}`},
		"delete a note by a task ID":   {http.MethodDelete, notesPath + "/" + id, ""},
	}
	for _, bad := range []string{"M-" + bareID(id), "x", "0", "-1", "T-"} {
		target := tasksPath + "/" + bad
		calls["get "+bad] = call{http.MethodGet, target, ""}
		calls["patch "+bad] = call{http.MethodPatch, target, `{}`}
		calls["delete "+bad] = call{http.MethodDelete, target, ""}
		calls["status "+bad] = call{http.MethodPost, target + "/status", `{"status":"TODO"}`}
		calls["note "+bad] = call{http.MethodPost, target + "/notes", `{"body":"x"}`}
	}
	for name, c := range calls {
		t.Run(name, func(t *testing.T) {
			wantError(t, f.do(c.method, c.target, c.body), http.StatusBadRequest, codeInvalid)
		})
	}
	for _, c := range []call{
		{http.MethodGet, tasksPath, ""},
		{http.MethodPost, tasksPath, with(`"position":2`)},
		{http.MethodGet, one, ""},
		{http.MethodGet, next, ""},
		{http.MethodPost, one + "/status", `{"status":"TODO"}`},
		{http.MethodPost, one + "/notes", `{"body":"x"}`},
		{http.MethodDelete, oneNote, ""},
	} {
		wantError(t, f.do(c.method, c.target, c.body, ifMatchHeader, "*"), http.StatusBadRequest, codeInvalid)
	}
	if after := f.taskState(); after != before {
		t.Errorf("a refused request changed %s to %s", before, after)
	}
}

func TestTaskNotFound(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	_, milestone := f.board("alpha")
	otherInitiative, otherMilestone := f.board("beta")
	other := f.ready("beta", otherMilestone, "E")
	w := f.do(http.MethodPost, "/v1/projects/beta/tasks/"+other.ID+"/notes", `{"body":"theirs"}`)
	other = decoded[service.TaskView](t, w, http.StatusCreated)
	decoded[service.TaskView](t, f.do(http.MethodPost, "/v1/projects/beta/tasks/"+other.ID+"/status",
		`{"status":"TODO"}`), http.StatusOK)
	other = decoded[service.TaskView](t,
		f.do(http.MethodGet, "/v1/projects/beta/tasks/"+other.ID, ""), http.StatusOK)
	_, hiddenInitiative, hiddenMilestone := f.hiddenOneOff()
	f.ready("alpha", milestone, "A")
	before := f.taskState()

	for _, id := range []string{"T-999", other.ID} {
		one := tasksPath + "/" + id
		for _, c := range []struct{ method, target, body string }{
			{http.MethodGet, one, ""},
			{http.MethodPatch, one, `{"title":"Taken"}`},
			{http.MethodDelete, one, ""},
			{http.MethodDelete, one + "?force=true", ""},
			{http.MethodDelete, one + "?dry_run=true", ""},
			{http.MethodPost, one + "/status", `{"status":"CANCELLED"}`},
			{http.MethodPost, one + "/notes", `{"body":"x"}`},
		} {
			wantError(t, f.do(c.method, c.target, c.body), http.StatusNotFound, codeNotFound)
		}
		wantError(t, f.do(http.MethodPatch, one, `{"title":"Taken"}`, ifMatchHeader, "*"),
			http.StatusNotFound, codeNotFound)
		wantError(t, f.do(http.MethodDelete, one, "", ifMatchHeader, "*"), http.StatusNotFound, codeNotFound)
	}
	for _, note := range []string{"N-999", other.Notes[0].ID} {
		for _, query := range []string{"", "?dry_run=true"} {
			wantError(t, f.do(http.MethodDelete, notesPath+"/"+note+query, ""), http.StatusNotFound, codeNotFound)
		}
	}
	for _, id := range []string{"M-999", otherMilestone, hiddenMilestone} {
		wantError(t, f.do(http.MethodGet, tasksPath+"?milestone_id="+id, ""), http.StatusNotFound, codeNotFound)
		wantError(t, f.do(http.MethodGet, nextTaskPath(id), ""), http.StatusNotFound, codeNotFound)
		wantError(t, f.do(http.MethodPost, tasksPath, `{"milestone_id":"`+id+`","title":"x"}`),
			http.StatusNotFound, codeNotFound)
	}
	for _, id := range []string{"I-999", otherInitiative, hiddenInitiative} {
		wantError(t, f.do(http.MethodGet, tasksPath+"?initiative_id="+id, ""), http.StatusNotFound, codeNotFound)
	}
	wantError(t, f.do(http.MethodGet, "/v1/projects/nothing/tasks", ""), http.StatusNotFound, codeNotFound)
	if after := f.taskState(); after != before {
		t.Errorf("a refused request changed %s to %s", before, after)
	}
	read := f.do(http.MethodGet, "/v1/projects/beta/tasks/"+other.ID, "")
	if v := decoded[service.TaskView](t, read, http.StatusOK); !reflect.DeepEqual(v, other) {
		t.Errorf("the other project's task is %+v, want %+v", v, other)
	}
}

func TestTaskAccess(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	_, milestone := f.board("alpha")
	id := f.ready("alpha", milestone, "A").ID
	f.move(id, domain.StatusTodo)
	one := tasksPath + "/" + id
	note := f.getTask(id).Notes[0].ID
	before := f.taskState()

	for _, target := range []string{tasksPath, one, nextTaskPath(milestone)} {
		if w := f.send(f.readerSecret, http.MethodGet, target, ""); w.Code != http.StatusOK {
			t.Errorf("GET %s with a read grant: %d %s", target, w.Code, w.Body)
		}
	}
	for _, c := range []struct{ method, target, body string }{
		{http.MethodPost, tasksPath, `{"milestone_id":"` + milestone + `","title":"x"}`},
		{http.MethodPatch, one, `{"title":"x"}`},
		{http.MethodDelete, one, ""},
		{http.MethodDelete, one + "?dry_run=true", ""},
		{http.MethodPost, one + "/status", `{"status":"IN_PROGRESS"}`},
		{http.MethodPost, one + "/notes", `{"body":"x"}`},
		{http.MethodDelete, notesPath + "/" + note, ""},
		{http.MethodDelete, notesPath + "/" + note + "?dry_run=true", ""},
	} {
		wantError(t, f.send(f.readerSecret, c.method, c.target, c.body), http.StatusForbidden, codeForbidden)
	}
	wantError(t, f.send(f.readerSecret, http.MethodGet, "/v1/projects/beta/tasks", ""),
		http.StatusNotFound, codeNotFound)
	if after := f.taskState(); after != before {
		t.Errorf("a refused request changed %s to %s", before, after)
	}
}

func TestTasksOfAnArchivedInitiative(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	initiative, milestone := f.board("alpha")
	id := f.ready("alpha", milestone, "A").ID
	f.move(id, domain.StatusTodo)
	one := tasksPath + "/" + id
	note := f.getTask(id).Notes[0].ID
	decoded[service.InitiativeView](t,
		f.do(http.MethodPost, initiativesPath+"/"+initiative+"/archive", `{}`), http.StatusOK)
	before := f.taskState()

	if got := f.getTask(id); !got.Archived {
		t.Errorf("got %+v", got)
	}
	for query, want := range map[string][]string{
		"": nil, "?milestone_id=" + milestone: nil, "?initiative_id=" + initiative: nil,
		"?include_archived=true": {id}, "?include_archived=true&milestone_id=" + milestone: {id},
	} {
		if got := f.taskIDs(query); !slices.Equal(got, want) {
			t.Errorf("list %q = %v, want %v", query, got, want)
		}
	}
	for _, c := range []struct{ method, target, body string }{
		{http.MethodGet, nextTaskPath(milestone), ""},
		{http.MethodPost, tasksPath, `{"milestone_id":"` + milestone + `","title":"x"}`},
		{http.MethodPatch, one, `{"title":"x"}`},
		{http.MethodPost, one + "/status", `{"status":"IN_PROGRESS"}`},
		{http.MethodPost, one + "/notes", `{"body":"x"}`},
	} {
		wantError(t, f.do(c.method, c.target, c.body), http.StatusConflict, codeArchived)
	}
	if after := f.taskState(); after != before {
		t.Errorf("a refused request changed %s to %s", before, after)
	}
	decoded[service.DeleteView](t, f.do(http.MethodDelete, notesPath+"/"+note, ""), http.StatusOK)
	decoded[service.DeleteView](t, f.do(http.MethodDelete, one, ""), http.StatusOK)
}

func TestTaskIfMatch(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	_, milestone := f.board("alpha")
	id := f.ready("alpha", milestone, "A").ID
	one := tasksPath + "/" + id

	stale := f.do(http.MethodGet, one, "").Header().Get("ETag")
	decoded[service.TaskView](t, f.do(http.MethodPost, one+"/notes", `{"body":"n"}`), http.StatusCreated)
	current := f.do(http.MethodGet, one, "").Header().Get("ETag")
	if stale == "" || current == stale {
		t.Fatalf("tags %q and %q", stale, current)
	}

	before := f.taskState()
	for _, tag := range []string{stale, "W/" + current, `"other"`, ""} {
		for _, c := range []struct{ method, target, body string }{
			{http.MethodPatch, one, `{"title":"Lost"}`},
			{http.MethodDelete, one, ""},
			{http.MethodDelete, one + "?dry_run=true", ""},
		} {
			wantError(t, f.do(c.method, c.target, c.body, ifMatchHeader, tag),
				http.StatusPreconditionFailed, codeVersionMismatch)
		}
	}
	if after := f.taskState(); after != before {
		t.Errorf("a stale request changed %s to %s", before, after)
	}

	w := f.do(http.MethodPatch, one, `{"title":"B"}`, ifMatchHeader, current)
	decoded[service.TaskView](t, w, http.StatusOK)
	next := w.Header().Get("ETag")
	if next == current {
		t.Fatal("the tag did not change")
	}
	decoded[service.DeleteView](t,
		f.do(http.MethodDelete, one+"?dry_run=true", "", ifMatchHeader, stale+", "+next), http.StatusOK)
	decoded[service.DeleteView](t, f.do(http.MethodDelete, one, "", ifMatchHeader, next), http.StatusOK)
	wantError(t, f.do(http.MethodGet, one, ""), http.StatusNotFound, codeNotFound)
}

func TestOneOffThroughTaskRoutes(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	oneOff, initiative, milestone := f.hiddenOneOff()
	one := tasksPath + "/" + oneOff.ID
	hidden := func(w *httptest.ResponseRecorder, status int) {
		t.Helper()
		if w.Code != status {
			t.Errorf("got %d %s, want %d", w.Code, w.Body, status)
		}
		for _, id := range []string{`"` + initiative + `"`, `"` + milestone + `"`, "milestone_id"} {
			if strings.Contains(w.Body.String(), id) {
				t.Errorf("%s shows %s", w.Body, id)
			}
		}
	}

	if got := f.getTask(oneOff.ID); !got.OneOff || got.MilestoneID != "" {
		t.Errorf("got %+v", got)
	}
	if got := f.taskIDs(""); !slices.Equal(got, []string{oneOff.ID}) {
		t.Errorf("listed %v", got)
	}
	hidden(f.do(http.MethodGet, one, ""), http.StatusOK)
	hidden(f.do(http.MethodGet, tasksPath, ""), http.StatusOK)
	hidden(f.do(http.MethodPatch, one, `{"description":"d","acceptance_criteria":"c"}`), http.StatusOK)
	hidden(f.do(http.MethodPost, one+"/status", `{"status":"TODO","reason":"ready"}`), http.StatusOK)
	hidden(f.do(http.MethodPost, one+"/notes", `{"body":"n"}`), http.StatusCreated)
	hidden(f.do(http.MethodDelete, notesPath+"/"+f.getTask(oneOff.ID).Notes[0].ID, ""), http.StatusOK)
	hidden(f.do(http.MethodPost, one+"/status", `{"status":"DONE"}`), http.StatusConflict)
	hidden(f.do(http.MethodDelete, one, ""), http.StatusOK)
	wantError(t, f.do(http.MethodGet, one, ""), http.StatusNotFound, codeNotFound)
}
