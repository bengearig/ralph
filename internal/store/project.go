package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
)

// ImplicitProject is the one project of a local database and its primary
// repository.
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
	p := domain.Project{Slug: slug, Name: name}
	if err := tx.CreateProject(ctx, &p); err != nil {
		return ImplicitProject{}, fmt.Errorf("create project %q: %w", slug, err)
	}
	r := domain.Repository{ProjectID: p.ID, Name: name, BaseBranch: "main", Primary: true}
	if err := tx.CreateRepository(ctx, &r); err != nil {
		return ImplicitProject{}, fmt.Errorf("create repository %q: %w", name, err)
	}
	return ImplicitProject{Project: p, Repository: r}, nil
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
