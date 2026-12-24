package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bengearig/ralph/internal/domain"
)

const sourceColumns = `s.initiative_id, s.provider, s.namespace, s.repository, s.issue_number, s.url, s.snapshot_hash, s.revision, s.checked_at, s.drift_flagged_at, s.created_at, s.updated_at`

func scanSource(row pgx.Row) (domain.InitiativeSource, error) {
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

func checkSourceText(what string, src *domain.InitiativeSource) error {
	return checkText(what, src.Provider, src.Namespace, src.Repository, src.URL, src.SnapshotHash, src.Revision)
}

// GetInitiativeSource returns the initiative's source link.
func (s *Store) GetInitiativeSource(ctx context.Context, initiativeID int64) (domain.InitiativeSource, error) {
	src, err := scanSource(s.q.QueryRow(ctx,
		`SELECT `+sourceColumns+` FROM initiative_sources s WHERE s.initiative_id = $1`, initiativeID))
	if err != nil {
		return domain.InitiativeSource{}, mapError(err, fmt.Sprintf("source of initiative %d", initiativeID), false)
	}
	return src, nil
}

// CreateInitiativeSource stores the link and sets CreatedAt, unless given, and
// UpdatedAt.
func (s *Store) CreateInitiativeSource(ctx context.Context, src *domain.InitiativeSource) error {
	what := fmt.Sprintf("linking source of initiative %d", src.InitiativeID)
	if err := checkSourceText(what, src); err != nil {
		return err
	}
	var created, now time.Time
	err := s.write(ctx, func(tx *Store) error {
		now = time.Now().UTC()
		created = createdOr(src.CreatedAt, now)
		_, err := tx.q.Exec(ctx,
			`INSERT INTO initiative_sources (initiative_id, provider, namespace, repository, issue_number, url, snapshot_hash, revision,
			   checked_at, drift_flagged_at, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
			src.InitiativeID, src.Provider, src.Namespace, src.Repository, src.IssueNumber, src.URL, src.SnapshotHash, src.Revision,
			formatOptionalTime(src.CheckedAt), formatOptionalTime(src.DriftFlaggedAt), formatTime(created), formatTime(now))
		return mapError(err, what, false)
	})
	if err != nil {
		return err
	}
	src.CreatedAt, src.UpdatedAt = created, now
	return nil
}

// UpdateInitiativeSource writes every field but the initiative and creation
// time, and sets UpdatedAt.
func (s *Store) UpdateInitiativeSource(ctx context.Context, src *domain.InitiativeSource) error {
	what := fmt.Sprintf("updating source of initiative %d", src.InitiativeID)
	if err := checkSourceText(what, src); err != nil {
		return err
	}
	var now time.Time
	err := s.write(ctx, func(tx *Store) error {
		now = time.Now().UTC()
		tag, err := tx.q.Exec(ctx,
			`UPDATE initiative_sources SET provider = $1, namespace = $2, repository = $3, issue_number = $4, url = $5,
			   snapshot_hash = $6, revision = $7, checked_at = $8, drift_flagged_at = $9, updated_at = $10
			 WHERE initiative_id = $11`,
			src.Provider, src.Namespace, src.Repository, src.IssueNumber, src.URL, src.SnapshotHash, src.Revision,
			formatOptionalTime(src.CheckedAt), formatOptionalTime(src.DriftFlaggedAt), formatTime(now), src.InitiativeID)
		if err != nil {
			return mapError(err, what, false)
		}
		return affectedOne(tag, what)
	})
	if err != nil {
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
	return s.setColumns(ctx, what, `UPDATE initiative_sources SET created_at = $1 WHERE initiative_id = $2`,
		formatTime(at), initiativeID)
}

// ListInitiativeSources returns the links of the project's initiatives,
// archived ones included, in ascending initiative ID order.
func (s *Store) ListInitiativeSources(ctx context.Context, projectID int64) ([]domain.InitiativeSource, error) {
	return queryAll(ctx, s.q, "listing initiative sources", scanSource,
		`SELECT `+sourceColumns+` FROM initiative_sources s JOIN initiatives i ON i.id = s.initiative_id
		 WHERE i.project_id = $1 ORDER BY s.initiative_id`, projectID)
}

// ListInitiativeSourcesByIssue returns the links of the project's initiatives
// to one issue, in ascending initiative ID order.
func (s *Store) ListInitiativeSourcesByIssue(ctx context.Context, projectID int64, provider, namespace, repository string, number int) ([]domain.InitiativeSource, error) {
	if !holdable(provider, namespace, repository) {
		return []domain.InitiativeSource{}, nil
	}
	return queryAll(ctx, s.q, "listing initiative sources by issue", scanSource,
		`SELECT `+sourceColumns+` FROM initiative_sources s JOIN initiatives i ON i.id = s.initiative_id
		 WHERE i.project_id = $1 AND s.provider = $2 AND s.namespace = $3 AND s.repository = $4 AND s.issue_number = $5
		 ORDER BY s.initiative_id`, projectID, provider, namespace, repository, number)
}
