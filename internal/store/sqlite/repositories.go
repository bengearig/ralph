package sqlite

import (
	"context"
	"fmt"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

const repositoryColumns = `id, stable_id, project_id, name, remote_url, base_branch, is_primary, created_at`

func scanRepository(row scanner) (domain.Repository, error) {
	var r domain.Repository
	var primary int
	var created string
	if err := row.Scan(&r.ID, &r.StableID, &r.ProjectID, &r.Name, &r.RemoteURL, &r.BaseBranch, &primary, &created); err != nil {
		return domain.Repository{}, err
	}
	r.Primary = primary == 1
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
	what := fmt.Sprintf("creating repository %q", r.Name)
	created := *r
	err = s.inTx(ctx, func(tx *Store) error {
		var existing int
		if err := tx.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM repositories WHERE project_id = ?`, r.ProjectID).Scan(&existing); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		created.Primary = r.Primary || existing == 0
		if created.Primary {
			if _, err := tx.q.ExecContext(ctx,
				`UPDATE repositories SET is_primary = 0 WHERE project_id = ? AND is_primary = 1`, r.ProjectID); err != nil {
				return mapError(err, what, false)
			}
		}
		created.StableID, created.CreatedAt = sid, tx.now().UTC()
		primary := 0
		if created.Primary {
			primary = 1
		}
		res, err := tx.q.ExecContext(ctx,
			`INSERT INTO repositories (stable_id, project_id, name, remote_url, base_branch, is_primary, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			sid, r.ProjectID, r.Name, r.RemoteURL, r.BaseBranch, primary, formatTime(created.CreatedAt))
		if err != nil {
			return mapError(err, what, false)
		}
		created.ID, err = res.LastInsertId()
		if err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	*r = created
	return nil
}

// GetRepository returns the repository with the ID.
func (s *Store) GetRepository(ctx context.Context, id int64) (domain.Repository, error) {
	r, err := scanRepository(s.q.QueryRowContext(ctx, `SELECT `+repositoryColumns+` FROM repositories WHERE id = ?`, id))
	return r, mapError(err, fmt.Sprintf("repository %d", id), false)
}

// ListRepositories returns a project's repositories in ascending ID order.
func (s *Store) ListRepositories(ctx context.Context, projectID int64) ([]domain.Repository, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT `+repositoryColumns+` FROM repositories WHERE project_id = ? ORDER BY id`, projectID)
	if err != nil {
		return nil, fmt.Errorf("listing repositories: %w", err)
	}
	defer func() { _ = rows.Close() }()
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
	res, err := s.q.ExecContext(ctx,
		`UPDATE repositories SET name = ?, remote_url = ?, base_branch = ? WHERE id = ?`,
		r.Name, r.RemoteURL, r.BaseBranch, r.ID)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}

// SetPrimaryRepository makes the repository its project's primary.
func (s *Store) SetPrimaryRepository(ctx context.Context, id int64) error {
	what := fmt.Sprintf("setting primary repository %d", id)
	return s.inTx(ctx, func(tx *Store) error {
		var projectID int64
		if err := tx.q.QueryRowContext(ctx, `SELECT project_id FROM repositories WHERE id = ?`, id).Scan(&projectID); err != nil {
			return mapError(err, what, false)
		}
		if _, err := tx.q.ExecContext(ctx,
			`UPDATE repositories SET is_primary = 0 WHERE project_id = ? AND is_primary = 1 AND id <> ?`, projectID, id); err != nil {
			return mapError(err, what, false)
		}
		_, err := tx.q.ExecContext(ctx, `UPDATE repositories SET is_primary = 1 WHERE id = ?`, id)
		return mapError(err, what, false)
	})
}

// DeleteRepository deletes a repository that is neither primary nor referenced.
func (s *Store) DeleteRepository(ctx context.Context, id int64) error {
	what := fmt.Sprintf("deleting repository %d", id)
	return s.inTx(ctx, func(tx *Store) error {
		var primary int
		if err := tx.q.QueryRowContext(ctx, `SELECT is_primary FROM repositories WHERE id = ?`, id).Scan(&primary); err != nil {
			return mapError(err, what, true)
		}
		if primary == 1 {
			return fmt.Errorf("%s: it is the project's primary repository: %w", what, store.ErrConflict)
		}
		_, err := tx.q.ExecContext(ctx, `DELETE FROM repositories WHERE id = ?`, id)
		return mapError(err, what, true)
	})
}
