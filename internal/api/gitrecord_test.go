package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/service"
)

// recordFixture has a milestone of alpha and the hidden one of a one-off, each
// with its task DONE.
type recordFixture struct {
	*cloneFixture
}

type recordTarget struct {
	name, milestone, task string
	merged, pull, cleared event.Type
	reopened              []event.Type
}

func newRecordFixture(t *testing.T) (recordFixture, []recordTarget) {
	t.Helper()
	f := recordFixture{newCloneFixture(t, defaultConfig(t))}
	for _, id := range []string{f.mine.task, f.mine.oneOff} {
		_, number := parseDisplayID(t, id)
		statuses := []domain.Status{domain.StatusTodo, domain.StatusInProgress, domain.StatusDone}
		if id == f.mine.oneOff {
			statuses = statuses[1:]
		}
		for _, status := range statuses {
			if _, err := f.svc(f.alpha).SetTaskStatus(t.Context(), number, status, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	return f, []recordTarget{
		{
			name: "milestone", milestone: f.mine.milestone, task: f.mine.task,
			merged: event.MilestoneMerged, pull: event.PullRequestRecorded, cleared: event.PullRequestCleared,
			reopened: []event.Type{event.TaskStatusChanged, event.MilestoneStatusChanged},
		},
		{
			name: "one-off", milestone: f.mine.oneOffMilestone, task: f.mine.oneOff,
			merged: event.TaskMerged, pull: event.TaskUpdated, cleared: event.TaskUpdated,
			reopened: []event.Type{event.TaskStatusChanged},
		},
	}
}

func (f recordFixture) events() []service.EventView {
	f.t.Helper()
	return list[service.EventView](f.identityFixture, alphaPath+"/events?limit=500").Items
}

// records runs do and returns the types of the events it added, requiring the
// caller to be their actor.
func (f recordFixture) records(do func()) []event.Type {
	f.t.Helper()
	before := len(f.events())
	do()
	var types []event.Type
	for _, e := range f.events()[before:] {
		if e.Actor != f.root.Name {
			f.t.Errorf("%s: actor = %q, want %q", e.Type, e.Actor, f.root.Name)
		}
		types = append(types, event.Type(e.Type))
	}
	return types
}

// twice sends the request and then repeats it, which must add no event and
// answer the same.
func (f recordFixture) twice(method, path, body string, want ...event.Type) string {
	f.t.Helper()
	var first string
	send := func() string {
		f.t.Helper()
		w := f.do(method, alphaPath+path, body)
		if w.Code != http.StatusOK {
			f.t.Fatalf("%s %s: got %d %s", method, path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	if got := f.records(func() { first = send() }); !slices.Equal(got, want) {
		f.t.Errorf("%s %s recorded %v, want %v", method, path, got, want)
	}
	if got := f.records(func() {
		if again := send(); again != first {
			f.t.Errorf("%s %s repeated: got %s, want %s", method, path, again, first)
		}
	}); got != nil {
		f.t.Errorf("%s %s repeated recorded %v", method, path, got)
	}
	return first
}

func (f recordFixture) milestoneView(id string) service.MilestoneView {
	f.t.Helper()
	return decoded[service.MilestoneView](f.t,
		f.do(http.MethodGet, alphaPath+"/work/milestones/"+id, ""), http.StatusOK)
}

func (f recordFixture) taskView(id string) service.TaskView {
	f.t.Helper()
	return decoded[service.TaskView](f.t, f.do(http.MethodGet, alphaPath+"/tasks/"+id, ""), http.StatusOK)
}

var (
	baseHash = strings.Repeat("a", 40)
	headHash = strings.Repeat("b", 40)
	taskHash = strings.Repeat("c", 40)
)

func TestGitRecordRoutes(t *testing.T) {
	t.Parallel()
	f, targets := newRecordFixture(t)
	for _, to := range targets {
		// Not parallel: events are counted around each request.
		t.Run(to.name, func(t *testing.T) {
			f.t = t
			at := "/work/milestones/" + to.milestone
			check := func(body string, ok func(service.MilestoneView) bool) {
				t.Helper()
				v := unmarshaled[service.MilestoneView](t, body)
				if v.ID != to.milestone || !ok(v) {
					t.Errorf("milestone = %+v", v)
				}
				if got := f.milestoneView(to.milestone); got.Branch != v.Branch || got.HeadCommit != v.HeadCommit {
					t.Errorf("read back %+v, answered %+v", got, v)
				}
			}

			check(f.twice(http.MethodPut, at+"/git",
				`{"branch":"work","base_commit":"`+baseHash+`","head_commit":""}`), func(v service.MilestoneView) bool {
				return v.Branch == "work" && v.BaseCommit == baseHash && v.HeadCommit == ""
			})
			check(f.twice(http.MethodPut, at+"/head", `{"head_commit":"`+headHash+`"}`), func(v service.MilestoneView) bool {
				return v.BaseCommit == baseHash && v.HeadCommit == headHash
			})

			for _, commit := range []string{taskHash, ""} {
				body := f.twice(http.MethodPut, "/tasks/"+to.task+"/commit", `{"commit":"`+commit+`"}`)
				if v := unmarshaled[service.TaskView](t, body); v.ID != to.task || v.Commit != commit {
					t.Errorf("task = %+v, want commit %q", v, commit)
				}
			}

			pull := `{"provider":"github","namespace":"o","repository":"r","number":4}`
			check(f.twice(http.MethodPut, at+"/pull-request", pull, to.pull), func(v service.MilestoneView) bool {
				return v.PullRequest != nil && v.PullRequest.Number == 4
			})

			var removal pullRequestRemovalView
			unlink := func() {
				t.Helper()
				removal = decoded[pullRequestRemovalView](t,
					f.do(http.MethodDelete, alphaPath+at+"/pull-request", ""), http.StatusOK)
			}
			if got := f.records(unlink); !slices.Equal(got, []event.Type{to.cleared}) {
				t.Errorf("clearing recorded %v, want %v", got, to.cleared)
			}
			if removal.Removed == nil || removal.Removed.Number != 4 || removal.Milestone.PullRequest != nil {
				t.Errorf("removal = %+v", removal)
			}
			if got := f.records(unlink); got != nil || removal.Removed != nil || removal.Milestone.ID != to.milestone {
				t.Errorf("repeated clear recorded %v: %+v", got, removal)
			}

			merge := func(when string) (v milestoneMergeView, types []event.Type) {
				t.Helper()
				types = f.records(func() {
					v = decoded[milestoneMergeView](t,
						f.do(http.MethodPut, alphaPath+at+"/merged", `{"merged_at":"`+when+`"}`), http.StatusOK)
				})
				return v, types
			}
			const first = "2026-01-02T03:04:05Z"
			if v, got := merge(first); !v.Recorded || v.Milestone.MergedAt != first || !slices.Equal(got, []event.Type{to.merged}) {
				t.Errorf("merged = %+v, recorded %v", v, got)
			}
			for _, again := range []string{first, "2027-01-01T00:00:00Z"} {
				if v, got := merge(again); v.Recorded || v.Milestone.MergedAt != first || got != nil {
					t.Errorf("merged again at %s = %+v, recorded %v", again, v, got)
				}
			}

			reopened := f.twice(http.MethodPost, "/tasks/"+to.task+"/reopen", `{"reason":"lost"}`, to.reopened...)
			if v := unmarshaled[service.TaskView](t, reopened); v.Status != "TODO" ||
				v.Notes[len(v.Notes)-1].Body != "Reopened by reconcile: lost" {
				t.Errorf("reopened = %+v", v)
			}
			wantError(t, f.do(http.MethodPost, alphaPath+"/tasks/"+to.task+"/reopen", `{"reason":"another"}`),
				http.StatusBadRequest, codeInvalid)
		})
	}
}

func TestDriftResolutionRoute(t *testing.T) {
	t.Parallel()
	f, targets := newRecordFixture(t)
	for _, to := range targets {
		// Not parallel: events are counted around each request.
		t.Run(to.name, func(t *testing.T) {
			f.t = t
			path := "/work/milestones/" + to.milestone + "/drift-resolution"
			none := `{"branch":"","base_commit":"","head_commit":""}`
			record := `{"branch":"moved","base_commit":"` + baseHash + `","head_commit":"` + headHash + `"}`
			move := `{"expected":` + none + `,"record":` + record +
				`,"commits":[{"task_id":"` + to.task + `","commit":"` + taskHash + `"}]}`

			got := decoded[service.MilestoneView](t, f.do(http.MethodPost, alphaPath+path, move), http.StatusOK)
			if got.ID != to.milestone || got.Branch != "moved" || got.HeadCommit != headHash ||
				f.taskView(to.task).Commit != taskHash {
				t.Errorf("milestone = %+v", got)
			}
			before := f.taskView(to.task)
			if types := f.records(func() {
				wantError(t, f.do(http.MethodPost, alphaPath+path, move), http.StatusConflict, codeConflict)
				stale := `{"expected":` + none + `,"reopen":["` + to.task + `"],"reason":"lost"}`
				wantError(t, f.do(http.MethodPost, alphaPath+path, stale), http.StatusConflict, codeConflict)
			}); types != nil {
				t.Errorf("stale resolutions recorded %v", types)
			}
			if after := f.taskView(to.task); after.Status != before.Status || after.Commit != before.Commit ||
				len(after.Notes) != len(before.Notes) {
				t.Errorf("stale resolutions changed the task: %+v", after)
			}

			reopen := `{"expected":` + record + `,"reopen":["` + to.task + `"],"reason":"lost"}`
			f.twice(http.MethodPost, path, reopen, to.reopened...)
			if v := f.taskView(to.task); v.Status != "TODO" || v.Commit != "" || len(v.Notes) != len(before.Notes)+1 {
				t.Errorf("task = %+v", v)
			}
		})
	}
}

func TestGitRecordRoutesRefuse(t *testing.T) {
	t.Parallel()
	f, _ := newRecordFixture(t)
	milestone := alphaPath + "/work/milestones/" + f.mine.milestone
	task := alphaPath + "/tasks/" + f.mine.task
	none := `{"branch":"","base_commit":"","head_commit":""}`
	for name, tt := range map[string]struct{ method, path, body string }{
		"git without a head":       {http.MethodPut, milestone + "/git", `{"branch":"b","base_commit":""}`},
		"commits without a branch": {http.MethodPut, milestone + "/git", `{"branch":"","base_commit":"` + baseHash + `","head_commit":""}`},
		"head without a branch":    {http.MethodPut, milestone + "/head", `{"head_commit":"` + headHash + `"}`},
		"short head":               {http.MethodPut, milestone + "/head", `{"head_commit":"abc"}`},
		"no head":                  {http.MethodPut, milestone + "/head", `{}`},
		"no commit":                {http.MethodPut, task + "/commit", `{}`},
		"pull request number":      {http.MethodPut, milestone + "/pull-request", `{"provider":"p","namespace":"n","repository":"r","number":0}`},
		"merge time":               {http.MethodPut, milestone + "/merged", `{"merged_at":"yesterday"}`},
		"zero merge time":          {http.MethodPut, milestone + "/merged", `{"merged_at":"0001-01-01T00:00:00Z"}`},
		"blank reason":             {http.MethodPost, task + "/reopen", `{"reason":" "}`},
		"expected without a head":  {http.MethodPost, milestone + "/drift-resolution", `{"expected":{"branch":"","base_commit":""}}`},
		"empty record":             {http.MethodPost, milestone + "/drift-resolution", `{"expected":` + none + `,"record":{}}`},
		"commit of no task":        {http.MethodPost, milestone + "/drift-resolution", `{"expected":` + none + `,"commits":[{"commit":""}]}`},
		"commit left out": {
			http.MethodPost, milestone + "/drift-resolution", `{"expected":` + none + `,"commits":[{"task_id":"` + f.mine.task + `"}]}`,
		},
		"task of another milestone": {
			http.MethodPost, milestone + "/drift-resolution", `{"expected":` + none + `,"reopen":["` + f.mine.oneOff + `"],"reason":"lost"}`,
		},
	} {
		if types := f.records(func() {
			w := f.do(tt.method, tt.path, tt.body)
			if w.Code != http.StatusBadRequest {
				t.Errorf("%s: got %d %s", name, w.Code, w.Body)
			}
		}); types != nil {
			t.Errorf("%s recorded %v", name, types)
		}
	}
	foreign := `{"expected":` + none + `,"commits":[{"task_id":"` + f.theirs.task + `","commit":""}]}`
	wantError(t, f.do(http.MethodPost, milestone+"/drift-resolution", foreign), http.StatusNotFound, codeNotFound)

	f.archiveInitiativeKeeping(f.mine.initiative)
	wantError(t, f.do(http.MethodPut, milestone+"/head", `{"head_commit":""}`), http.StatusConflict, codeArchived)
	wantError(t, f.do(http.MethodPut, task+"/commit", `{"commit":""}`), http.StatusConflict, codeArchived)
}

func unmarshaled[T any](t *testing.T, body string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("body %s: %v", body, err)
	}
	return v
}
