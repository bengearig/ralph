package sqlite

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/bengearig/ralph/internal/domain"
)

const claimColumns = `c.milestone_id, c.holder, c.host, c.work, c.principal_id,
	(SELECT name FROM principals WHERE id = c.principal_id), c.started_at`

func scanClaim(row scanner) (domain.MilestoneClaim, error) {
	var c domain.MilestoneClaim
	var principalID sql.NullInt64
	var principal sql.NullString
	var started string
	if err := row.Scan(&c.MilestoneID, &c.Holder, &c.Host, &c.Work, &principalID, &principal, &started); err != nil {
		return domain.MilestoneClaim{}, err
	}
	c.PrincipalID, c.Principal = principalID.Int64, principal.String
	var err error
	if c.StartedAt, err = parseTime(started); err != nil {
		return domain.MilestoneClaim{}, err
	}
	return c, nil
}

// ClaimMilestone stores the claim unless another holder has the milestone.
func (s *Store) ClaimMilestone(ctx context.Context, c domain.MilestoneClaim) (domain.MilestoneClaim, error) {
	if err := c.Validate(); err != nil {
		return domain.MilestoneClaim{}, err
	}
	what := fmt.Sprintf("claiming milestone %d", c.MilestoneID)
	var principal *int64
	if c.PrincipalID != 0 {
		principal = &c.PrincipalID
	}
	var kept domain.MilestoneClaim
	err := s.inTx(ctx, func(tx *Store) error {
		if _, err := tx.q.ExecContext(ctx,
			`INSERT INTO milestone_claims (milestone_id, holder, host, work, principal_id, started_at)
			 VALUES (?, ?, ?, ?, ?, ?)
			 ON CONFLICT (milestone_id) DO UPDATE SET host = excluded.host, work = excluded.work,
			     principal_id = excluded.principal_id, started_at = excluded.started_at
			 WHERE milestone_claims.holder = excluded.holder`,
			c.MilestoneID, c.Holder, c.Host, c.Work, nullableID(principal),
			formatTime(createdOr(c.StartedAt, tx.now()))); err != nil {
			return mapError(err, what, false)
		}
		var err error
		kept, err = tx.GetMilestoneClaim(ctx, c.MilestoneID)
		return err
	})
	if err != nil {
		return domain.MilestoneClaim{}, err
	}
	return kept, nil
}

// GetMilestoneClaim returns the milestone's claim.
func (s *Store) GetMilestoneClaim(ctx context.Context, milestoneID int64) (domain.MilestoneClaim, error) {
	c, err := scanClaim(s.q.QueryRowContext(ctx,
		`SELECT `+claimColumns+` FROM milestone_claims c WHERE c.milestone_id = ?`, milestoneID))
	return c, mapError(err, fmt.Sprintf("claim of milestone %d", milestoneID), false)
}

// ListMilestoneClaims returns the claims on a project's milestones.
func (s *Store) ListMilestoneClaims(ctx context.Context, projectID int64) ([]domain.MilestoneClaim, error) {
	const what = "listing milestone claims"
	if projectID == 0 {
		return nil, fmt.Errorf("%s: project ID is required: %w", what, domain.ErrInvalid)
	}
	rows, err := s.q.QueryContext(ctx, `SELECT `+claimColumns+` FROM milestone_claims c
		JOIN milestones m ON m.id = c.milestone_id JOIN initiatives i ON i.id = m.initiative_id
		WHERE i.project_id = ? ORDER BY c.milestone_id`, projectID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	out := []domain.MilestoneClaim{}
	for rows.Next() {
		c, err := scanClaim(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

// DeleteMilestoneClaim removes the milestone's claim.
func (s *Store) DeleteMilestoneClaim(ctx context.Context, milestoneID int64) error {
	what := fmt.Sprintf("releasing milestone %d", milestoneID)
	res, err := s.q.ExecContext(ctx, `DELETE FROM milestone_claims WHERE milestone_id = ?`, milestoneID)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}
