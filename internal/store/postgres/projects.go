package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

const projectColumns = `id, stable_id, slug, name, created_at, updated_at, archived_at`

func scanProject(row pgx.Row) (domain.Project, error) {
	var p domain.Project
	var created, updated string
	var archived *string
	if err := row.Scan(&p.ID, &p.StableID, &p.Slug, &p.Name, &created, &updated, &archived); err != nil {
		return domain.Project{}, err
	}
	var err error
	if p.CreatedAt, err = parseTime(created); err != nil {
		return domain.Project{}, err
	}
	if p.UpdatedAt, err = parseTime(updated); err != nil {
		return domain.Project{}, err
	}
	if archived != nil {
		if p.ArchivedAt, err = parseTime(*archived); err != nil {
			return domain.Project{}, err
		}
	}
	return p, nil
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
	what := fmt.Sprintf("creating project %q", p.Slug)
	if err := checkText(what, p.Name); err != nil {
		return err
	}
	var id int64
	var now time.Time
	err = s.write(ctx, func(tx *Store) error {
		now = time.Now().UTC()
		return mapError(tx.q.QueryRow(ctx,
			`INSERT INTO projects (stable_id, slug, name, created_at, updated_at) VALUES ($1, $2, $3, $4, $5) RETURNING id`,
			sid, p.Slug, p.Name, formatTime(now), formatTime(now)).Scan(&id), what, false)
	})
	if err != nil {
		return err
	}
	p.ID, p.StableID, p.CreatedAt, p.UpdatedAt, p.ArchivedAt = id, sid, now, now, time.Time{}
	return nil
}

// UpdateProject writes the name.
func (s *Store) UpdateProject(ctx context.Context, p *domain.Project) error {
	if err := p.Validate(); err != nil {
		return err
	}
	what := fmt.Sprintf("updating project %d", p.ID)
	if err := checkText(what, p.Name); err != nil {
		return err
	}
	var now time.Time
	err := s.write(ctx, func(tx *Store) error {
		now = time.Now().UTC()
		tag, err := tx.q.Exec(ctx,
			`UPDATE projects SET name = $1, updated_at = $2 WHERE id = $3`, p.Name, formatTime(now), p.ID)
		if err != nil {
			return mapError(err, what, false)
		}
		return affectedOne(tag, what)
	})
	if err != nil {
		return err
	}
	p.UpdatedAt = now
	return nil
}

// SetProjectArchived sets or, with a zero time, clears the archive time.
func (s *Store) SetProjectArchived(ctx context.Context, id int64, at time.Time) error {
	what := fmt.Sprintf("archiving project %d", id)
	return s.write(ctx, func(tx *Store) error {
		tag, err := tx.q.Exec(ctx, `UPDATE projects SET archived_at = $1 WHERE id = $2`, nullableTime(at), id)
		if err != nil {
			return mapError(err, what, false)
		}
		return affectedOne(tag, what)
	})
}

// countContents counts the rows of project $1 that are reported as resources,
// card records aside.
const countContents = `SELECT
	(SELECT COUNT(*) FROM repositories WHERE project_id = $1),
	(SELECT COUNT(*) FROM initiatives WHERE project_id = $1 AND NOT implicit),
	(SELECT COUNT(*) FROM milestones m JOIN initiatives i ON i.id = m.initiative_id
		WHERE i.project_id = $1 AND NOT i.implicit),
	(SELECT COUNT(*) FROM tasks t JOIN milestones m ON m.id = t.milestone_id
		JOIN initiatives i ON i.id = m.initiative_id WHERE i.project_id = $1),
	(SELECT COUNT(*) FROM task_notes n JOIN tasks t ON t.id = n.task_id JOIN milestones m ON m.id = t.milestone_id
		JOIN initiatives i ON i.id = m.initiative_id WHERE i.project_id = $1),
	(SELECT COUNT(*) FROM documents WHERE project_id = $1),
	(SELECT COUNT(*) FROM imports WHERE project_id = $1),
	(SELECT COUNT(*) FROM card_jobs WHERE project_id = $1),
	(SELECT COUNT(*) FROM initiative_sources s JOIN initiatives i ON i.id = s.initiative_id WHERE i.project_id = $1),
	(SELECT COUNT(*) FROM events WHERE project_id = $1),
	(SELECT COUNT(*) FROM webhook_subscriptions WHERE project_id = $1),
	(SELECT COUNT(*) FROM project_access WHERE project_id = $1)`

// deletedCards matches the card records that go with project $1: those of its
// resources, and those left by resources it has already deleted, which only its
// events still name.
const deletedCards = projectCards + `
	OR ((` + orphanCards + `) AND EXISTS (SELECT 1 FROM events e
		WHERE e.project_id = $1 AND e.kind = cards.kind AND e.resource_id = cards.entity_id))`

// DeleteProject removes the project and every row that belongs to it.
func (s *Store) DeleteProject(ctx context.Context, id int64) (store.ProjectContents, error) {
	what := fmt.Sprintf("deleting project %d", id)
	var c store.ProjectContents
	err := s.write(ctx, func(tx *Store) error {
		if err := tx.q.QueryRow(ctx, countContents, id).Scan(&c.Repositories, &c.Initiatives, &c.Milestones,
			&c.Tasks, &c.Notes, &c.Documents, &c.Imports, &c.CardJobs, &c.Sources, &c.Events, &c.Webhooks, &c.Grants); err != nil {
			return fmt.Errorf("%s: counting: %w", what, err)
		}
		// Cards and origin IDs have no foreign key, so they go while the rows
		// that name their resources still exist. The rest cascades.
		tag, err := tx.q.Exec(ctx, `DELETE FROM cards WHERE `+deletedCards, id)
		if err != nil {
			return fmt.Errorf("%s: deleting card records: %w", what, err)
		}
		c.Cards = int(tag.RowsAffected())
		if _, err := tx.q.Exec(ctx, `DELETE FROM origin_ids WHERE `+projectOrigins, id); err != nil {
			return fmt.Errorf("%s: deleting origin IDs: %w", what, err)
		}
		// Unlike SQLite, one cascade cannot remove both a repository and the
		// milestones that name it, so the milestones go first.
		if _, err := tx.q.Exec(ctx, `DELETE FROM initiatives WHERE project_id = $1`, id); err != nil {
			return mapError(err, what, false)
		}
		tag, err = tx.q.Exec(ctx, `DELETE FROM projects WHERE id = $1`, id)
		if err != nil {
			return mapError(err, what, false)
		}
		return affectedOne(tag, what)
	})
	if err != nil {
		return store.ProjectContents{}, err
	}
	return c, nil
}

// GetProject returns the project with the ID.
func (s *Store) GetProject(ctx context.Context, id int64) (domain.Project, error) {
	p, err := scanProject(s.q.QueryRow(ctx, `SELECT `+projectColumns+` FROM projects WHERE id = $1`, id))
	return p, mapError(err, fmt.Sprintf("project %d", id), false)
}

// GetProjectBySlug returns the project with the slug.
func (s *Store) GetProjectBySlug(ctx context.Context, slug string) (domain.Project, error) {
	what := fmt.Sprintf("project %q", slug)
	if !holdable(slug) {
		return domain.Project{}, mapError(pgx.ErrNoRows, what, false)
	}
	p, err := scanProject(s.q.QueryRow(ctx, `SELECT `+projectColumns+` FROM projects WHERE slug = $1`, slug))
	return p, mapError(err, what, false)
}

// ListProjects returns every project in ascending ID order.
func (s *Store) ListProjects(ctx context.Context) ([]domain.Project, error) {
	rows, err := s.q.Query(ctx, `SELECT `+projectColumns+` FROM projects ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("listing projects: %w", err)
	}
	defer rows.Close()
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
