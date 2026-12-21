package sqlite

import (
	"context"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

const taskColumns = `t.id, t.stable_id, t.milestone_id, t.title, t.description, t.acceptance_criteria, t.status,
	t.position, t.failure_count, t.blocked_reason, t.commit_hash, t.created_at, t.updated_at`

func scanTask(row scanner) (domain.Task, error) {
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
	what := fmt.Sprintf("creating task %q", t.Title)
	now := s.now().UTC()
	created := createdOr(t.CreatedAt, now)
	res, err := s.q.ExecContext(ctx,
		`INSERT INTO tasks (stable_id, milestone_id, title, description, acceptance_criteria, status, position,
			failure_count, blocked_reason, commit_hash, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sid, t.MilestoneID, t.Title, t.Description, t.AcceptanceCriteria, string(t.Status), t.Position,
		t.FailureCount, t.BlockedReason, t.Commit, formatTime(created), formatTime(now))
	if err != nil {
		return mapError(err, what, false)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	t.ID, t.StableID, t.CreatedAt, t.UpdatedAt = id, sid, created, now
	return nil
}

// GetTask returns the task with the ID.
func (s *Store) GetTask(ctx context.Context, id int64) (domain.Task, error) {
	t, err := scanTask(s.q.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM tasks t WHERE t.id = ?`, id))
	return t, mapError(err, fmt.Sprintf("task %d", id), false)
}

// ListTasks returns the filtered tasks by initiative ID, milestone position,
// task position, then ID.
func (s *Store) ListTasks(ctx context.Context, f store.TaskFilter) ([]domain.Task, error) {
	if f.ProjectID == 0 {
		return nil, fmt.Errorf("listing tasks: project ID is required: %w", domain.ErrInvalid)
	}
	var b strings.Builder
	b.WriteString(`SELECT ` + taskColumns + ` FROM tasks t
		JOIN milestones m ON m.id = t.milestone_id
		JOIN initiatives i ON i.id = m.initiative_id
		WHERE i.project_id = ?`)
	args := []any{f.ProjectID}
	if f.InitiativeID != 0 {
		b.WriteString(` AND i.id = ?`)
		args = append(args, f.InitiativeID)
	}
	if f.MilestoneID != 0 {
		b.WriteString(` AND m.id = ?`)
		args = append(args, f.MilestoneID)
	}
	if len(f.Statuses) > 0 {
		b.WriteString(` AND t.status IN (?` + strings.Repeat(`, ?`, len(f.Statuses)-1) + `)`)
		for _, st := range f.Statuses {
			args = append(args, string(st))
		}
	}
	if f.ExcludeArchived {
		b.WriteString(` AND i.archived_at IS NULL`)
	}
	b.WriteString(implicitClause("i", f.Implicit))
	b.WriteString(` ORDER BY i.id, m.position, t.position, t.id`)
	rows, err := s.q.QueryContext(ctx, b.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("listing tasks: %w", err)
	}
	defer func() { _ = rows.Close() }()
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
	now := s.now().UTC()
	res, err := s.q.ExecContext(ctx,
		`UPDATE tasks SET title = ?, description = ?, acceptance_criteria = ?, status = ?, position = ?,
			failure_count = ?, blocked_reason = ?, updated_at = ? WHERE id = ?`,
		t.Title, t.Description, t.AcceptanceCriteria, string(t.Status), t.Position,
		t.FailureCount, t.BlockedReason, formatTime(now), t.ID)
	if err != nil {
		return mapError(err, what, false)
	}
	if err := affectedOne(res, what); err != nil {
		return err
	}
	t.UpdatedAt = now
	return nil
}

// SetTaskCommit records the task's commit hash without touching UpdatedAt.
func (s *Store) SetTaskCommit(ctx context.Context, id int64, hash string) error {
	if err := domain.ValidCommit(hash); err != nil {
		return fmt.Errorf("recording commit of task %d: %w", id, err)
	}
	what := fmt.Sprintf("recording commit of task %d", id)
	res, err := s.q.ExecContext(ctx, `UPDATE tasks SET commit_hash = ? WHERE id = ?`, hash, id)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}

// SetTaskMilestone moves the task within its project.
func (s *Store) SetTaskMilestone(ctx context.Context, id, milestoneID int64) error {
	what := fmt.Sprintf("moving task %d", id)
	const project = `SELECT i.project_id FROM milestones m JOIN initiatives i ON i.id = m.initiative_id WHERE m.id = `
	return s.inTx(ctx, func(tx *Store) error {
		var from, to int64
		if err := tx.q.QueryRowContext(ctx, project+`(SELECT milestone_id FROM tasks WHERE id = ?)`, id).Scan(&from); err != nil {
			return mapError(err, what, false)
		}
		if err := tx.q.QueryRowContext(ctx, project+`?`, milestoneID).Scan(&to); err != nil {
			return mapError(err, what+": milestone", false)
		}
		if from != to {
			return fmt.Errorf("%s: milestone %d belongs to another project: %w", what, milestoneID, domain.ErrInvalid)
		}
		res, err := tx.q.ExecContext(ctx, `UPDATE tasks SET milestone_id = ? WHERE id = ?`, milestoneID, id)
		if err != nil {
			return mapError(err, what, false)
		}
		return affectedOne(res, what)
	})
}

// DeleteTask deletes the task; the schema cascades its notes.
func (s *Store) DeleteTask(ctx context.Context, id int64) error {
	what := fmt.Sprintf("deleting task %d", id)
	res, err := s.q.ExecContext(ctx, `DELETE FROM tasks WHERE id = ?`, id)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}

const noteColumns = `id, stable_id, task_id, kind, body, created_at`

func scanTaskNote(row scanner) (domain.TaskNote, error) {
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
	created := createdOr(n.CreatedAt, s.now())
	res, err := s.q.ExecContext(ctx,
		`INSERT INTO task_notes (stable_id, task_id, kind, body, created_at) VALUES (?, ?, ?, ?, ?)`,
		sid, n.TaskID, string(n.Kind), n.Body, formatTime(created))
	if err != nil {
		return mapError(err, what, false)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	n.ID, n.StableID, n.CreatedAt = id, sid, created
	return nil
}

// GetTaskNote returns the note with the ID.
func (s *Store) GetTaskNote(ctx context.Context, id int64) (domain.TaskNote, error) {
	n, err := scanTaskNote(s.q.QueryRowContext(ctx, `SELECT `+noteColumns+` FROM task_notes WHERE id = ?`, id))
	return n, mapError(err, fmt.Sprintf("task note %d", id), false)
}

// ListTaskNotes returns a task's notes in ascending ID order.
func (s *Store) ListTaskNotes(ctx context.Context, taskID int64) ([]domain.TaskNote, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT `+noteColumns+` FROM task_notes WHERE task_id = ? ORDER BY id`, taskID)
	if err != nil {
		return nil, fmt.Errorf("listing notes of task %d: %w", taskID, err)
	}
	defer func() { _ = rows.Close() }()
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
	res, err := s.q.ExecContext(ctx, `UPDATE task_notes SET task_id = ?, kind = ?, body = ? WHERE id = ?`,
		n.TaskID, string(n.Kind), n.Body, n.ID)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}

// DeleteTaskNote deletes the note.
func (s *Store) DeleteTaskNote(ctx context.Context, id int64) error {
	what := fmt.Sprintf("deleting task note %d", id)
	res, err := s.q.ExecContext(ctx, `DELETE FROM task_notes WHERE id = ?`, id)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}
