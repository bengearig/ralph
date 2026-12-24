package postgres

import (
	"context"
	"fmt"

	"github.com/bengearig/ralph/internal/domain"
)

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
