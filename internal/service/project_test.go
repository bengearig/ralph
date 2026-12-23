package service

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func repoID(t *testing.T, v RepositoryView) int64 {
	t.Helper()
	id, err := domain.ParseID(domain.KindRepository, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func addRepo(t *testing.T, svc *Service, in RepositoryInput) RepositoryView {
	t.Helper()
	v, err := svc.AddRepository(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func primaryNames(t *testing.T, svc *Service) []string {
	t.Helper()
	p, err := svc.GetProject(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range p.Repositories {
		if r.Primary {
			out = append(out, r.Name)
		}
	}
	return out
}

func TestGetProject(t *testing.T) {
	t.Parallel()
	svc, _, project := projectService(t)
	p, err := svc.GetProject(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != domain.FormatID(domain.KindProject, project.ID) || p.Name != "Project" || p.Slug != project.Slug {
		t.Errorf("project = %+v", p)
	}
	if len(p.Repositories) != 1 {
		t.Fatalf("repositories = %+v, want one", p.Repositories)
	}
	if r := p.Repositories[0]; !r.Primary || r.RemoteURL != "" || r.BaseBranch != "main" || r.Name != "Project" {
		t.Errorf("repository = %+v", r)
	}

	second := addRepo(t, svc, RepositoryInput{Name: "second"})
	third := addRepo(t, svc, RepositoryInput{Name: "third", Primary: true})
	p, err = svc.GetProject(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, r := range p.Repositories {
		order = append(order, r.ID)
	}
	if want := []string{third.ID, p.Repositories[1].ID, second.ID}; !slices.Equal(order, want) || !p.Repositories[0].Primary {
		t.Errorf("order = %v, want primary first then ascending ID %v", order, want)
	}

	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var generic map[string]any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatal(err)
	}
	keys := func(m map[string]any) []string {
		var ks []string
		for k := range m {
			ks = append(ks, k)
		}
		slices.Sort(ks)
		return ks
	}
	if got, want := keys(generic), []string{"id", "name", "repositories", "slug"}; !slices.Equal(got, want) {
		t.Errorf("project JSON keys = %v, want %v", got, want)
	}
	repo := generic["repositories"].([]any)[0].(map[string]any)
	if got, want := keys(repo), []string{"base_branch", "id", "name", "primary", "remote_url"}; !slices.Equal(got, want) {
		t.Errorf("repository JSON keys = %v, want %v", got, want)
	}
}

func TestAddRepository(t *testing.T) {
	t.Parallel()
	svc, _, _ := projectService(t)

	second := addRepo(t, svc, RepositoryInput{Name: " api ", RemoteURL: "git@example.com:o/api.git"})
	if second.Primary || second.Name != "api" || second.BaseBranch != "main" || second.RemoteURL != "git@example.com:o/api.git" {
		t.Errorf("second = %+v", second)
	}
	if got := primaryNames(t, svc); !slices.Equal(got, []string{"Project"}) {
		t.Errorf("primaries = %v, want the original", got)
	}

	third := addRepo(t, svc, RepositoryInput{Name: "web", BaseBranch: "develop", Primary: true})
	if !third.Primary || third.BaseBranch != "develop" {
		t.Errorf("third = %+v", third)
	}
	if got := primaryNames(t, svc); !slices.Equal(got, []string{"web"}) {
		t.Errorf("primaries = %v, want only web", got)
	}

	if _, err := svc.AddRepository(t.Context(), RepositoryInput{Name: "api"}); !errors.Is(err, store.ErrConflict) {
		t.Errorf("duplicate name error = %v, want ErrConflict", err)
	}
	for _, name := range []string{"", "   "} {
		if _, err := svc.AddRepository(t.Context(), RepositoryInput{Name: name}); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("name %q error = %v, want ErrInvalid", name, err)
		}
	}
}

func TestUpdateRepository(t *testing.T) {
	t.Parallel()
	svc, st, _ := projectService(t)
	ctx := t.Context()
	repo := addRepo(t, svc, RepositoryInput{Name: "api", RemoteURL: "u1"})
	other := addRepo(t, svc, RepositoryInput{Name: "web"})
	id := repoID(t, repo)

	v, err := svc.UpdateRepository(ctx, id, RepositoryPatch{Name: strPtr(" renamed ")})
	if err != nil || v.Name != "renamed" || v.RemoteURL != "u1" || v.BaseBranch != "main" {
		t.Errorf("name only = %+v, %v", v, err)
	}
	v, err = svc.UpdateRepository(ctx, id, RepositoryPatch{RemoteURL: strPtr("u2")})
	if err != nil || v.Name != "renamed" || v.RemoteURL != "u2" || v.BaseBranch != "main" {
		t.Errorf("remote only = %+v, %v", v, err)
	}
	v, err = svc.UpdateRepository(ctx, id, RepositoryPatch{BaseBranch: strPtr("trunk")})
	if err != nil || v.Name != "renamed" || v.RemoteURL != "u2" || v.BaseBranch != "trunk" {
		t.Errorf("branch only = %+v, %v", v, err)
	}
	v, err = svc.UpdateRepository(ctx, id, RepositoryPatch{RemoteURL: strPtr("")})
	if err != nil || v.RemoteURL != "" {
		t.Errorf("cleared remote = %+v, %v", v, err)
	}

	if _, err := svc.UpdateRepository(ctx, id, RepositoryPatch{Name: strPtr(" ")}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("blank name error = %v, want ErrInvalid", err)
	}
	if _, err := svc.UpdateRepository(ctx, id, RepositoryPatch{BaseBranch: strPtr("")}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("blank base branch error = %v, want ErrInvalid", err)
	}
	if _, err := svc.UpdateRepository(ctx, id, RepositoryPatch{Name: &other.Name}); !errors.Is(err, store.ErrConflict) {
		t.Errorf("duplicate name error = %v, want ErrConflict", err)
	}

	stranger := domain.Project{Slug: "stranger", Name: "Stranger"}
	mustCreate(t, st.CreateProject(ctx, &stranger))
	foreign := domain.Repository{ProjectID: stranger.ID, Name: "foreign", BaseBranch: "main"}
	mustCreate(t, st.CreateRepository(ctx, &foreign))
	if _, err := svc.UpdateRepository(ctx, foreign.ID, RepositoryPatch{Name: strPtr("x")}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("foreign repository error = %v, want ErrNotFound", err)
	}
	if _, err := svc.UpdateRepository(ctx, 9999, RepositoryPatch{}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("missing repository error = %v, want ErrNotFound", err)
	}
}

func TestRepositoryRemoteURLCredentials(t *testing.T) {
	t.Parallel()
	svc, st, _ := projectService(t)
	ctx := t.Context()
	repo := addRepo(t, svc, RepositoryInput{Name: "api", RemoteURL: "https://example.com/api.git"})
	id := repoID(t, repo)
	before, err := svc.GetProject(ctx)
	if err != nil {
		t.Fatal(err)
	}

	const remote = " https://s3cr3t-token@example.com/app.git "
	_, addErr := svc.AddRepository(ctx, RepositoryInput{Name: "app", RemoteURL: remote, Primary: true})
	_, updateErr := svc.UpdateRepository(ctx, id, RepositoryPatch{
		Name: strPtr("renamed"), RemoteURL: strPtr(remote), BaseBranch: strPtr("trunk"),
	})
	for op, err := range map[string]error{"add": addErr, "update": updateErr} {
		if !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", op, err)
			continue
		}
		for _, part := range []string{"s3cr3t", "example.com", "app.git"} {
			if strings.Contains(err.Error(), part) {
				t.Errorf("%s: the message repeats the URL: %v", op, err)
			}
		}
	}
	after, err := svc.GetProject(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(after.Repositories, before.Repositories) {
		t.Errorf("repositories = %+v, want %+v", after.Repositories, before.Repositories)
	}

	stored := domain.Repository{ProjectID: svc.projectID, Name: "old", RemoteURL: strings.TrimSpace(remote), BaseBranch: "main"}
	mustCreate(t, st.CreateRepository(ctx, &stored))
	v, err := svc.UpdateRepository(ctx, stored.ID, RepositoryPatch{Name: strPtr("older"), BaseBranch: strPtr("trunk")})
	if err != nil || v.Name != "older" || v.BaseBranch != "trunk" || v.RemoteURL != stored.RemoteURL {
		t.Errorf("update of a stored binding = %+v, %v", v, err)
	}
	if v, err = svc.SetPrimaryRepository(ctx, stored.ID); err != nil || !v.Primary || v.RemoteURL != stored.RemoteURL {
		t.Errorf("primary of a stored binding = %+v, %v", v, err)
	}
}

func TestSetPrimaryRepository(t *testing.T) {
	t.Parallel()
	svc, _, _ := projectService(t)
	repo := addRepo(t, svc, RepositoryInput{Name: "api"})
	id := repoID(t, repo)

	for range 2 {
		v, err := svc.SetPrimaryRepository(t.Context(), id)
		if err != nil || !v.Primary || v.ID != repo.ID {
			t.Fatalf("SetPrimaryRepository = %+v, %v", v, err)
		}
		if got := primaryNames(t, svc); !slices.Equal(got, []string{"api"}) {
			t.Errorf("primaries = %v, want only api", got)
		}
	}
	if _, err := svc.SetPrimaryRepository(t.Context(), 9999); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("missing repository error = %v, want ErrNotFound", err)
	}
}

func TestRemoveRepository(t *testing.T) {
	t.Parallel()
	svc, st, project := projectService(t)
	ctx := t.Context()
	primary, err := svc.GetProject(ctx)
	if err != nil {
		t.Fatal(err)
	}
	primaryRepo := primary.Repositories[0]
	spare := addRepo(t, svc, RepositoryInput{Name: "spare"})
	used := addRepo(t, svc, RepositoryInput{Name: "used"})

	err = svc.RemoveRepository(ctx, repoID(t, primaryRepo))
	want := primaryRepo.ID + " is the primary repository; make another one primary first"
	if !errors.Is(err, store.ErrConflict) || err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("primary removal error = %v, want ErrConflict ending %q", err, want)
	}

	init1 := domain.Initiative{ProjectID: project.ID, Slug: "init", Title: "Init"}
	mustCreate(t, st.CreateInitiative(ctx, &init1))
	usedID := repoID(t, used)
	var msIDs []string
	for _, slug := range []string{"a", "b"} {
		m := domain.Milestone{InitiativeID: init1.ID, Slug: slug, Title: slug, Position: len(msIDs) + 1, RepositoryID: &usedID}
		mustCreate(t, st.CreateMilestone(ctx, &m))
		msIDs = append(msIDs, domain.FormatID(domain.KindMilestone, m.ID))
	}
	err = svc.RemoveRepository(ctx, usedID)
	want = used.ID + " is used by " + strings.Join(msIDs, ", ")
	if !errors.Is(err, store.ErrConflict) || err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("referenced removal error = %v, want ErrConflict ending %q", err, want)
	}

	if err := svc.RemoveRepository(ctx, repoID(t, spare)); err != nil {
		t.Fatal(err)
	}
	p, err := svc.GetProject(ctx)
	if err != nil || len(p.Repositories) != 2 {
		t.Errorf("repositories after removal = %+v, %v", p.Repositories, err)
	}
	if err := svc.RemoveRepository(ctx, repoID(t, spare)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("second removal error = %v, want ErrNotFound", err)
	}
}

func TestProjectOperationsAreScoped(t *testing.T) {
	t.Parallel()
	st, a, b := twoWorlds(t)
	ctx := t.Context()
	svcA := newService(t, st, a.project.ID)
	svcB := newService(t, st, b.project.ID)

	// The second project was created without repositories.
	pb, err := svcB.GetProject(ctx)
	if err != nil || pb.Name != "Project B" || len(pb.Repositories) != 0 {
		t.Fatalf("project B = %+v, %v", pb, err)
	}
	bRepo := addRepo(t, svcB, RepositoryInput{Name: "b-repo"})
	if !bRepo.Primary {
		t.Errorf("first repository of project B = %+v, want primary", bRepo)
	}
	pa, err := svcA.GetProject(ctx)
	if err != nil || len(pa.Repositories) != 1 || pa.Repositories[0].Name != "Project A" {
		t.Fatalf("project A = %+v, %v", pa, err)
	}
	aID := repoID(t, pa.Repositories[0])
	bID := repoID(t, bRepo)

	if _, err := svcB.UpdateRepository(ctx, aID, RepositoryPatch{Name: strPtr("x")}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("UpdateRepository error = %v, want ErrNotFound", err)
	}
	if _, err := svcB.SetPrimaryRepository(ctx, aID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SetPrimaryRepository error = %v, want ErrNotFound", err)
	}
	if err := svcB.RemoveRepository(ctx, aID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RemoveRepository error = %v, want ErrNotFound", err)
	}
	if err := svcA.RemoveRepository(ctx, bID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RemoveRepository of B's repository by A error = %v, want ErrNotFound", err)
	}
	// The same repository name is free in another project.
	if _, err := svcA.AddRepository(ctx, RepositoryInput{Name: "b-repo"}); err != nil {
		t.Errorf("AddRepository with B's name: %v", err)
	}
	if pb, _ := svcB.GetProject(ctx); len(pb.Repositories) != 1 {
		t.Errorf("project B repositories = %+v, want one", pb.Repositories)
	}
}
