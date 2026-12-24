package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/bengearig/ralph/internal/domain"
)

var resourceTables = map[domain.Kind]string{
	domain.KindInitiative: "initiatives",
	domain.KindMilestone:  "milestones",
	domain.KindTask:       "tasks",
	domain.KindNote:       "task_notes",
	domain.KindDocument:   "documents",
}

// SetCreatedAt rewrites the creation time of a row.
func (s *Store) SetCreatedAt(ctx context.Context, kind domain.Kind, id int64, at time.Time) error {
	what := fmt.Sprintf("setting the creation time of %s %d", kind, id)
	table, ok := resourceTables[kind]
	if !ok || at.IsZero() {
		return fmt.Errorf("%s: a resource with a creation time and a time are required: %w", what, domain.ErrInvalid)
	}
	return s.write(ctx, func(tx *Store) error {
		tag, err := tx.q.Exec(ctx, `UPDATE `+table+` SET created_at = $1 WHERE id = $2`, formatTime(at), id)
		if err != nil {
			return mapError(err, what, false)
		}
		return affectedOne(tag, what)
	})
}

// CreateInitiative stores an initiative.
func (s *Store) CreateInitiative(ctx context.Context, i *domain.Initiative) error {
	if err := i.Validate(); err != nil {
		return err
	}
	sid, err := stableID(i.StableID)
	if err != nil {
		return err
	}
	what := fmt.Sprintf("creating initiative %q", i.Slug)
	if err := checkText(what, i.Title, i.Brief, i.ParentCard, i.Sprint, i.Git.Branch, i.Git.BaseCommit); err != nil {
		return err
	}
	var id int64
	var created, now time.Time
	err = s.write(ctx, func(tx *Store) error {
		now = time.Now().UTC()
		created = createdOr(i.CreatedAt, now)
		return mapError(tx.q.QueryRow(ctx,
			`INSERT INTO initiatives (stable_id, project_id, slug, title, brief, parent_card, sprint, implicit, branch, base_commit, archived_at, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13) RETURNING id`,
			sid, i.ProjectID, i.Slug, i.Title, i.Brief, i.ParentCard, i.Sprint, i.Implicit, i.Git.Branch, i.Git.BaseCommit,
			nullableTime(i.ArchivedAt), formatTime(created), formatTime(now)).Scan(&id), what, false)
	})
	if err != nil {
		return err
	}
	i.ID, i.StableID, i.CreatedAt, i.UpdatedAt = id, sid, created, now
	return nil
}

// SetInitiativeArchived sets the archive time; a zero time clears it.
func (s *Store) SetInitiativeArchived(ctx context.Context, id int64, at time.Time) error {
	what := fmt.Sprintf("archiving initiative %d", id)
	return s.write(ctx, func(tx *Store) error {
		tag, err := tx.q.Exec(ctx, `UPDATE initiatives SET archived_at = $1 WHERE id = $2`, nullableTime(at), id)
		if err != nil {
			return mapError(err, what, false)
		}
		return affectedOne(tag, what)
	})
}

// DeleteInitiative deletes the initiative; the schema cascades its children.
func (s *Store) DeleteInitiative(ctx context.Context, id int64) error {
	return s.deleteResource(ctx, domain.KindInitiative, id, fmt.Sprintf("deleting initiative %d", id))
}
