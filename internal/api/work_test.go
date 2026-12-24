package api

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/issuetracker/fake"
	"github.com/bengearig/ralph/internal/plansync"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

const alphaPath = "/v1/projects/alpha"

// cloneWorld is what a project holds of each thing a connected clone reads.
// initiative and oneOff have a source issue.
type cloneWorld struct {
	initiative, milestone, task               string
	oneOff, oneOffInitiative, oneOffMilestone string
}

var unknownWorld = cloneWorld{
	initiative: "I-999", milestone: "M-999", task: "T-999",
	oneOff: "T-999", oneOffInitiative: "I-999", oneOffMilestone: "M-999",
}

type cloneFixture struct {
	*planFixture
	tracker      *fake.Tracker
	stranger     string
	mine, theirs cloneWorld
}

func newCloneFixture(t *testing.T, cfg *config.Config) *cloneFixture {
	t.Helper()
	f := &cloneFixture{planFixture: newPlanFixture(t), tracker: fake.New()}
	f.server.services = appservice.NewFactory(f.store, cfg, nil)
	f.server.tracker = func() (issuetracker.Tracker, error) { return f.tracker, nil }
	f.stranger, _ = f.key(f.principal("stranger"), nil)
	f.mine = f.world(f.alpha, 1)
	f.theirs = f.world(f.beta, 3)
	return f
}

// world fills a project; its source issues are numbered from first.
func (f *cloneFixture) world(p domain.Project, first int) cloneWorld {
	t := f.t
	t.Helper()
	ctx, svc := t.Context(), f.svc(p)
	issue := func(n int) issuetracker.Issue {
		ref := issuetracker.Ref{Provider: f.tracker.Name(), Namespace: "o", Repository: "r", Number: n}
		f.tracker.Set(ref, issuetracker.Issue{Title: p.Slug + " issue " + strconv.Itoa(n), Body: "Text.", Revision: "1"})
		v, err := f.tracker.Read(ctx, ref)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := svc.AddRepository(ctx, service.RepositoryInput{Name: p.Slug + "-main", BaseBranch: "main"})
	must(err)
	in, err := svc.CreateInitiativeFromIssue(ctx, issue(first))
	must(err)
	_, initiative := parseDisplayID(t, in.ID)
	m, err := svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: initiative, Title: p.Slug + " milestone"})
	must(err)
	_, milestone := parseDisplayID(t, m.ID)
	task, err := svc.CreateTask(ctx, service.TaskInput{
		MilestoneID: milestone, Title: p.Slug + " task", Description: "d", AcceptanceCriteria: "c",
	})
	must(err)
	oneOff, err := svc.CreateOneOffFromIssue(ctx, issue(first+1))
	must(err)
	_, number := parseDisplayID(t, oneOff.ID)
	_, err = svc.SetTaskStatus(ctx, number, domain.StatusProposed, "")
	if err == nil {
		t.Fatal("a PROPOSED task moved to PROPOSED")
	}
	description, criteria := "Fix it.", "Fixed."
	_, err = svc.UpdateTask(ctx, number, service.TaskPatch{Description: &description, AcceptanceCriteria: &criteria})
	must(err)
	_, err = svc.SetTaskStatus(ctx, number, domain.StatusTodo, "")
	must(err)
	work, err := svc.ResolveWork(ctx, oneOff.ID)
	must(err)
	stored, err := f.store.GetMilestone(ctx, work.MilestoneID)
	must(err)
	return cloneWorld{
		initiative: in.ID, milestone: m.ID, task: task.ID, oneOff: oneOff.ID,
		oneOffInitiative: domain.FormatID(domain.KindInitiative, stored.InitiativeID),
		oneOffMilestone:  domain.FormatID(domain.KindMilestone, work.MilestoneID),
	}
}

type cloneRoute struct {
	name, method string
	path         func(w cloneWorld) string
	body         string
	status       int
	// noID marks a path that names nothing of the project.
	noID bool
}

func at(prefix string, id func(cloneWorld) string, suffix ...string) func(cloneWorld) string {
	return func(w cloneWorld) string { return prefix + id(w) + strings.Join(suffix, "") }
}

func fixed(path string) func(cloneWorld) string {
	return func(cloneWorld) string { return path }
}

func TestCloneRoutes(t *testing.T) {
	t.Parallel()
	var (
		initiative       = func(w cloneWorld) string { return w.initiative }
		milestone        = func(w cloneWorld) string { return w.milestone }
		task             = func(w cloneWorld) string { return w.task }
		oneOff           = func(w cloneWorld) string { return w.oneOff }
		oneOffInitiative = func(w cloneWorld) string { return w.oneOffInitiative }
		oneOffMilestone  = func(w cloneWorld) string { return w.oneOffMilestone }
	)
	const (
		get, post, put, del = http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete
		ok, empty           = http.StatusOK, http.StatusNoContent
		work, workM, workI  = "/work/", "/work/milestones/", "/work/initiatives/"
	)
	gitBody := `{"branch":"b","base_commit":"` + strings.Repeat("a", 40) + `"}`
	const (
		milestoneGit = `{"branch":"b","base_commit":"","head_commit":""}`
		prBody       = `{"provider":"github","namespace":"o","repository":"r","number":1}`
		mergedBody   = `{"merged_at":"2026-01-02T03:04:05Z"}`
		resolution   = `{"expected":{"branch":"","base_commit":"","head_commit":""}}`
	)
	routes := []cloneRoute{
		{name: "resolve milestone", method: get, path: at(work, milestone), status: ok},
		{name: "resolve one-off", method: get, path: at(work, oneOff), status: ok},
		{name: "work initiative", method: get, path: at(workI, oneOffInitiative), status: ok},
		{name: "work milestones", method: get, path: fixed("/work/milestones"), status: ok, noID: true},
		{name: "work milestones of an initiative", method: get, path: at("/work/milestones?initiative_id=", oneOffInitiative), status: ok},
		{name: "work milestone", method: get, path: at(workM, oneOffMilestone), status: ok},
		{name: "milestone work", method: get, path: at(workM, oneOffMilestone, "/ref"), status: ok},
		{name: "work next task", method: get, path: at(workM, oneOffMilestone, "/next-task"), status: ok},
		{name: "milestone repository", method: get, path: at(workM, oneOffMilestone, "/repository"), status: ok},
		{name: "milestone initiative git", method: get, path: at(workM, oneOffMilestone, "/initiative-git"), status: ok},
		{name: "work milestone writable", method: get, path: at(workM, oneOffMilestone, "/writable"), status: empty},
		{name: "work tasks", method: get, path: fixed("/work/tasks"), status: ok, noID: true},
		{name: "work tasks of a milestone", method: get, path: at("/work/tasks?milestone_id=", oneOffMilestone), status: ok},
		{name: "work source check", method: post, path: at(workI, oneOffInitiative, "/source/check"), status: ok},
		{name: "work source accept", method: post, path: at(workI, oneOffInitiative, "/source/accept"), status: ok},
		{name: "work source refresh", method: post, path: at(workI, oneOffInitiative, "/source/refresh"), status: ok},
		{name: "initiative git", method: get, path: at("/initiatives/", initiative, "/git"), status: ok},
		{name: "record initiative git", method: put, path: at("/initiatives/", initiative, "/git"), body: gitBody, status: ok},
		{name: "clear initiative git", method: del, path: at("/initiatives/", initiative, "/git"), status: empty},
		{name: "pull request link", method: get, path: at("/milestones/", milestone, "/pull-request-link"), status: ok},
		{name: "project writable", method: get, path: fixed("/writable"), status: empty, noID: true},
		{name: "initiative writable", method: get, path: at("/initiatives/", initiative, "/writable"), status: empty},
		{name: "milestone writable", method: get, path: at("/milestones/", milestone, "/writable"), status: empty},
		{name: "initiative card key", method: get, path: at("/initiatives/", initiative, "/card-key"), status: ok},
		{name: "milestone card key", method: get, path: at("/milestones/", milestone, "/card-key"), status: ok},
		{name: "task card key", method: get, path: at("/tasks/", task, "/card-key"), status: ok},
		{name: "initiative card request", method: get, path: at("/initiatives/", initiative, "/card-request"), status: ok},
		{name: "milestone card request", method: get, path: at("/milestones/", milestone, "/card-request"), status: ok},
		{name: "task card request", method: get, path: at("/tasks/", task, "/card-request"), status: ok},
		{name: "store ID", method: get, path: fixed("/store-id"), status: ok, noID: true},
		{name: "resolve source of an initiative", method: get, path: at("/sources/", initiative), status: ok},
		{name: "resolve source of a one-off", method: get, path: at("/sources/", oneOff), status: ok},
		{name: "source initiatives", method: get, path: fixed("/sources/initiatives"), status: ok, noID: true},
		{name: "source one-offs", method: get, path: fixed("/sources/one-off-tasks"), status: ok, noID: true},
		{name: "plan files", method: get, path: fixed("/plan/files"), status: ok, noID: true},
		{name: "record milestone git", method: put, path: at(workM, milestone, "/git"), body: milestoneGit, status: ok},
		{name: "record milestone head", method: put, path: at(workM, milestone, "/head"), body: `{"head_commit":""}`, status: ok},
		{name: "record pull request", method: put, path: at(workM, milestone, "/pull-request"), body: prBody, status: ok},
		{name: "clear pull request", method: del, path: at(workM, milestone, "/pull-request"), status: ok},
		{name: "record merged", method: put, path: at(workM, milestone, "/merged"), body: mergedBody, status: ok},
		{name: "apply drift resolution", method: post, path: at(workM, milestone, "/drift-resolution"), body: resolution, status: ok},
		{name: "record task commit", method: put, path: at("/tasks/", task, "/commit"), body: `{"commit":""}`, status: ok},
	}
	cfg := jiraConfig(t)
	for _, route := range routes {
		t.Run(route.name, func(t *testing.T) {
			t.Parallel()
			f := newCloneFixture(t, cfg)
			send := func(secret string, world cloneWorld) (int, string) {
				t.Helper()
				w := f.send(secret, route.method, alphaPath+route.path(world), route.body)
				return w.Code, w.Body.String()
			}
			refused := func(who, secret string, world cloneWorld, status int, code string) {
				t.Helper()
				w := f.send(secret, route.method, alphaPath+route.path(world), route.body)
				if detail := wantError(t, w, status, code); strings.Contains(detail.Message, "beta") {
					t.Errorf("%s: the message tells of another project: %s", who, detail.Message)
				}
			}
			refused("anonymous", "", f.mine, http.StatusUnauthorized, codeUnauthenticated)
			refused("no grant", f.stranger, f.mine, http.StatusNotFound, codeNotFound)
			if !route.noID {
				refused("unknown ID", f.rootSecret, unknownWorld, http.StatusNotFound, codeNotFound)
				refused("another project's ID", f.rootSecret, f.theirs, http.StatusNotFound, codeNotFound)
			}
			if route.method == get {
				if status, body := send(f.readerSecret, f.mine); status != route.status {
					t.Errorf("reader: got %d %s, want %d", status, body, route.status)
				}
			} else {
				refused("reader", f.readerSecret, f.mine, http.StatusForbidden, codeForbidden)
			}
			status, body := send(f.rootSecret, f.mine)
			if status != route.status {
				t.Errorf("got %d %s, want %d", status, body, route.status)
			}
			if strings.Contains(body, "beta") {
				t.Errorf("the response holds another project's work: %s", body)
			}
		})
	}
}

func TestResolveWorkRoute(t *testing.T) {
	t.Parallel()
	f := newCloneFixture(t, defaultConfig(t))
	resolve := func(path string) workView {
		t.Helper()
		return decoded[workView](t, f.do(http.MethodGet, alphaPath+path, ""), http.StatusOK)
	}

	got := resolve("/work/" + strings.ToLower(f.mine.milestone))
	if got.OneOff || got.TaskID != "" || got.DisplayID != f.mine.milestone || got.MilestoneID != f.mine.milestone ||
		got.Initiative.ID != f.mine.initiative || got.Milestone.Title != "alpha milestone" || got.Milestone.Slug == "" {
		t.Errorf("milestone work = %+v", got)
	}
	one := resolve("/work/" + f.mine.oneOff)
	if !one.OneOff || one.TaskID != f.mine.oneOff || one.DisplayID != f.mine.oneOff ||
		one.MilestoneID != f.mine.oneOffMilestone || one.Initiative != one.Milestone || one.Milestone.ID != f.mine.oneOff {
		t.Errorf("one-off work = %+v", one)
	}
	if of := resolve("/work/milestones/" + f.mine.oneOffMilestone + "/ref"); of != one {
		t.Errorf("work of the milestone = %+v, want %+v", of, one)
	}

	for _, id := range []string{f.mine.task, f.mine.initiative, "5", "nonsense"} {
		wantError(t, f.do(http.MethodGet, alphaPath+"/work/"+id, ""), http.StatusBadRequest, codeInvalid)
	}
	wantError(t, f.do(http.MethodGet, alphaPath+"/work/"+f.mine.oneOffMilestone, ""), http.StatusNotFound, codeNotFound)
}

func TestWorkRoutesSeeHiddenRows(t *testing.T) {
	t.Parallel()
	f := newCloneFixture(t, defaultConfig(t))
	for _, hidden := range []string{
		"/milestones/" + f.mine.oneOffMilestone,
		"/milestones/" + f.mine.oneOffMilestone + "/next-task",
		"/milestones/" + f.mine.oneOffMilestone + "/writable",
		"/initiatives/" + f.mine.oneOffInitiative,
		"/initiatives/" + f.mine.oneOffInitiative + "/writable",
		"/initiatives/" + f.mine.oneOffInitiative + "/git",
		"/tasks?milestone_id=" + f.mine.oneOffMilestone,
		"/sources/" + f.mine.oneOffInitiative,
	} {
		wantError(t, f.do(http.MethodGet, alphaPath+hidden, ""), http.StatusNotFound, codeNotFound)
	}

	initiative := decoded[service.InitiativeView](t,
		f.do(http.MethodGet, alphaPath+"/work/initiatives/"+f.mine.oneOffInitiative, ""), http.StatusOK)
	if initiative.Source == nil || initiative.Source.Number != 2 {
		t.Errorf("hidden initiative source = %+v", initiative.Source)
	}

	milestoneIDs := func(path string) []string {
		var ids []string
		for _, v := range list[service.MilestoneView](f.identityFixture, alphaPath+path).Items {
			ids = append(ids, v.ID)
		}
		return ids
	}
	if got, want := milestoneIDs("/milestones"), []string{f.mine.milestone}; !slices.Equal(got, want) {
		t.Errorf("milestones = %v, want %v", got, want)
	}
	if got, want := milestoneIDs("/work/milestones"), []string{f.mine.milestone, f.mine.oneOffMilestone}; !slices.Equal(got, want) {
		t.Errorf("work milestones = %v, want %v", got, want)
	}

	first := list[service.MilestoneView](f.identityFixture, alphaPath+"/work/milestones?limit=1")
	second := list[service.MilestoneView](f.identityFixture, alphaPath+"/work/milestones?limit=1&cursor="+first.NextCursor)
	if len(second.Items) != 1 || second.Items[0].ID != f.mine.oneOffMilestone || second.NextCursor != "" {
		t.Errorf("second page = %+v", second)
	}
	wantError(t, f.do(http.MethodGet, alphaPath+"/milestones?cursor="+first.NextCursor, ""),
		http.StatusBadRequest, codeInvalid)

	_, number := parseDisplayID(t, f.mine.oneOff)
	if err := f.store.SaveOriginIDs(t.Context(), []store.OriginID{
		{Kind: domain.KindTask, EntityID: number, StoreID: "elsewhere", Display: 7},
	}); err != nil {
		t.Fatal(err)
	}
	tasks := func(path string) []service.TaskView {
		return list[service.TaskView](f.identityFixture, alphaPath+path).Items
	}
	hidden := "/work/tasks?milestone_id=" + f.mine.oneOffMilestone + "&statuses=TODO"
	if got := tasks(hidden); len(got) != 1 || got[0].ID != f.mine.oneOff || got[0].OriginIDs != nil {
		t.Errorf("work tasks = %+v", got)
	}
	want := []service.OriginIDView{{Store: "elsewhere", ID: "T-7"}}
	if got := tasks(hidden + "&origin_ids=true"); len(got) != 1 || !slices.Equal(got[0].OriginIDs, want) {
		t.Errorf("work tasks with origin IDs = %+v", got)
	}
	if got := tasks("/tasks?origin_ids=true"); !slices.ContainsFunc(got, func(v service.TaskView) bool {
		return slices.Equal(v.OriginIDs, want)
	}) {
		t.Errorf("tasks with origin IDs = %+v", got)
	}
	wantError(t, f.do(http.MethodGet, alphaPath+"/work/tasks?origin_ids=yes", ""), http.StatusBadRequest, codeInvalid)
}

func TestWritableRoutesRefuseTheArchived(t *testing.T) {
	t.Parallel()
	f := newCloneFixture(t, defaultConfig(t))
	f.archiveInitiativeKeeping(f.mine.initiative)
	for _, path := range []string{
		"/initiatives/" + f.mine.initiative + "/writable",
		"/milestones/" + f.mine.milestone + "/writable",
		"/work/milestones/" + f.mine.milestone + "/writable",
	} {
		detail := wantError(t, f.do(http.MethodGet, alphaPath+path, ""), http.StatusConflict, codeArchived)
		if !strings.HasPrefix(detail.Message, f.mine.initiative+" is archived") {
			t.Errorf("%s: message = %q", path, detail.Message)
		}
	}
	wantError(t, f.do(http.MethodPut, alphaPath+"/initiatives/"+f.mine.initiative+"/git",
		`{"branch":"b","base_commit":"`+strings.Repeat("a", 40)+`"}`), http.StatusConflict, codeArchived)
	if w := f.do(http.MethodGet, alphaPath+"/writable", ""); w.Code != http.StatusNoContent {
		t.Errorf("project: got %d %s", w.Code, w.Body)
	}
}

func TestInitiativeGitRoutes(t *testing.T) {
	t.Parallel()
	f := newCloneFixture(t, defaultConfig(t))
	path := alphaPath + "/initiatives/" + f.mine.initiative + "/git"
	ofMilestone := alphaPath + "/work/milestones/" + f.mine.milestone + "/initiative-git"
	read := func(path string) initiativeGitView {
		t.Helper()
		return decoded[initiativeGitView](t, f.do(http.MethodGet, path, ""), http.StatusOK)
	}
	if got := read(path); got != (initiativeGitView{}) {
		t.Errorf("before: %+v", got)
	}
	want := initiativeGitView{Branch: "ralph/shop", BaseCommit: strings.Repeat("b", 40)}
	body := asJSON(t, want)
	for range 2 {
		got := decoded[initiativeGitView](t, f.do(http.MethodPut, path, body), http.StatusOK)
		if got != want {
			t.Errorf("recorded %+v, want %+v", got, want)
		}
	}
	for _, at := range []string{path, ofMilestone} {
		if got := read(at); got != want {
			t.Errorf("%s = %+v, want %+v", at, got, want)
		}
	}
	for _, bad := range []string{
		`{}`, `{"branch":"b"}`, `{"base_commit":"` + want.BaseCommit + `"}`,
		`{"branch":"b","base_commit":"short"}`, `{"branch":"  ","base_commit":"` + want.BaseCommit + `"}`,
		`{"branch":"b","base_commit":"` + want.BaseCommit + `","nope":1}`,
	} {
		wantError(t, f.do(http.MethodPut, path, bad), http.StatusBadRequest, codeInvalid)
	}
	if got := read(path); got != want {
		t.Errorf("after refused records: %+v", got)
	}
	for range 2 {
		if w := f.do(http.MethodDelete, path, ""); w.Code != http.StatusNoContent || w.Body.Len() != 0 {
			t.Errorf("delete: got %d %s", w.Code, w.Body)
		}
	}
	if got := read(path); got != (initiativeGitView{}) {
		t.Errorf("after delete: %+v", got)
	}
}

func TestPullRequestLinkRoute(t *testing.T) {
	t.Parallel()
	f := newCloneFixture(t, defaultConfig(t))
	path := alphaPath + "/milestones/" + f.mine.milestone + "/pull-request-link"
	read := func() milestonePullRequestLink {
		t.Helper()
		return decoded[milestonePullRequestLink](t, f.do(http.MethodGet, path, ""), http.StatusOK)
	}
	record := func(provider string) {
		t.Helper()
		_, number := parseDisplayID(t, f.mine.milestone)
		rec := domain.PullRequestRecord{Provider: provider, Namespace: "o", Repository: "r", Number: 4}
		if err := f.store.SetMilestonePullRequest(t.Context(), number, rec); err != nil {
			t.Fatal(err)
		}
	}
	if got := read(); got.Link != nil {
		t.Errorf("without a pull request: %+v", got.Link)
	}
	record("github")
	want := pullRequestLinkView{ID: "github:o/r#4", Title: "Pull request r#4", URL: "https://github.com/o/r/pull/4"}
	if got := read(); got.Link == nil || *got.Link != want {
		t.Errorf("link = %+v, want %+v", got.Link, want)
	}
	record("nowhere")
	wantError(t, f.do(http.MethodGet, path, ""), http.StatusBadRequest, codeInvalid)
	wantError(t, f.do(http.MethodGet, alphaPath+"/milestones/"+f.mine.oneOffMilestone+"/pull-request-link", ""),
		http.StatusNotFound, codeNotFound)
}

func TestCardTextRoutes(t *testing.T) {
	t.Parallel()
	f := newCloneFixture(t, jiraConfig(t))
	key := func(path string) string {
		t.Helper()
		return decoded[cardKeyView](t, f.do(http.MethodGet, alphaPath+path+"/card-key", ""), http.StatusOK).Key
	}
	request := func(path string) cardRequestView {
		t.Helper()
		return decoded[cardRequestView](t, f.do(http.MethodGet, alphaPath+path+"/card-request", ""), http.StatusOK)
	}
	storeID := func() storeIDView {
		t.Helper()
		return decoded[storeIDView](t, f.do(http.MethodGet, alphaPath+"/store-id", ""), http.StatusOK)
	}

	if got := storeID(); got != (storeIDView{Source: service.StoreIDSourceNone}) {
		t.Errorf("store ID before a card request = %+v", got)
	}
	task := request("/tasks/" + f.mine.task)
	id := storeID()
	if id.Source != service.StoreIDSourceStore || id.StoreID == "" {
		t.Errorf("store ID after a card request = %+v", id)
	}
	want := cardRequestView{
		Kind: "task", ID: f.mine.task, Title: "alpha task", Description: "d\n\n## Acceptance criteria\n\nc",
		Status: "PROPOSED", StoreID: id.StoreID,
		Parent: &cardParentView{Kind: "milestone", ID: f.mine.milestone},
	}
	if task.Parent == nil || *task.Parent != *want.Parent {
		t.Fatalf("task parent = %+v", task.Parent)
	}
	task.Parent = want.Parent
	if task != want {
		t.Errorf("task card request = %+v, want %+v", task, want)
	}
	if got := request("/initiatives/" + f.mine.initiative); got.Parent != nil || got.Title != "alpha issue 1" {
		t.Errorf("initiative card request = %+v", got)
	}
	one := request("/tasks/" + f.mine.oneOff)
	if one.Parent == nil || one.Parent.ID != f.mine.oneOffMilestone {
		t.Errorf("one-off parent = %+v", one.Parent)
	}

	milestonePath, taskPath := "/milestones/"+f.mine.milestone, "/tasks/"+f.mine.task
	if got := key(taskPath); got != "" {
		t.Errorf("key without a card = %q", got)
	}
	_, number := parseDisplayID(t, f.mine.milestone)
	if err := f.store.SaveCard(t.Context(), taskmanager.Record{
		Kind: domain.KindMilestone, EntityID: number, Provider: "jira", Key: "A-2",
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{milestonePath, taskPath} {
		if got := key(path); got != "A-2" {
			t.Errorf("%s: key = %q, want A-2", path, got)
		}
	}

	f.server.services = appservice.NewFactory(f.store, defaultConfig(t), nil)
	for _, path := range []string{milestonePath, "/milestones/M-999"} {
		if got := key(path); got != "" {
			t.Errorf("%s without a task manager: key = %q", path, got)
		}
	}
	if got := request(milestonePath); got.StoreID != "" {
		t.Errorf("store ID in a request without a task manager = %q", got.StoreID)
	}
}

func TestSourceTargetRoutes(t *testing.T) {
	t.Parallel()
	f := newCloneFixture(t, defaultConfig(t))
	resolve := func(id string) sourceTargetView {
		t.Helper()
		return decoded[sourceTargetView](t, f.do(http.MethodGet, alphaPath+"/sources/"+id, ""), http.StatusOK)
	}
	initiative := sourceTargetView{InitiativeID: f.mine.initiative, Display: f.mine.initiative}
	oneOff := sourceTargetView{InitiativeID: f.mine.oneOffInitiative, TaskID: f.mine.oneOff, Display: f.mine.oneOff}
	if got := resolve(f.mine.initiative); got != initiative {
		t.Errorf("initiative = %+v", got)
	}
	if got := resolve(f.mine.oneOff); got != oneOff {
		t.Errorf("one-off = %+v", got)
	}
	for _, id := range []string{f.mine.task, f.mine.milestone, "5"} {
		wantError(t, f.do(http.MethodGet, alphaPath+"/sources/"+id, ""), http.StatusBadRequest, codeInvalid)
	}

	targets := func(path string) []sourceTargetView {
		return list[sourceTargetView](f.identityFixture, alphaPath+path).Items
	}
	if got := targets("/sources/initiatives"); !slices.Equal(got, []sourceTargetView{initiative}) {
		t.Errorf("initiatives = %+v", got)
	}
	if got := targets("/sources/one-off-tasks"); !slices.Equal(got, []sourceTargetView{oneOff}) {
		t.Errorf("one-offs = %+v", got)
	}

	second := f.issueInitiative(f.alpha)
	page := list[sourceTargetView](f.identityFixture, alphaPath+"/sources/initiatives?limit=1")
	rest := list[sourceTargetView](f.identityFixture, alphaPath+"/sources/initiatives?limit=1&cursor="+page.NextCursor)
	if len(rest.Items) != 1 || rest.Items[0].InitiativeID != second || rest.NextCursor != "" {
		t.Errorf("second page = %+v", rest)
	}

	f.archiveInitiativeKeeping(f.mine.initiative)
	if got := targets("/sources/initiatives"); len(got) != 1 || got[0].InitiativeID != second {
		t.Errorf("unarchived = %+v", got)
	}
	if got := targets("/sources/initiatives?include_archived=true"); len(got) != 2 {
		t.Errorf("with archived = %+v", got)
	}
}

// issueInitiative adds another initiative with a source and returns its ID.
func (f *cloneFixture) issueInitiative(p domain.Project) string {
	f.t.Helper()
	ref := issuetracker.Ref{Provider: f.tracker.Name(), Namespace: "o", Repository: "r", Number: 9}
	f.tracker.Set(ref, issuetracker.Issue{Title: "Another", Revision: "1"})
	issue, err := f.tracker.Read(f.t.Context(), ref)
	if err != nil {
		f.t.Fatal(err)
	}
	v, err := f.svc(p).CreateInitiativeFromIssue(f.t.Context(), issue)
	if err != nil {
		f.t.Fatal(err)
	}
	return v.ID
}

func TestPlanFilesRoute(t *testing.T) {
	t.Parallel()
	f := newCloneFixture(t, defaultConfig(t))
	read := func(query string) []planFileView {
		t.Helper()
		w := f.send(f.readerSecret, http.MethodGet, alphaPath+"/plan/files"+query, "")
		return decoded[planFilesView](t, w, http.StatusOK).Files
	}
	files := read("?taken=a&taken=b")

	want, err := plansync.Collect(t.Context(), f.store, f.alpha.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantViews := make([]planFileView, 0, len(want.Files))
	for _, file := range want.Files {
		wantViews = append(wantViews, planFileView{Path: file.Path, Content: string(file.Data)})
	}
	if !slices.Equal(files, wantViews) {
		t.Errorf("files = %+v, want %+v", files, wantViews)
	}
	id, err := store.StoreID(t.Context(), f.store)
	if err != nil {
		t.Fatal(err)
	}
	if id == "a" || id == "b" || !slices.ContainsFunc(files, func(v planFileView) bool { return v.Path == "ids/"+id+".md" }) {
		t.Errorf("no ID file of %q in %+v", id, files)
	}
	for _, file := range files {
		if strings.Contains(file.Content, "beta") {
			t.Errorf("%s holds another project's work", file.Path)
		}
	}
	if again := read(""); !slices.Equal(again, files) {
		t.Errorf("a second read differs: %+v", again)
	}

	_, err = f.svc(f.alpha).CreateDocument(t.Context(), service.DocumentInput{
		Kind: domain.DocNote, Title: "Bytes", Body: "\xff",
	})
	if err != nil {
		t.Fatal(err)
	}
	detail := wantError(t, f.do(http.MethodGet, alphaPath+"/plan/files", ""), http.StatusBadRequest, codeInvalid)
	if !strings.Contains(detail.Message, "documents/") {
		t.Errorf("message = %q, want the file named", detail.Message)
	}
}
