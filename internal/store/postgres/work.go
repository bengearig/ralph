package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

const taskColumns = `t.id, t.stable_id, t.milestone_id, t.title, t.description, t.acceptance_criteria, t.status,
	t.position, t.failure_count, t.blocked_reason, t.commit_hash, t.created_at, t.updated_at`

func scanTask(row pgx.Row) (domain.Task, error) {
	var t domain.Task
	var status, created, updated string
	if err := row.Scan(&t.ID, &t.StableID, &t.MilestoneID, &t.Title, &t.Description, &t.AcceptanceCriteria, &status,
		&t.Position, &t.FailureCount, &t.BlockedReason, &t.Commit, &created, &updated); err != nil {
		return domain.Task{}, err
	}
	t.Status = domain.Status(status)
	var err error
	if t.CreatedAt, err = parseTime(created); err != nil {
		return domain.Task{}, err
	}
	if t.UpdatedAt, err = parseTime(updated); err != nil {
		return domain.Task{}, err
	}
	return t, nil
}

// CreateTask stores a task under its milestone.
func (s *Store) CreateTask(ctx context.Context, t *domain.Task) error {
	if err := t.Validate(); err != nil {
		return err
	}
	sid, err := stableID(t.StableID)
	if err != nil {
		return err
	}
	// The title is not quoted before it is known to be text.
	if err := checkText(fmt.Sprintf("creating a task in milestone %d", t.MilestoneID),
		t.Title, t.Description, t.AcceptanceCriteria, t.BlockedReason); err != nil {
		return err
	}
	what := fmt.Sprintf("creating task %q", t.Title)
	created := *t
	err = s.write(ctx, func(tx *Store) error {
		now := time.Now().UTC()
		created.StableID, created.CreatedAt, created.UpdatedAt = sid, createdOr(t.CreatedAt, now), now
		return mapError(tx.q.QueryRow(ctx,
			`INSERT INTO tasks (stable_id, milestone_id, title, description, acceptance_criteria, status, position,
				failure_count, blocked_reason, commit_hash, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING id`,
			sid, t.MilestoneID, t.Title, t.Description, t.AcceptanceCriteria, string(t.Status), t.Position,
			t.FailureCount, t.BlockedReason, t.Commit, formatTime(created.CreatedAt), formatTime(now)).
			Scan(&created.ID), what, false)
	})
	if err != nil {
		return err
	}
	*t = created
	return nil
}

// GetTask returns the task with the ID.
func (s *Store) GetTask(ctx context.Context, id int64) (domain.Task, error) {
	t, err := scanTask(s.q.QueryRow(ctx, `SELECT `+taskColumns+` FROM tasks t WHERE t.id = $1`, id))
	return t, mapError(err, fmt.Sprintf("task %d", id), false)
}

// ListTasks returns the filtered tasks by initiative ID, milestone position,
// task position, then ID.
func (s *Store) ListTasks(ctx context.Context, f store.TaskFilter) ([]domain.Task, error) {
	if f.ProjectID == 0 {
		return nil, fmt.Errorf("listing tasks: project ID is required: %w", domain.ErrInvalid)
	}
	var args queryArgs
	query := `SELECT ` + taskColumns + ` FROM tasks t
		JOIN milestones m ON m.id = t.milestone_id
		JOIN initiatives i ON i.id = m.initiative_id
		WHERE i.project_id = ` + args.add(f.ProjectID)
	if f.InitiativeID != 0 {
		query += ` AND i.id = ` + args.add(f.InitiativeID)
	}
	if f.MilestoneID != 0 {
		query += ` AND m.id = ` + args.add(f.MilestoneID)
	}
	if len(f.Statuses) > 0 {
		// A status that is not text matches no task.
		statuses := make([]string, 0, len(f.Statuses))
		for _, st := range f.Statuses {
			if holdable(string(st)) {
				statuses = append(statuses, string(st))
			}
		}
		query += ` AND t.status = ANY(` + args.add(statuses) + `)`
	}
	if f.ExcludeArchived {
		query += ` AND i.archived_at IS NULL`
	}
	query += implicitClause("i", f.Implicit)
	rows, err := s.q.Query(ctx, query+` ORDER BY i.id, m.position, t.position, t.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("listing tasks: %w", err)
	}
	defer rows.Close()
	var out []domain.Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, fmt.Errorf("listing tasks: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing tasks: %w", err)
	}
	return out, nil
}

// UpdateTask writes the title, description, acceptance criteria, status,
// position, failure count and blocked reason, and sets UpdatedAt.
func (s *Store) UpdateTask(ctx context.Context, t *domain.Task) error {
	if err := t.Validate(); err != nil {
		return err
	}
	what := fmt.Sprintf("updating task %d", t.ID)
	if err := checkText(what, t.Title, t.Description, t.AcceptanceCriteria, t.BlockedReason); err != nil {
		return err
	}
	now := time.Now().UTC()
	if err := s.setColumns(ctx, what,
		`UPDATE tasks SET title = $1, description = $2, acceptance_criteria = $3, status = $4, position = $5,
			failure_count = $6, blocked_reason = $7, updated_at = $8 WHERE id = $9`,
		t.Title, t.Description, t.AcceptanceCriteria, string(t.Status), t.Position,
		t.FailureCount, t.BlockedReason, formatTime(now), t.ID); err != nil {
		return err
	}
	t.UpdatedAt = now
	return nil
}

// SetTaskCommit records the task's commit hash without touching UpdatedAt.
func (s *Store) SetTaskCommit(ctx context.Context, id int64, hash string) error {
	what := fmt.Sprintf("recording commit of task %d", id)
	if err := domain.ValidCommit(hash); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return s.setColumns(ctx, what, `UPDATE tasks SET commit_hash = $1 WHERE id = $2`, hash, id)
}

// SetTaskMilestone moves the task within its project.
func (s *Store) SetTaskMilestone(ctx context.Context, id, milestoneID int64) error {
	what := fmt.Sprintf("moving task %d", id)
	const project = `SELECT i.project_id FROM milestones m JOIN initiatives i ON i.id = m.initiative_id WHERE m.id = `
	return s.write(ctx, func(tx *Store) error {
		var from, to int64
		if err := tx.q.QueryRow(ctx, project+`(SELECT milestone_id FROM tasks WHERE id = $1)`, id).Scan(&from); err != nil {
			return mapError(err, what, false)
		}
		if err := tx.q.QueryRow(ctx, project+`$1`, milestoneID).Scan(&to); err != nil {
			return mapError(err, what+": milestone", false)
		}
		if from != to {
			return fmt.Errorf("%s: milestone %d belongs to another project: %w", what, milestoneID, domain.ErrInvalid)
		}
		tag, err := tx.q.Exec(ctx, `UPDATE tasks SET milestone_id = $1 WHERE id = $2`, milestoneID, id)
		if err != nil {
			return mapError(err, what, false)
		}
		return affectedOne(tag, what)
	})
}

// DeleteTask deletes the task; the schema cascades its notes.
func (s *Store) DeleteTask(ctx context.Context, id int64) error {
	return s.deleteResource(ctx, domain.KindTask, id, fmt.Sprintf("deleting task %d", id))
}

const noteColumns = `id, stable_id, task_id, kind, body, created_at`

func scanTaskNote(row pgx.Row) (domain.TaskNote, error) {
	var n domain.TaskNote
	var kind, created string
	if err := row.Scan(&n.ID, &n.StableID, &n.TaskID, &kind, &n.Body, &created); err != nil {
		return domain.TaskNote{}, err
	}
	n.Kind = domain.NoteKind(kind)
	var err error
	if n.CreatedAt, err = parseTime(created); err != nil {
		return domain.TaskNote{}, err
	}
	return n, nil
}

// AddTaskNote stores a note under its task.
func (s *Store) AddTaskNote(ctx context.Context, n *domain.TaskNote) error {
	if err := n.Validate(); err != nil {
		return err
	}
	sid, err := stableID(n.StableID)
	if err != nil {
		return err
	}
	what := fmt.Sprintf("adding note to task %d", n.TaskID)
	if err := checkText(what, n.Body); err != nil {
		return err
	}
	created := *n
	err = s.write(ctx, func(tx *Store) error {
		created.StableID, created.CreatedAt = sid, createdOr(n.CreatedAt, time.Now())
		return mapError(tx.q.QueryRow(ctx,
			`INSERT INTO task_notes (stable_id, task_id, kind, body, created_at) VALUES ($1, $2, $3, $4, $5) RETURNING id`,
			sid, n.TaskID, string(n.Kind), n.Body, formatTime(created.CreatedAt)).Scan(&created.ID), what, false)
	})
	if err != nil {
		return err
	}
	*n = created
	return nil
}

// GetTaskNote returns the note with the ID.
func (s *Store) GetTaskNote(ctx context.Context, id int64) (domain.TaskNote, error) {
	n, err := scanTaskNote(s.q.QueryRow(ctx, `SELECT `+noteColumns+` FROM task_notes WHERE id = $1`, id))
	return n, mapError(err, fmt.Sprintf("task note %d", id), false)
}

// ListTaskNotes returns a task's notes in ascending ID order.
func (s *Store) ListTaskNotes(ctx context.Context, taskID int64) ([]domain.TaskNote, error) {
	rows, err := s.q.Query(ctx, `SELECT `+noteColumns+` FROM task_notes WHERE task_id = $1 ORDER BY id`, taskID)
	if err != nil {
		return nil, fmt.Errorf("listing notes of task %d: %w", taskID, err)
	}
	defer rows.Close()
	var out []domain.TaskNote
	for rows.Next() {
		n, err := scanTaskNote(rows)
		if err != nil {
			return nil, fmt.Errorf("listing notes of task %d: %w", taskID, err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing notes of task %d: %w", taskID, err)
	}
	return out, nil
}

// UpdateTaskNote writes the task, kind and body.
func (s *Store) UpdateTaskNote(ctx context.Context, n *domain.TaskNote) error {
	if err := n.Validate(); err != nil {
		return err
	}
	what := fmt.Sprintf("updating task note %d", n.ID)
	if err := checkText(what, n.Body); err != nil {
		return err
	}
	return s.setColumns(ctx, what, `UPDATE task_notes SET task_id = $1, kind = $2, body = $3 WHERE id = $4`,
		n.TaskID, string(n.Kind), n.Body, n.ID)
}

// DeleteTaskNote deletes the note.
func (s *Store) DeleteTaskNote(ctx context.Context, id int64) error {
	return s.deleteResource(ctx, domain.KindNote, id, fmt.Sprintf("deleting task note %d", id))
}
