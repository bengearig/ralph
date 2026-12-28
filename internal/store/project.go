package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
)

// ImplicitProject is the project a checkout works in, without a request naming
// it, and that project's primary repository.
type ImplicitProject struct {
	Project    domain.Project
	Repository domain.Repository
}

// EnsureImplicitProject returns the database's only project with its primary
// repository, creating both from name when the database holds no project. A
// database with several projects yields an error wrapping ErrConflict. Finding
// the only project takes no transaction.
func EnsureImplicitProject(ctx context.Context, st Store, name string) (ImplicitProject, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return ImplicitProject{}, fmt.Errorf("project name is empty: %w", domain.ErrInvalid)
	}
	projects, err := st.ListProjects(ctx)
	if err != nil {
		return ImplicitProject{}, fmt.Errorf("list projects: %w", err)
	}
	if len(projects) == 1 {
		return existingImplicitProject(ctx, st, projects[0])
	}
	var out ImplicitProject
	run := func() error {
		return st.InTx(ctx, func(tx Store) error {
			var err error
			out, err = ensureImplicitProject(ctx, tx, name)
			return err
		})
	}
	err = run()
	if errors.Is(err, ErrConflict) {
		// Another process may have created the project first.
		err = run()
	}
	if err != nil {
		return ImplicitProject{}, err
	}
	return out, nil
}

// FindImplicitProject is EnsureImplicitProject without creating: found is false
// when the database holds no project.
func FindImplicitProject(ctx context.Context, st Store) (out ImplicitProject, found bool, err error) {
	projects, err := st.ListProjects(ctx)
	if err != nil {
		return ImplicitProject{}, false, fmt.Errorf("list projects: %w", err)
	}
	switch len(projects) {
	case 0:
		return ImplicitProject{}, false, nil
	case 1:
		out, err = existingImplicitProject(ctx, st, projects[0])
		return out, err == nil, err
	}
	return ImplicitProject{}, false, severalProjectsError(len(projects))
}

// ProjectBySlug returns the project with the slug and its primary repository,
// or an error wrapping ErrNotFound when either is missing. It creates nothing.
func ProjectBySlug(ctx context.Context, st Store, slug string) (ImplicitProject, error) {
	p, err := st.GetProjectBySlug(ctx, slug)
	if err != nil {
		return ImplicitProject{}, err
	}
	return existingImplicitProject(ctx, st, p)
}

// EnsureProject returns the project with the slug and its primary repository,
// creating whichever is missing under name. Finding both takes no transaction.
func EnsureProject(ctx context.Context, st Store, slug, name string) (ImplicitProject, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return ImplicitProject{}, fmt.Errorf("project name is empty: %w", domain.ErrInvalid)
	}
	out, err := ProjectBySlug(ctx, st, slug)
	if !errors.Is(err, ErrNotFound) {
		return out, err
	}
	run := func() error {
		return st.InTx(ctx, func(tx Store) error {
			var err error
			out, err = ensureProject(ctx, tx, slug, name)
			return err
		})
	}
	err = run()
	if errors.Is(err, ErrConflict) {
		// Another process may have created the project first.
		err = run()
	}
	if err != nil {
		return ImplicitProject{}, err
	}
	return out, nil
}

func ensureProject(ctx context.Context, tx Store, slug, name string) (ImplicitProject, error) {
	p, err := tx.GetProjectBySlug(ctx, slug)
	switch {
	case errors.Is(err, ErrNotFound):
		return createProject(ctx, tx, slug, name)
	case err != nil:
		return ImplicitProject{}, err
	}
	out, err := existingImplicitProject(ctx, tx, p)
	if errors.Is(err, ErrNotFound) {
		return createPrimaryRepository(ctx, tx, p, name)
	}
	return out, err
}

func createProject(ctx context.Context, tx Store, slug, name string) (ImplicitProject, error) {
	p := domain.Project{Slug: slug, Name: name}
	if err := tx.CreateProject(ctx, &p); err != nil {
		return ImplicitProject{}, fmt.Errorf("create project %q: %w", slug, err)
	}
	return createPrimaryRepository(ctx, tx, p, name)
}

func createPrimaryRepository(ctx context.Context, tx Store, p domain.Project, name string) (ImplicitProject, error) {
	r := domain.Repository{ProjectID: p.ID, Name: name, BaseBranch: "main", Primary: true}
	if err := tx.CreateRepository(ctx, &r); err != nil {
		return ImplicitProject{}, fmt.Errorf("create repository %q: %w", name, err)
	}
	return ImplicitProject{Project: p, Repository: r}, nil
}

func ensureImplicitProject(ctx context.Context, tx Store, name string) (ImplicitProject, error) {
	projects, err := tx.ListProjects(ctx)
	if err != nil {
		return ImplicitProject{}, fmt.Errorf("list projects: %w", err)
	}
	switch len(projects) {
	case 1:
		return existingImplicitProject(ctx, tx, projects[0])
	case 0:
	default:
		return ImplicitProject{}, severalProjectsError(len(projects))
	}

	slug := domain.Slugify(name)
	if slug == "" {
		slug = "project"
	}
	return createProject(ctx, tx, slug, name)
}

func existingImplicitProject(ctx context.Context, st Store, p domain.Project) (ImplicitProject, error) {
	repos, err := st.ListRepositories(ctx, p.ID)
	if err != nil {
		return ImplicitProject{}, fmt.Errorf("list repositories of project %q: %w", p.Slug, err)
	}
	for _, r := range repos {
		if r.Primary {
			return ImplicitProject{Project: p, Repository: r}, nil
		}
	}
	return ImplicitProject{}, fmt.Errorf("project %q has no primary repository: %w", p.Slug, ErrNotFound)
}

func severalProjectsError(n int) error {
	return fmt.Errorf("the database holds %d projects and one must be selected: %w", n, ErrConflict)
}
