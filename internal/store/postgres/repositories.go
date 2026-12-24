package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

const repositoryColumns = `id, stable_id, project_id, name, remote_url, base_branch, is_primary, created_at`

func scanRepository(row pgx.Row) (domain.Repository, error) {
	var r domain.Repository
	var created string
	if err := row.Scan(&r.ID, &r.StableID, &r.ProjectID, &r.Name, &r.RemoteURL, &r.BaseBranch, &r.Primary, &created); err != nil {
		return domain.Repository{}, err
	}
	var err error
	if r.CreatedAt, err = parseTime(created); err != nil {
		return domain.Repository{}, err
	}
	return r, nil
}

// CreateRepository binds a repository to a project.
func (s *Store) CreateRepository(ctx context.Context, r *domain.Repository) error {
	if err := r.Validate(); err != nil {
		return err
	}
	sid, err := stableID(r.StableID)
	if err != nil {
		return err
	}
	if err := checkText(fmt.Sprintf("creating a repository in project %d", r.ProjectID),
		r.Name, r.RemoteURL, r.BaseBranch); err != nil {
		return err
	}
	what := fmt.Sprintf("creating repository %q", r.Name)
	created := *r
	err = s.write(ctx, func(tx *Store) error {
		var existing int
		if err := tx.q.QueryRow(ctx, `SELECT COUNT(*) FROM repositories WHERE project_id = $1`, r.ProjectID).Scan(&existing); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		created.Primary = r.Primary || existing == 0
		if created.Primary {
			if _, err := tx.q.Exec(ctx,
				`UPDATE repositories SET is_primary = false WHERE project_id = $1 AND is_primary`, r.ProjectID); err != nil {
				return mapError(err, what, false)
			}
		}
		created.StableID, created.CreatedAt = sid, time.Now().UTC()
		return mapError(tx.q.QueryRow(ctx,
			`INSERT INTO repositories (stable_id, project_id, name, remote_url, base_branch, is_primary, created_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`,
			sid, r.ProjectID, r.Name, r.RemoteURL, r.BaseBranch, created.Primary, formatTime(created.CreatedAt)).
			Scan(&created.ID), what, false)
	})
	if err != nil {
		return err
	}
	*r = created
	return nil
}

// GetRepository returns the repository with the ID.
func (s *Store) GetRepository(ctx context.Context, id int64) (domain.Repository, error) {
	r, err := scanRepository(s.q.QueryRow(ctx, `SELECT `+repositoryColumns+` FROM repositories WHERE id = $1`, id))
	return r, mapError(err, fmt.Sprintf("repository %d", id), false)
}

// ListRepositories returns a project's repositories in ascending ID order.
func (s *Store) ListRepositories(ctx context.Context, projectID int64) ([]domain.Repository, error) {
	rows, err := s.q.Query(ctx, `SELECT `+repositoryColumns+` FROM repositories WHERE project_id = $1 ORDER BY id`, projectID)
	if err != nil {
		return nil, fmt.Errorf("listing repositories: %w", err)
	}
	defer rows.Close()
	var out []domain.Repository
	for rows.Next() {
		r, err := scanRepository(rows)
		if err != nil {
			return nil, fmt.Errorf("listing repositories: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing repositories: %w", err)
	}
	return out, nil
}

// UpdateRepository writes the name, remote URL and base branch.
func (s *Store) UpdateRepository(ctx context.Context, r *domain.Repository) error {
	if err := r.Validate(); err != nil {
		return err
	}
	what := fmt.Sprintf("updating repository %d", r.ID)
	if err := checkText(what, r.Name, r.RemoteURL, r.BaseBranch); err != nil {
		return err
	}
	return s.write(ctx, func(tx *Store) error {
		tag, err := tx.q.Exec(ctx,
			`UPDATE repositories SET name = $1, remote_url = $2, base_branch = $3 WHERE id = $4`,
			r.Name, r.RemoteURL, r.BaseBranch, r.ID)
		if err != nil {
			return mapError(err, what, false)
		}
		return affectedOne(tag, what)
	})
}

// SetPrimaryRepository makes the repository its project's primary.
func (s *Store) SetPrimaryRepository(ctx context.Context, id int64) error {
	what := fmt.Sprintf("setting primary repository %d", id)
	return s.write(ctx, func(tx *Store) error {
		var projectID int64
		if err := tx.q.QueryRow(ctx, `SELECT project_id FROM repositories WHERE id = $1`, id).Scan(&projectID); err != nil {
			return mapError(err, what, false)
		}
		if _, err := tx.q.Exec(ctx,
			`UPDATE repositories SET is_primary = false WHERE project_id = $1 AND is_primary AND id <> $2`, projectID, id); err != nil {
			return mapError(err, what, false)
		}
		_, err := tx.q.Exec(ctx, `UPDATE repositories SET is_primary = true WHERE id = $1`, id)
		return mapError(err, what, false)
	})
}

// DeleteRepository deletes a repository that is neither primary nor referenced.
func (s *Store) DeleteRepository(ctx context.Context, id int64) error {
	what := fmt.Sprintf("deleting repository %d", id)
	return s.write(ctx, func(tx *Store) error {
		var primary bool
		if err := tx.q.QueryRow(ctx, `SELECT is_primary FROM repositories WHERE id = $1`, id).Scan(&primary); err != nil {
			return mapError(err, what, true)
		}
		if primary {
			return fmt.Errorf("%s: it is the project's primary repository: %w", what, store.ErrConflict)
		}
		_, err := tx.q.Exec(ctx, `DELETE FROM repositories WHERE id = $1`, id)
		return mapError(err, what, true)
	})
}
