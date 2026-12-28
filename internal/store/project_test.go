package store_test

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

func openProjectStore(t *testing.T, path string) *sqlite.Store {
	t.Helper()
	s, err := sqlite.Open(t.Context(), path, sqlite.WithoutSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func newProjectStore(t *testing.T) *sqlite.Store {
	t.Helper()
	return openProjectStore(t, filepath.Join(t.TempDir(), "ralph.db"))
}

func TestEnsureImplicitProjectCreates(t *testing.T) {
	t.Parallel()
	s := newProjectStore(t)
	got, err := store.EnsureImplicitProject(t.Context(), s, "My Repo")
	if err != nil {
		t.Fatal(err)
	}
	if got.Project.ID == 0 || got.Project.Slug != "my-repo" || got.Project.Name != "My Repo" {
		t.Errorf("project = %+v", got.Project)
	}
	r := got.Repository
	if r.ID == 0 || r.ProjectID != got.Project.ID || r.Name != "My Repo" || r.BaseBranch != "main" || r.RemoteURL != "" || !r.Primary {
		t.Errorf("repository = %+v", r)
	}
}

func TestEnsureImplicitProjectIsIdempotent(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newProjectStore(t)
	first, err := store.EnsureImplicitProject(ctx, s, "My Repo")
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.EnsureImplicitProject(ctx, s, "My Repo")
	if err != nil {
		t.Fatal(err)
	}
	if second.Project.ID != first.Project.ID || second.Repository.ID != first.Repository.ID {
		t.Errorf("second = %+v, first = %+v", second, first)
	}
	projects, err := s.ListProjects(ctx)
	if err != nil || len(projects) != 1 {
		t.Fatalf("ListProjects = %v, %v", projects, err)
	}
	repos, err := s.ListRepositories(ctx, first.Project.ID)
	if err != nil || len(repos) != 1 {
		t.Fatalf("ListRepositories = %v, %v", repos, err)
	}
}

func TestEnsureImplicitProjectExistingTakesNoWriteLock(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "ralph.db")
	writer := openProjectStore(t, path)
	want, err := store.EnsureImplicitProject(ctx, writer, "My Repo")
	if err != nil {
		t.Fatal(err)
	}
	err = writer.InTx(ctx, func(tx store.Store) error {
		if _, err := tx.SetMetaIfAbsent(ctx, "holder", "writer"); err != nil {
			return err
		}
		reader, err := sqlite.Open(ctx, path, sqlite.WithoutSync(), sqlite.WithBusyTimeout(0))
		if err != nil {
			t.Errorf("Open: %v", err)
			return nil
		}
		defer func() { _ = reader.Close() }()
		got, err := store.EnsureImplicitProject(ctx, reader, "Other Name")
		if err != nil || got.Project.ID != want.Project.ID || got.Repository.ID != want.Repository.ID {
			t.Errorf("got %+v, %v, want %+v", got, err, want)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestEnsureImplicitProjectBlankName(t *testing.T) {
	t.Parallel()
	s := newProjectStore(t)
	for _, name := range []string{"", "   "} {
		if _, err := store.EnsureImplicitProject(t.Context(), s, name); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("name %q: err = %v, want ErrInvalid", name, err)
		}
	}
	projects, err := s.ListProjects(t.Context())
	if err != nil || len(projects) != 0 {
		t.Errorf("ListProjects = %v, %v", projects, err)
	}
}

func TestEnsureImplicitProjectSlugFallback(t *testing.T) {
	t.Parallel()
	s := newProjectStore(t)
	got, err := store.EnsureImplicitProject(t.Context(), s, "###")
	if err != nil {
		t.Fatal(err)
	}
	if got.Project.Slug != "project" || got.Project.Name != "###" {
		t.Errorf("project = %+v", got.Project)
	}
}

func TestEnsureImplicitProjectSeveralProjects(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newProjectStore(t)
	for _, slug := range []string{"one", "two"} {
		p := domain.Project{Slug: slug, Name: slug}
		if err := s.CreateProject(ctx, &p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.EnsureImplicitProject(ctx, s, "My Repo"); !errors.Is(err, store.ErrConflict) {
		t.Errorf("err = %v, want ErrConflict", err)
	}
}

func TestEnsureImplicitProjectNoPrimary(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newProjectStore(t)
	p := domain.Project{Slug: "solo", Name: "Solo"}
	if err := s.CreateProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	if _, err := store.EnsureImplicitProject(ctx, s, "My Repo"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestEnsureImplicitProjectRace(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "ralph.db")
	handles := []*sqlite.Store{openProjectStore(t, path), openProjectStore(t, path)}

	const calls = 8
	var wg sync.WaitGroup
	ids := make([]int64, calls)
	errs := make([]error, calls)
	for i := range calls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := store.EnsureImplicitProject(ctx, handles[i%len(handles)], "My Repo")
			ids[i], errs[i] = got.Project.ID, err
		}()
	}
	wg.Wait()

	for i := range calls {
		if errs[i] != nil {
			t.Fatalf("call %d: %v", i, errs[i])
		}
		if ids[i] != ids[0] {
			t.Errorf("call %d: project ID %d, want %d", i, ids[i], ids[0])
		}
	}
	projects, err := handles[0].ListProjects(ctx)
	if err != nil || len(projects) != 1 {
		t.Fatalf("ListProjects = %v, %v", projects, err)
	}
}

func TestEnsureProject(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newProjectStore(t)

	if _, err := store.ProjectBySlug(ctx, s, "alpha"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ProjectBySlug of nothing = %v, want ErrNotFound", err)
	}
	if _, err := store.EnsureProject(ctx, s, "alpha", "  "); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("blank name = %v, want ErrInvalid", err)
	}
	if projects, err := s.ListProjects(ctx); err != nil || len(projects) != 0 {
		t.Fatalf("ListProjects = %v, %v, want none", projects, err)
	}

	alpha, err := store.EnsureProject(ctx, s, "alpha", " My Repo ")
	if err != nil {
		t.Fatal(err)
	}
	p, r := alpha.Project, alpha.Repository
	if p.Slug != "alpha" || p.Name != "My Repo" || r.ProjectID != p.ID || r.Name != "My Repo" || r.BaseBranch != "main" || !r.Primary {
		t.Errorf("created %+v", alpha)
	}
	for _, get := range []func() (store.ImplicitProject, error){
		func() (store.ImplicitProject, error) { return store.EnsureProject(ctx, s, "alpha", "Other name") },
		func() (store.ImplicitProject, error) { return store.ProjectBySlug(ctx, s, "alpha") },
	} {
		got, err := get()
		if err != nil || got.Project.ID != p.ID || got.Project.Name != "My Repo" || got.Repository.ID != r.ID {
			t.Errorf("existing = %+v, %v; want %+v", got, err, alpha)
		}
	}
	beta, err := store.EnsureProject(ctx, s, "beta", "My Repo")
	if err != nil || beta.Project.ID == p.ID || beta.Project.Slug != "beta" {
		t.Errorf("second project = %+v, %v", beta, err)
	}
}

// A project the server creates has no repository.
func TestEnsureProjectAddsTheMissingRepository(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newProjectStore(t)
	p := domain.Project{Slug: "solo", Name: "Solo"}
	if err := s.CreateProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ProjectBySlug(ctx, s, "solo"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ProjectBySlug = %v, want ErrNotFound", err)
	}
	got, err := store.EnsureProject(ctx, s, "solo", "My Repo")
	if err != nil {
		t.Fatal(err)
	}
	if got.Project.ID != p.ID || got.Project.Name != "Solo" || got.Repository.Name != "My Repo" || !got.Repository.Primary {
		t.Errorf("got %+v", got)
	}
}

func TestDoctorFindImplicitProject(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := newProjectStore(t)

	if _, found, err := store.FindImplicitProject(ctx, st); found || err != nil {
		t.Fatalf("empty database: found %v, err %v", found, err)
	}
	if projects, err := st.ListProjects(ctx); err != nil || len(projects) != 0 {
		t.Fatalf("projects = %v, %v; want none created", projects, err)
	}
	created, err := store.EnsureImplicitProject(ctx, st, "demo")
	if err != nil {
		t.Fatal(err)
	}
	got, found, err := store.FindImplicitProject(ctx, st)
	if err != nil || !found || got.Project.ID != created.Project.ID || got.Repository.ID != created.Repository.ID {
		t.Fatalf("one project = %+v, %v, %v, want %+v", got, found, err, created)
	}
	if err := st.CreateProject(ctx, &domain.Project{Slug: "other", Name: "other"}); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.FindImplicitProject(ctx, st); found || !errors.Is(err, store.ErrConflict) {
		t.Errorf("several projects: found %v, err %v, want ErrConflict", found, err)
	}
}
