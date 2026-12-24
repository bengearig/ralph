package service

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

type repoEnv struct {
	gitEnv
	api int64
}

// newRepoEnv is newGitEnv with a second repository "api", and another project
// with a repository "foreign".
func newRepoEnv(t *testing.T) repoEnv {
	t.Helper()
	e := repoEnv{gitEnv: newGitEnv(t)}
	v, err := e.svc.AddRepository(t.Context(), RepositoryInput{Name: "api"})
	if err != nil {
		t.Fatalf("AddRepository: %v", err)
	}
	e.api = numericID(t, domain.KindRepository, v.ID)
	other := domain.Project{Slug: "other", Name: "Other"}
	if err := e.st.CreateProject(t.Context(), &other); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if _, err := newService(t, e.st, other.ID).AddRepository(t.Context(), RepositoryInput{Name: "foreign"}); err != nil {
		t.Fatalf("AddRepository: %v", err)
	}
	return e
}

func (e repoEnv) wantRepository(t *testing.T, milestone int64, want *int64) {
	t.Helper()
	m, err := e.st.GetMilestone(t.Context(), milestone)
	if err != nil {
		t.Fatalf("GetMilestone: %v", err)
	}
	if !sameID(m.RepositoryID, want) {
		t.Errorf("RepositoryID = %v, want %v", m.RepositoryID, want)
	}
}

func TestMilestoneRepository(t *testing.T) {
	t.Parallel()
	e := newRepoEnv(t)
	ctx := t.Context()

	unset := newMilestone(t, e.svc, MilestoneInput{InitiativeID: e.initiative, Title: "Unset"})
	primary := newMilestone(t, e.svc, MilestoneInput{InitiativeID: e.initiative, Title: "Primary", Repository: testRepository(t, e)})
	set := newMilestone(t, e.svc, MilestoneInput{InitiativeID: e.initiative, Title: "Set", Repository: " api "})
	for _, v := range []MilestoneView{unset, primary} {
		if v.Repository != "" {
			t.Errorf("%s repository = %q, want none", v.Title, v.Repository)
		}
		e.wantRepository(t, milestoneID(t, v), nil)
	}
	if set.Repository != "api" {
		t.Errorf("repository = %q, want api", set.Repository)
	}
	id := milestoneID(t, set)
	e.wantRepository(t, id, &e.api)

	got, err := e.svc.GetMilestone(ctx, id)
	if err != nil || got.Repository != "api" {
		t.Errorf("GetMilestone = %q, %v", got.Repository, err)
	}
	list, err := e.svc.ListMilestones(ctx, e.initiative, ListOptions{})
	if err != nil || list[len(list)-1].Repository != "api" || list[0].Repository != "" {
		t.Errorf("ListMilestones = %+v, %v", list, err)
	}
	status, err := e.svc.Status(ctx, e.initiative, ListOptions{})
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if ms := status.Initiatives[0].Milestones; ms[len(ms)-1].Repository != "api" {
		t.Errorf("Status milestones = %+v", ms)
	}

	cleared, err := e.svc.UpdateMilestone(ctx, id, MilestonePatch{Repository: strPtr("")})
	if err != nil || cleared.Repository != "" {
		t.Fatalf("clear = %q, %v", cleared.Repository, err)
	}
	e.wantRepository(t, id, nil)
	moved, err := e.svc.UpdateMilestone(ctx, id, MilestonePatch{Repository: strPtr("api")})
	if err != nil || moved.Repository != "api" {
		t.Fatalf("set = %q, %v", moved.Repository, err)
	}
	e.wantRepository(t, id, &e.api)

	before := allEvents(t, e)
	if _, err := e.svc.UpdateMilestone(ctx, id, MilestonePatch{Repository: strPtr("api")}); err != nil {
		t.Fatalf("same repository: %v", err)
	}
	if got := allEvents(t, e); got != before {
		t.Errorf("unchanged repository recorded %d events", got-before)
	}

	for _, name := range []string{"nope", "foreign", "API"} {
		_, err := e.svc.CreateMilestone(ctx, MilestoneInput{InitiativeID: e.initiative, Title: "Bad", Repository: name})
		if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), `"`+name+`"`) {
			t.Errorf("create in %q = %v, want ErrInvalid naming it", name, err)
		}
		if _, err := e.svc.UpdateMilestone(ctx, id, MilestonePatch{Repository: &name}); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("update to %q = %v, want ErrInvalid", name, err)
		}
	}
	e.wantRepository(t, id, &e.api)
}

func TestMilestoneRepositoryOfWork(t *testing.T) {
	t.Parallel()
	e := newRepoEnv(t)
	ctx := t.Context()
	url, branch := "https://example.com/acme/api.git", "trunk"
	if _, err := e.svc.UpdateRepository(ctx, e.api, RepositoryPatch{RemoteURL: &url, BaseBranch: &branch}); err != nil {
		t.Fatalf("UpdateRepository: %v", err)
	}
	p, err := e.svc.GetProject(ctx)
	if err != nil || len(p.Repositories) != 2 {
		t.Fatalf("GetProject = %+v, %v", p, err)
	}
	primary, api := p.Repositories[0], p.Repositories[1]
	if !primary.Primary || api.Name != "api" || api.Primary || api.RemoteURL != url || api.BaseBranch != branch {
		t.Fatalf("repositories = %+v", p.Repositories)
	}

	oneOff := func(repository string) int64 {
		t.Helper()
		v, err := e.svc.CreateOneOff(ctx, OneOffInput{Title: "Fix", Description: "d", AcceptanceCriteria: "c", Repository: repository})
		if err != nil {
			t.Fatalf("CreateOneOff: %v", err)
		}
		task, err := e.st.GetTask(ctx, taskIDOf(t, v))
		if err != nil {
			t.Fatalf("GetTask: %v", err)
		}
		return task.MilestoneID
	}
	secondary := milestoneID(t, newMilestone(t, e.svc, MilestoneInput{InitiativeID: e.initiative, Title: "Set", Repository: "api"}))
	plainOneOff, apiOneOff := oneOff(""), oneOff("api")

	for name, tc := range map[string]struct {
		milestone int64
		want      RepositoryView
	}{
		"primary":              {e.milestone, primary},
		"secondary":            {secondary, api},
		"one-off":              {plainOneOff, primary},
		"one-off in secondary": {apiOneOff, api},
	} {
		if got, err := e.svc.MilestoneRepository(ctx, tc.milestone); err != nil || got != tc.want {
			t.Errorf("%s: MilestoneRepository = %+v, %v, want %+v", name, got, err, tc.want)
		}
	}
	if _, err := e.svc.MilestoneRepository(ctx, 9999); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown milestone = %v, want ErrNotFound", err)
	}
}

func TestWorkReadsIncludeOneOffs(t *testing.T) {
	t.Parallel()
	e := newGitEnv(t)
	ctx := t.Context()
	v, id := newOneOff(t, e.svc, "Fix")
	task, err := e.st.GetTask(ctx, id)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	hidden := task.MilestoneID
	m, err := e.st.GetMilestone(ctx, hidden)
	if err != nil {
		t.Fatalf("GetMilestone: %v", err)
	}

	if _, err := e.svc.GetMilestone(ctx, hidden); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GetMilestone = %v, want ErrNotFound", err)
	}
	if _, err := e.svc.ListTasks(ctx, TaskFilter{MilestoneID: hidden}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("ListTasks = %v, want ErrNotFound", err)
	}
	if _, err := e.svc.InitiativeGit(ctx, m.InitiativeID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("InitiativeGit = %v, want ErrNotFound", err)
	}

	if got, err := e.svc.WorkMilestone(ctx, hidden); err != nil || milestoneID(t, got) != hidden || !got.Implicit {
		t.Errorf("WorkMilestone = %+v, %v", got, err)
	}
	all, err := e.svc.WorkMilestones(ctx, 0, ListOptions{})
	if err != nil || len(all) != 2 {
		t.Errorf("WorkMilestones = %+v, %v, want the milestone and the one-off's", all, err)
	}
	if ts, err := e.svc.WorkTasks(ctx, TaskFilter{MilestoneID: hidden}); err != nil || len(ts) != 1 || ts[0].ID != v.ID {
		t.Errorf("WorkTasks = %+v, %v", ts, err)
	}
	if g, err := e.svc.MilestoneInitiativeGit(ctx, hidden); err != nil || g != (domain.InitiativeGit{}) {
		t.Errorf("MilestoneInitiativeGit = %+v, %v", g, err)
	}
	if done, err := e.svc.RecordMilestoneMerged(ctx, hidden, time.Now()); err != nil || !done {
		t.Errorf("RecordMilestoneMerged = %t, %v", done, err)
	}
	if _, err := e.svc.GetMilestone(ctx, hidden); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GetMilestone afterwards = %v, want ErrNotFound", err)
	}

	want := domain.InitiativeGit{Branch: "ralph/initiative/i", BaseCommit: hashOf('a')}
	mustCreate(t, e.svc.RecordInitiativeGit(ctx, e.initiative, want))
	if g, err := e.svc.InitiativeGit(ctx, e.initiative); err != nil || g != want {
		t.Errorf("InitiativeGit = %+v, %v, want %+v", g, err, want)
	}
	if g, err := e.svc.MilestoneInitiativeGit(ctx, e.milestone); err != nil || g != want {
		t.Errorf("MilestoneInitiativeGit = %+v, %v, want %+v", g, err, want)
	}
}

// testRepository is the name of the primary repository.
func testRepository(t *testing.T, e repoEnv) string {
	t.Helper()
	p, err := e.svc.GetProject(t.Context())
	if err != nil || len(p.Repositories) == 0 || !p.Repositories[0].Primary {
		t.Fatalf("GetProject = %+v, %v", p, err)
	}
	return p.Repositories[0].Name
}

func allEvents(t *testing.T, e repoEnv) int {
	t.Helper()
	es, err := e.st.ListEvents(t.Context(), e.svc.projectID, event.Filter{Limit: 1000})
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	return len(es)
}

func TestMilestoneRepositoryKeptOnceRecorded(t *testing.T) {
	t.Parallel()
	records := map[string]func(t *testing.T, e repoEnv){
		"branch": func(t *testing.T, e repoEnv) {
			mustCreate(t, e.svc.RecordMilestoneGit(t.Context(), e.milestone, domain.MilestoneGit{Branch: "b"}))
		},
		"base and head": func(t *testing.T, e repoEnv) {
			g := domain.MilestoneGit{Branch: "b", BaseCommit: hashOf('a'), HeadCommit: hashOf('b')}
			mustCreate(t, e.svc.RecordMilestoneGit(t.Context(), e.milestone, g))
		},
		"task commit": func(t *testing.T, e repoEnv) {
			mustCreate(t, e.svc.RecordTaskCommit(t.Context(), e.task, hashOf('c')))
		},
		"pull request": func(t *testing.T, e repoEnv) {
			pr := domain.PullRequestRecord{Provider: "github", Namespace: "acme", Repository: "widgets", Number: 1}
			mustCreate(t, e.svc.RecordMilestonePullRequest(t.Context(), e.milestone, pr))
		},
	}
	for name, record := range records {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newRepoEnv(t)
			record(t, e)
			title := "Renamed"
			_, err := e.svc.UpdateMilestone(t.Context(), e.milestone, MilestonePatch{Title: &title, Repository: strPtr("api")})
			if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), milestoneRef(e.milestone)) {
				t.Fatalf("err = %v, want ErrConflict naming the milestone", err)
			}
			e.wantRepository(t, e.milestone, nil)
			if v, err := e.svc.GetMilestone(t.Context(), e.milestone); err != nil || v.Title == title {
				t.Errorf("milestone = %+v, %v, want it unchanged", v, err)
			}
			// Naming where it already is changes nothing, so is allowed.
			for _, same := range []string{"", testRepository(t, e)} {
				if _, err := e.svc.UpdateMilestone(t.Context(), e.milestone, MilestonePatch{Repository: &same}); err != nil {
					t.Errorf("update to %q: %v", same, err)
				}
			}
		})
	}
}

func TestOneOffRepository(t *testing.T) {
	t.Parallel()
	e := newRepoEnv(t)
	ctx := t.Context()

	create := func(repository string) (TaskView, int64) {
		t.Helper()
		v, err := e.svc.CreateOneOff(ctx, OneOffInput{Title: "Fix", Description: "d", AcceptanceCriteria: "c", Repository: repository})
		if err != nil {
			t.Fatalf("CreateOneOff: %v", err)
		}
		return v, taskIDOf(t, v)
	}
	plain, plainID := create("")
	v, id := create("api")
	if plain.Repository != "" || v.Repository != "api" {
		t.Errorf("repositories = %q, %q", plain.Repository, v.Repository)
	}
	if got, err := e.svc.GetTask(ctx, id); err != nil || got.Repository != "api" {
		t.Errorf("GetTask = %q, %v", got.Repository, err)
	}
	listed, err := e.svc.ListOneOffTasks(ctx, ListOptions{})
	if err != nil || len(listed) != 2 || listed[0].Repository != "" || listed[1].Repository != "api" {
		t.Errorf("ListOneOffTasks = %+v, %v", listed, err)
	}
	status, err := e.svc.Status(ctx, 0, ListOptions{})
	if err != nil || len(status.OneOffTasks) != 2 || status.OneOffTasks[1].Repository != "api" {
		t.Errorf("Status one-offs = %+v, %v", status.OneOffTasks, err)
	}
	if moved, err := e.svc.SetTaskStatus(ctx, id, domain.StatusInProgress, ""); err != nil || moved.Repository != "api" {
		t.Errorf("SetTaskStatus = %q, %v", moved.Repository, err)
	}

	before := allEvents(t, e)
	for _, name := range []string{"nope", "foreign"} {
		if _, err := e.svc.CreateOneOff(ctx, OneOffInput{Title: "Bad", Repository: name}); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("create in %q = %v, want ErrInvalid", name, err)
		}
		if _, err := e.svc.ConvertOneOff(ctx, id, ConvertInput{Repository: &name}); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("convert to %q = %v, want ErrInvalid", name, err)
		}
	}
	if got := allEvents(t, e); got != before {
		t.Errorf("refusals recorded %d events", got-before)
	}

	// The repository removal names the one-off, not its hidden milestone.
	err = e.svc.RemoveRepository(ctx, e.api)
	if !errors.Is(err, store.ErrConflict) || !strings.HasSuffix(err.Error(), "is used by "+v.ID) {
		t.Errorf("RemoveRepository = %v, want it used by %s", err, v.ID)
	}

	kept, err := e.svc.ConvertOneOff(ctx, id, ConvertInput{})
	if err != nil || kept.Milestone.Repository != "api" || kept.Task.Repository != "" {
		t.Errorf("convert keeping = %+v, %v", kept, err)
	}
	set, err := e.svc.ConvertOneOff(ctx, plainID, ConvertInput{Repository: strPtr("api")})
	if err != nil || set.Milestone.Repository != "api" {
		t.Errorf("convert setting = %+v, %v", set.Milestone, err)
	}
	e.wantRepository(t, milestoneID(t, set.Milestone), &e.api)

	_, clearID := create("api")
	cleared, err := e.svc.ConvertOneOff(ctx, clearID, ConvertInput{Repository: strPtr("")})
	if err != nil || cleared.Milestone.Repository != "" {
		t.Errorf("convert clearing = %+v, %v", cleared.Milestone, err)
	}
	e.wantRepository(t, milestoneID(t, cleared.Milestone), nil)
}

func TestConvertOneOffRepositoryKeptOnceRecorded(t *testing.T) {
	t.Parallel()
	e := newRepoEnv(t)
	ctx := t.Context()
	v, id := newOneOff(t, e.svc, "Fix")
	mustCreate(t, e.svc.RecordTaskCommit(ctx, id, hashOf('a')))

	_, err := e.svc.ConvertOneOff(ctx, id, ConvertInput{Repository: strPtr("api")})
	if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), v.ID) {
		t.Fatalf("err = %v, want ErrConflict naming %s", err, v.ID)
	}
	if got, err := e.svc.GetTask(ctx, id); err != nil || !got.OneOff || got.Repository != "" {
		t.Errorf("task = %+v, %v, want an unchanged one-off", got, err)
	}
}
