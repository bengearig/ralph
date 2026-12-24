package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

const originColumns = `kind, entity_id, origin_store_id, origin_display`

// projectOrigins matches the origin rows of the resources of project $1.
const projectOrigins = `(kind = 'initiative' AND entity_id IN (SELECT id FROM initiatives WHERE project_id = $1))
	OR (kind = 'milestone' AND entity_id IN (SELECT m.id FROM milestones m
		JOIN initiatives i ON i.id = m.initiative_id WHERE i.project_id = $1))
	OR (kind = 'task' AND entity_id IN (SELECT t.id FROM tasks t
		JOIN milestones m ON m.id = t.milestone_id JOIN initiatives i ON i.id = m.initiative_id WHERE i.project_id = $1))
	OR (kind = 'note' AND entity_id IN (SELECT n.id FROM task_notes n JOIN tasks t ON t.id = n.task_id
		JOIN milestones m ON m.id = t.milestone_id JOIN initiatives i ON i.id = m.initiative_id WHERE i.project_id = $1))
	OR (kind = 'document' AND entity_id IN (SELECT id FROM documents WHERE project_id = $1))`

// removedOrigins matches, by the kind of a delete of resource $1, the origin
// rows of it and of what the schema deletes with it.
var removedOrigins = map[domain.Kind]string{
	domain.KindInitiative: `(kind = 'initiative' AND entity_id = $1)
		OR (kind = 'milestone' AND entity_id IN (SELECT id FROM milestones WHERE initiative_id = $1))
		OR (kind = 'task' AND entity_id IN (SELECT t.id FROM tasks t
			JOIN milestones m ON m.id = t.milestone_id WHERE m.initiative_id = $1))
		OR (kind = 'note' AND entity_id IN (SELECT n.id FROM task_notes n JOIN tasks t ON t.id = n.task_id
			JOIN milestones m ON m.id = t.milestone_id WHERE m.initiative_id = $1))
		OR (kind = 'document' AND entity_id IN (SELECT id FROM documents WHERE initiative_id = $1))`,
	domain.KindMilestone: `(kind = 'milestone' AND entity_id = $1)
		OR (kind = 'task' AND entity_id IN (SELECT id FROM tasks WHERE milestone_id = $1))
		OR (kind = 'note' AND entity_id IN (SELECT n.id FROM task_notes n
			JOIN tasks t ON t.id = n.task_id WHERE t.milestone_id = $1))`,
	domain.KindTask: `(kind = 'task' AND entity_id = $1)
		OR (kind = 'note' AND entity_id IN (SELECT id FROM task_notes WHERE task_id = $1))`,
	domain.KindNote:     `kind = 'note' AND entity_id = $1`,
	domain.KindDocument: `kind = 'document' AND entity_id = $1`,
}

// deleteResource deletes a resource and its origin rows in one transaction.
func (s *Store) deleteResource(ctx context.Context, kind domain.Kind, id int64, what string) error {
	return s.write(ctx, func(tx *Store) error {
		// First, while the rows that name what the resource owns still exist.
		if _, err := tx.q.Exec(ctx, `DELETE FROM origin_ids WHERE `+removedOrigins[kind], id); err != nil {
			return fmt.Errorf("%s: deleting origin IDs: %w", what, err)
		}
		tag, err := tx.q.Exec(ctx, `DELETE FROM `+resourceTables[kind]+` WHERE id = $1`, id)
		if err != nil {
			return mapError(err, what, false)
		}
		return affectedOne(tag, what)
	})
}

func scanOriginID(row pgx.Row) (store.OriginID, error) {
	var o store.OriginID
	var kind string
	if err := row.Scan(&kind, &o.EntityID, &o.StoreID, &o.Display); err != nil {
		return store.OriginID{}, err
	}
	o.Kind = domain.Kind(kind)
	return o, nil
}

// ListOriginIDs returns the resource's origin IDs ordered by origin store ID.
func (s *Store) ListOriginIDs(ctx context.Context, kind domain.Kind, entityID int64) ([]store.OriginID, error) {
	if !holdable(string(kind)) {
		return []store.OriginID{}, nil
	}
	return queryAll(ctx, s.q, fmt.Sprintf("listing origin IDs of %s %d", kind, entityID), scanOriginID,
		`SELECT `+originColumns+` FROM origin_ids WHERE kind = $1 AND entity_id = $2 ORDER BY origin_store_id`,
		string(kind), entityID)
}

// ListOriginIDsByProject returns the origin IDs of the project's resources
// ordered by kind, entity ID and origin store ID.
func (s *Store) ListOriginIDsByProject(ctx context.Context, projectID int64) ([]store.OriginID, error) {
	return queryAll(ctx, s.q, fmt.Sprintf("listing origin IDs of project %d", projectID), scanOriginID,
		`SELECT `+originColumns+` FROM origin_ids WHERE `+projectOrigins+` ORDER BY kind, entity_id, origin_store_id`,
		projectID)
}

// SaveOriginIDs upserts the rows in one transaction.
func (s *Store) SaveOriginIDs(ctx context.Context, rows []store.OriginID) error {
	if len(rows) == 0 {
		return nil
	}
	for _, o := range rows {
		if err := checkText(fmt.Sprintf("saving an origin ID of entity %d", o.EntityID), string(o.Kind), o.StoreID); err != nil {
			return err
		}
	}
	return s.write(ctx, func(tx *Store) error {
		for _, o := range rows {
			if _, err := tx.q.Exec(ctx,
				`INSERT INTO origin_ids (`+originColumns+`) VALUES ($1, $2, $3, $4)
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
	return s.write(ctx, func(tx *Store) error {
		for _, o := range rows {
			if !holdable(string(o.Kind), o.StoreID) {
				continue
			}
			if _, err := tx.q.Exec(ctx,
				`DELETE FROM origin_ids WHERE kind = $1 AND entity_id = $2 AND origin_store_id = $3`,
				string(o.Kind), o.EntityID, o.StoreID); err != nil {
				return mapError(err, fmt.Sprintf("deleting origin ID of %s %d in %q", o.Kind, o.EntityID, o.StoreID), false)
			}
		}
		return nil
	})
}
