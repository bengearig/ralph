package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/taskmanager"
)

const cardJobColumns = `id, project_id, kind, params, state, report, error, requested_by,
	(SELECT name FROM principals WHERE id = card_jobs.requested_by), attempts, created_at, started_at, finished_at, claimed_until`

// unfinishedJobs matches the jobs of project ?1 still to be run or running.
const unfinishedJobs = ` FROM card_jobs WHERE project_id = ?1 AND state IN ('queued', 'running')`

func scanCardJob(row scanner) (taskmanager.Job, error) {
	var j taskmanager.Job
	var kind, params, state, report, created, started, finished, claimed string
	var requestedBy sql.NullInt64
	var requester sql.NullString
	if err := row.Scan(&j.ID, &j.ProjectID, &kind, &params, &state, &report, &j.Error, &requestedBy, &requester,
		&j.Attempts, &created, &started, &finished, &claimed); err != nil {
		return taskmanager.Job{}, err
	}
	j.Kind, j.State = taskmanager.JobKind(kind), taskmanager.JobState(state)
	j.RequestedBy, j.Requester = requestedBy.Int64, requester.String
	if report != "" {
		j.Report = json.RawMessage(report)
	}
	if err := json.Unmarshal([]byte(params), &j.Params); err != nil {
		return taskmanager.Job{}, fmt.Errorf("parsing stored job parameters %q: %w", params, err)
	}
	var err error
	if j.CreatedAt, err = parseTime(created); err != nil {
		return taskmanager.Job{}, err
	}
	if j.StartedAt, err = parseOptionalTime(started); err != nil {
		return taskmanager.Job{}, err
	}
	if j.FinishedAt, err = parseOptionalTime(finished); err != nil {
		return taskmanager.Job{}, err
	}
	if j.ClaimedUntil, err = parseOptionalTime(claimed); err != nil {
		return taskmanager.Job{}, err
	}
	return j, nil
}

// CreateCardJob stores a queued job.
func (s *Store) CreateCardJob(ctx context.Context, j *taskmanager.Job) error {
	what := fmt.Sprintf("creating card %s job", j.Kind)
	if j.Kind != taskmanager.JobSync && j.Kind != taskmanager.JobReconcile {
		return fmt.Errorf("%s: unknown kind: %w", what, domain.ErrInvalid)
	}
	params, err := json.Marshal(j.Params)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	created := createdOr(j.CreatedAt, s.now().UTC()).UTC()
	res, err := s.q.ExecContext(ctx,
		`INSERT INTO card_jobs (project_id, kind, params, state, requested_by, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		j.ProjectID, string(j.Kind), string(params), string(taskmanager.JobQueued),
		sql.NullInt64{Int64: j.RequestedBy, Valid: j.RequestedBy != 0}, formatTime(created))
	if err != nil {
		return mapError(err, what, false)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	j.ID, j.State, j.CreatedAt = id, taskmanager.JobQueued, created
	return nil
}

// GetCardJob returns one of the project's jobs.
func (s *Store) GetCardJob(ctx context.Context, projectID, id int64) (taskmanager.Job, error) {
	j, err := scanCardJob(s.q.QueryRowContext(ctx,
		`SELECT `+cardJobColumns+` FROM card_jobs WHERE project_id = ? AND id = ?`, projectID, id))
	if err != nil {
		return taskmanager.Job{}, mapError(err, fmt.Sprintf("card job %d", id), false)
	}
	return j, nil
}

// ListCardJobs returns the project's jobs, newest first.
func (s *Store) ListCardJobs(ctx context.Context, projectID int64, f taskmanager.JobFilter) ([]taskmanager.Job, error) {
	const what = "listing card jobs"
	if projectID == 0 {
		return nil, fmt.Errorf("%s: project ID is required: %w", what, domain.ErrInvalid)
	}
	if f.Limit < 0 {
		return nil, fmt.Errorf("%s: negative limit %d: %w", what, f.Limit, domain.ErrInvalid)
	}
	query := `SELECT ` + cardJobColumns + ` FROM card_jobs WHERE project_id = ?`
	args := []any{projectID}
	if f.State != "" {
		query += ` AND state = ?`
		args = append(args, string(f.State))
	}
	if f.MaxID != 0 {
		query += ` AND id <= ?`
		args = append(args, f.MaxID)
	}
	query += ` ORDER BY id DESC`
	if f.Limit > 0 {
		query += ` LIMIT ?`
		args = append(args, f.Limit)
	}
	rows, err := s.q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	out := []taskmanager.Job{}
	for rows.Next() {
		j, err := scanCardJob(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out = append(out, j)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

// ClaimCardJob claims the project's next job.
func (s *Store) ClaimCardJob(ctx context.Context, projectID int64, now time.Time, lease time.Duration) (taskmanager.Job, bool, error) {
	const what = "claiming a card job"
	// Looked for outside a transaction, so that an idle project takes no write lock.
	var waiting bool
	if err := s.q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1`+unfinishedJobs+`)`, projectID).Scan(&waiting); err != nil {
		return taskmanager.Job{}, false, fmt.Errorf("%s: %w", what, err)
	}
	if !waiting {
		return taskmanager.Job{}, false, nil
	}
	var job taskmanager.Job
	var claimed bool
	err := s.inTx(ctx, func(tx *Store) error {
		job, claimed = taskmanager.Job{}, false
		id, err := tx.nextCardJob(ctx, projectID, now)
		if err != nil || id == 0 {
			return err
		}
		if _, err := tx.q.ExecContext(ctx,
			`UPDATE card_jobs SET state = 'running', attempts = attempts + 1, started_at = ?, claimed_until = ? WHERE id = ?`,
			formatTime(now), formatTime(now.Add(lease)), id); err != nil {
			return err
		}
		job, err = tx.GetCardJob(ctx, projectID, id)
		claimed = err == nil
		return err
	})
	if err != nil {
		return taskmanager.Job{}, false, fmt.Errorf("%s: %w", what, err)
	}
	return job, claimed, nil
}

// nextCardJob returns the ID of the job to claim, 0 for none. Stored times are
// text of varying width, so expiry is decided in Go rather than in SQL.
func (s *Store) nextCardJob(ctx context.Context, projectID int64, now time.Time) (int64, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT id, claimed_until`+unfinishedJobs+` ORDER BY id`, projectID)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	var next int64
	for rows.Next() {
		var id int64
		var claimed string
		if err := rows.Scan(&id, &claimed); err != nil {
			return 0, err
		}
		until, err := parseOptionalTime(claimed)
		if err != nil {
			return 0, err
		}
		if until.After(now) {
			return 0, nil
		}
		if next == 0 {
			next = id
		}
	}
	return next, rows.Err()
}

// claimedJob matches the job while it is running under the claim.
const claimedJob = ` WHERE id = ? AND state = 'running' AND attempts = ?`

// RenewCardJob extends the claim.
func (s *Store) RenewCardJob(ctx context.Context, id int64, attempts int, until time.Time) error {
	return s.updateClaimedJob(ctx, fmt.Sprintf("renewing card job %d", id),
		`UPDATE card_jobs SET claimed_until = ?`+claimedJob, formatTime(until), id, attempts)
}

// ReleaseCardJob queues the job again.
func (s *Store) ReleaseCardJob(ctx context.Context, id int64, attempts int) error {
	return s.updateClaimedJob(ctx, fmt.Sprintf("releasing card job %d", id),
		`UPDATE card_jobs SET state = 'queued', started_at = '', claimed_until = ''`+claimedJob, id, attempts)
}

// FinishCardJob records the outcome.
func (s *Store) FinishCardJob(ctx context.Context, j taskmanager.Job) error {
	what := fmt.Sprintf("finishing card job %d", j.ID)
	if j.State != taskmanager.JobDone && j.State != taskmanager.JobFailed {
		return fmt.Errorf("%s: %q does not finish a job: %w", what, j.State, domain.ErrInvalid)
	}
	return s.updateClaimedJob(ctx, what,
		`UPDATE card_jobs SET state = ?, report = ?, error = ?, finished_at = ?, claimed_until = ''`+claimedJob,
		string(j.State), string(j.Report), j.Error, formatOptionalTime(j.FinishedAt), j.ID, j.Attempts)
}

func (s *Store) updateClaimedJob(ctx context.Context, what, query string, args ...any) error {
	res, err := s.q.ExecContext(ctx, query, args...)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}
