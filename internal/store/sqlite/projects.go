package sqlite

import (
	"context"
	"fmt"

	"github.com/bengearig/ralph/internal/domain"
)

const projectColumns = `id, stable_id, slug, name, created_at, updated_at`

type scanner interface{ Scan(dest ...any) error }

func scanProject(row scanner) (domain.Project, error) {
	var p domain.Project
	var created, updated string
	if err := row.Scan(&p.ID, &p.StableID, &p.Slug, &p.Name, &created, &updated); err != nil {
		return domain.Project{}, err
	}
	var err error
	if p.CreatedAt, err = parseTime(created); err != nil {
		return domain.Project{}, err
	}
	if p.UpdatedAt, err = parseTime(updated); err != nil {
		return domain.Project{}, err
	}
	return p, nil
}

// stableID returns id, or a new one when id is empty, and rejects a malformed one.
func stableID(id string) (string, error) {
	if id == "" {
		return domain.NewStableID()
	}
	return id, domain.ValidStableID(id)
}

// CreateProject stores a project.
func (s *Store) CreateProject(ctx context.Context, p *domain.Project) error {
	if err := p.Validate(); err != nil {
		return err
	}
	sid, err := stableID(p.StableID)
	if err != nil {
		return err
	}
	now := s.now().UTC()
	res, err := s.q.ExecContext(ctx,
		`INSERT INTO projects (stable_id, slug, name, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		sid, p.Slug, p.Name, formatTime(now), formatTime(now))
	if err != nil {
		return mapError(err, fmt.Sprintf("creating project %q", p.Slug), false)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("creating project %q: %w", p.Slug, err)
	}
	p.ID, p.StableID, p.CreatedAt, p.UpdatedAt = id, sid, now, now
	return nil
}

// UpdateProject writes the name.
func (s *Store) UpdateProject(ctx context.Context, p *domain.Project) error {
	if err := p.Validate(); err != nil {
		return err
	}
	what := fmt.Sprintf("updating project %d", p.ID)
	now := s.now().UTC()
	res, err := s.q.ExecContext(ctx,
		`UPDATE projects SET name = ?, updated_at = ? WHERE id = ?`, p.Name, formatTime(now), p.ID)
	if err != nil {
		return mapError(err, what, false)
	}
	if err := affectedOne(res, what); err != nil {
		return err
	}
	p.UpdatedAt = now
	return nil
}

// GetProject returns the project with the ID.
func (s *Store) GetProject(ctx context.Context, id int64) (domain.Project, error) {
	p, err := scanProject(s.q.QueryRowContext(ctx, `SELECT `+projectColumns+` FROM projects WHERE id = ?`, id))
	return p, mapError(err, fmt.Sprintf("project %d", id), false)
}

// GetProjectBySlug returns the project with the slug.
func (s *Store) GetProjectBySlug(ctx context.Context, slug string) (domain.Project, error) {
	p, err := scanProject(s.q.QueryRowContext(ctx, `SELECT `+projectColumns+` FROM projects WHERE slug = ?`, slug))
	return p, mapError(err, fmt.Sprintf("project %q", slug), false)
}

// ListProjects returns every project in ascending ID order.
func (s *Store) ListProjects(ctx context.Context) ([]domain.Project, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT `+projectColumns+` FROM projects ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("listing projects: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []domain.Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, fmt.Errorf("listing projects: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing projects: %w", err)
	}
	return out, nil
}
