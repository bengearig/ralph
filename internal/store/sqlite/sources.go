package sqlite

import (
	"context"
	"fmt"
	"time"

	"github.com/bengearig/ralph/internal/domain"
)

const sourceColumns = `s.initiative_id, s.provider, s.namespace, s.repository, s.issue_number, s.url, s.snapshot_hash, s.revision, s.checked_at, s.drift_flagged_at, s.created_at, s.updated_at`

func scanSource(row scanner) (domain.InitiativeSource, error) {
	var src domain.InitiativeSource
	var checked, flagged, created, updated string
	if err := row.Scan(&src.InitiativeID, &src.Provider, &src.Namespace, &src.Repository, &src.IssueNumber, &src.URL,
		&src.SnapshotHash, &src.Revision, &checked, &flagged, &created, &updated); err != nil {
		return domain.InitiativeSource{}, err
	}
	var err error
	if src.CheckedAt, err = parseOptionalTime(checked); err != nil {
		return domain.InitiativeSource{}, err
	}
	if src.DriftFlaggedAt, err = parseOptionalTime(flagged); err != nil {
		return domain.InitiativeSource{}, err
	}
	if src.CreatedAt, err = parseTime(created); err != nil {
		return domain.InitiativeSource{}, err
	}
	if src.UpdatedAt, err = parseTime(updated); err != nil {
		return domain.InitiativeSource{}, err
	}
	return src, nil
}

// GetInitiativeSource returns the initiative's source link.
func (s *Store) GetInitiativeSource(ctx context.Context, initiativeID int64) (domain.InitiativeSource, error) {
	src, err := scanSource(s.q.QueryRowContext(ctx,
		`SELECT `+sourceColumns+` FROM initiative_sources s WHERE s.initiative_id = ?`, initiativeID))
	if err != nil {
		return domain.InitiativeSource{}, mapError(err, fmt.Sprintf("source of initiative %d", initiativeID), false)
	}
	return src, nil
}

// CreateInitiativeSource stores the link and sets CreatedAt, unless given, and
// UpdatedAt.
func (s *Store) CreateInitiativeSource(ctx context.Context, src *domain.InitiativeSource) error {
	what := fmt.Sprintf("linking source of initiative %d", src.InitiativeID)
	now := s.now().UTC()
	created := createdOr(src.CreatedAt, now)
	_, err := s.q.ExecContext(ctx,
		`INSERT INTO initiative_sources (initiative_id, provider, namespace, repository, issue_number, url, snapshot_hash, revision,
		   checked_at, drift_flagged_at, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		src.InitiativeID, src.Provider, src.Namespace, src.Repository, src.IssueNumber, src.URL, src.SnapshotHash, src.Revision,
		formatOptionalTime(src.CheckedAt), formatOptionalTime(src.DriftFlaggedAt), formatTime(created), formatTime(now))
	if err != nil {
		return mapError(err, what, false)
	}
	src.CreatedAt, src.UpdatedAt = created, now
	return nil
}

// UpdateInitiativeSource writes every field but the initiative and creation
// time, and sets UpdatedAt.
func (s *Store) UpdateInitiativeSource(ctx context.Context, src *domain.InitiativeSource) error {
	what := fmt.Sprintf("updating source of initiative %d", src.InitiativeID)
	now := s.now().UTC()
	res, err := s.q.ExecContext(ctx,
		`UPDATE initiative_sources SET provider = ?, namespace = ?, repository = ?, issue_number = ?, url = ?, snapshot_hash = ?,
		   revision = ?, checked_at = ?, drift_flagged_at = ?, updated_at = ? WHERE initiative_id = ?`,
		src.Provider, src.Namespace, src.Repository, src.IssueNumber, src.URL, src.SnapshotHash, src.Revision,
		formatOptionalTime(src.CheckedAt), formatOptionalTime(src.DriftFlaggedAt), formatTime(now), src.InitiativeID)
	if err != nil {
		return mapError(err, what, false)
	}
	if err := affectedOne(res, what); err != nil {
		return err
	}
	src.UpdatedAt = now
	return nil
}

// SetInitiativeSourceCreatedAt rewrites the link's creation time.
func (s *Store) SetInitiativeSourceCreatedAt(ctx context.Context, initiativeID int64, at time.Time) error {
	what := fmt.Sprintf("setting the creation time of the source of initiative %d", initiativeID)
	if at.IsZero() {
		return fmt.Errorf("%s: time is required: %w", what, domain.ErrInvalid)
	}
	res, err := s.q.ExecContext(ctx, `UPDATE initiative_sources SET created_at = ? WHERE initiative_id = ?`,
		formatTime(at), initiativeID)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}

// ListInitiativeSources returns the links of the project's initiatives,
// archived ones included, in ascending initiative ID order.
func (s *Store) ListInitiativeSources(ctx context.Context, projectID int64) ([]domain.InitiativeSource, error) {
	return s.listSources(ctx, "listing initiative sources",
		`SELECT `+sourceColumns+` FROM initiative_sources s JOIN initiatives i ON i.id = s.initiative_id
		 WHERE i.project_id = ? ORDER BY s.initiative_id`, projectID)
}

// ListInitiativeSourcesByIssue returns the links of the project's initiatives
// to one issue, in ascending initiative ID order.
func (s *Store) ListInitiativeSourcesByIssue(ctx context.Context, projectID int64, provider, namespace, repository string, number int) ([]domain.InitiativeSource, error) {
	return s.listSources(ctx, "listing initiative sources by issue",
		`SELECT `+sourceColumns+` FROM initiative_sources s JOIN initiatives i ON i.id = s.initiative_id
		 WHERE i.project_id = ? AND s.provider = ? AND s.namespace = ? AND s.repository = ? AND s.issue_number = ?
		 ORDER BY s.initiative_id`, projectID, provider, namespace, repository, number)
}

func (s *Store) listSources(ctx context.Context, what, query string, args ...any) ([]domain.InitiativeSource, error) {
	rows, err := s.q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	out := []domain.InitiativeSource{}
	for rows.Next() {
		src, err := scanSource(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out = append(out, src)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}
