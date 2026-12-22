package sqlite

import (
	"context"
	"fmt"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

const originColumns = `kind, entity_id, origin_store_id, origin_display`

// projectOrigins matches the origin rows of the resources of project ?1.
const projectOrigins = `(kind = 'initiative' AND entity_id IN (SELECT id FROM initiatives WHERE project_id = ?1))
	OR (kind = 'milestone' AND entity_id IN (SELECT m.id FROM milestones m
		JOIN initiatives i ON i.id = m.initiative_id WHERE i.project_id = ?1))
	OR (kind = 'task' AND entity_id IN (SELECT t.id FROM tasks t
		JOIN milestones m ON m.id = t.milestone_id JOIN initiatives i ON i.id = m.initiative_id WHERE i.project_id = ?1))
	OR (kind = 'note' AND entity_id IN (SELECT n.id FROM task_notes n JOIN tasks t ON t.id = n.task_id
		JOIN milestones m ON m.id = t.milestone_id JOIN initiatives i ON i.id = m.initiative_id WHERE i.project_id = ?1))
	OR (kind = 'document' AND entity_id IN (SELECT id FROM documents WHERE project_id = ?1))`

// removedOrigins matches, by the kind of a delete of resource ?1, the origin
// rows of it and of what the schema deletes with it.
var removedOrigins = map[domain.Kind]string{
	domain.KindInitiative: `(kind = 'initiative' AND entity_id = ?1)
		OR (kind = 'milestone' AND entity_id IN (SELECT id FROM milestones WHERE initiative_id = ?1))
		OR (kind = 'task' AND entity_id IN (SELECT t.id FROM tasks t
			JOIN milestones m ON m.id = t.milestone_id WHERE m.initiative_id = ?1))
		OR (kind = 'note' AND entity_id IN (SELECT n.id FROM task_notes n JOIN tasks t ON t.id = n.task_id
			JOIN milestones m ON m.id = t.milestone_id WHERE m.initiative_id = ?1))
		OR (kind = 'document' AND entity_id IN (SELECT id FROM documents WHERE initiative_id = ?1))`,
	domain.KindMilestone: `(kind = 'milestone' AND entity_id = ?1)
		OR (kind = 'task' AND entity_id IN (SELECT id FROM tasks WHERE milestone_id = ?1))
		OR (kind = 'note' AND entity_id IN (SELECT n.id FROM task_notes n
			JOIN tasks t ON t.id = n.task_id WHERE t.milestone_id = ?1))`,
	domain.KindTask: `(kind = 'task' AND entity_id = ?1)
		OR (kind = 'note' AND entity_id IN (SELECT id FROM task_notes WHERE task_id = ?1))`,
	domain.KindNote:     `kind = 'note' AND entity_id = ?1`,
	domain.KindDocument: `kind = 'document' AND entity_id = ?1`,
}

// deleteResource deletes a resource and its origin rows in one transaction.
func (s *Store) deleteResource(ctx context.Context, kind domain.Kind, id int64, what string) error {
	return s.inTx(ctx, func(tx *Store) error {
		// First, while the rows that name what the resource owns still exist.
		if _, err := tx.q.ExecContext(ctx, `DELETE FROM origin_ids WHERE `+removedOrigins[kind], id); err != nil {
			return fmt.Errorf("%s: deleting origin IDs: %w", what, err)
		}
		res, err := tx.q.ExecContext(ctx, `DELETE FROM `+resourceTables[kind]+` WHERE id = ?`, id)
		if err != nil {
			return mapError(err, what, false)
		}
		return affectedOne(res, what)
	})
}

// ListOriginIDs returns the resource's origin IDs ordered by origin store ID.
func (s *Store) ListOriginIDs(ctx context.Context, kind domain.Kind, entityID int64) ([]store.OriginID, error) {
	return s.queryOriginIDs(ctx, fmt.Sprintf("listing origin IDs of %s %d", kind, entityID),
		`SELECT `+originColumns+` FROM origin_ids WHERE kind = ? AND entity_id = ? ORDER BY origin_store_id`,
		string(kind), entityID)
}

// ListOriginIDsByProject returns the origin IDs of the project's resources
// ordered by kind, entity ID and origin store ID.
func (s *Store) ListOriginIDsByProject(ctx context.Context, projectID int64) ([]store.OriginID, error) {
	return s.queryOriginIDs(ctx, fmt.Sprintf("listing origin IDs of project %d", projectID),
		`SELECT `+originColumns+` FROM origin_ids WHERE `+projectOrigins+` ORDER BY kind, entity_id, origin_store_id`,
		projectID)
}

func (s *Store) queryOriginIDs(ctx context.Context, what, query string, args ...any) ([]store.OriginID, error) {
	rows, err := s.q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	out := []store.OriginID{}
	for rows.Next() {
		var o store.OriginID
		var kind string
		if err := rows.Scan(&kind, &o.EntityID, &o.StoreID, &o.Display); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		o.Kind = domain.Kind(kind)
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

// SaveOriginIDs upserts the rows in one transaction.
func (s *Store) SaveOriginIDs(ctx context.Context, rows []store.OriginID) error {
	if len(rows) == 0 {
		return nil
	}
	return s.inTx(ctx, func(tx *Store) error {
		for _, o := range rows {
			if _, err := tx.q.ExecContext(ctx,
				`INSERT INTO origin_ids (`+originColumns+`) VALUES (?, ?, ?, ?)
				 ON CONFLICT (kind, entity_id, origin_store_id) DO UPDATE SET origin_display = excluded.origin_display`,
				string(o.Kind), o.EntityID, o.StoreID, o.Display); err != nil {
				return mapError(err, fmt.Sprintf("saving origin ID of %s %d in %q", o.Kind, o.EntityID, o.StoreID), false)
			}
		}
		return nil
	})
}

// DeleteOriginIDs removes the named rows; a missing one is not an error.
func (s *Store) DeleteOriginIDs(ctx context.Context, rows []store.OriginID) error {
	if len(rows) == 0 {
		return nil
	}
	return s.inTx(ctx, func(tx *Store) error {
		for _, o := range rows {
			if _, err := tx.q.ExecContext(ctx,
				`DELETE FROM origin_ids WHERE kind = ? AND entity_id = ? AND origin_store_id = ?`,
				string(o.Kind), o.EntityID, o.StoreID); err != nil {
				return fmt.Errorf("deleting origin ID of %s %d in %q: %w", o.Kind, o.EntityID, o.StoreID, err)
			}
		}
		return nil
	})
}
