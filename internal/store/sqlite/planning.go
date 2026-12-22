package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

const initiativeColumns = `id, stable_id, project_id, slug, title, brief, parent_card, sprint, implicit, branch, base_commit, archived_at, created_at, updated_at`

func scanInitiative(row scanner) (domain.Initiative, error) {
	var i domain.Initiative
	var archived sql.NullString
	var created, updated string
	var implicit int
	if err := row.Scan(&i.ID, &i.StableID, &i.ProjectID, &i.Slug, &i.Title, &i.Brief, &i.ParentCard, &i.Sprint, &implicit, &i.Git.Branch, &i.Git.BaseCommit, &archived, &created, &updated); err != nil {
		return domain.Initiative{}, err
	}
	i.Implicit = implicit == 1
	var err error
	if archived.Valid {
		if i.ArchivedAt, err = parseTime(archived.String); err != nil {
			return domain.Initiative{}, err
		}
	}
	if i.CreatedAt, err = parseTime(created); err != nil {
		return domain.Initiative{}, err
	}
	if i.UpdatedAt, err = parseTime(updated); err != nil {
		return domain.Initiative{}, err
	}
	return i, nil
}

// implicitColumn encodes the implicit marker as 0 or 1.
func implicitColumn(implicit bool) int {
	if implicit {
		return 1
	}
	return 0
}

// implicitClause is the SQL condition selecting by the implicit flag of the
// initiative aliased as alias; it is empty for ImplicitAny.
func implicitClause(alias string, mode store.ImplicitMode) string {
	switch mode {
	case store.ImplicitExclude:
		return ` AND ` + alias + `.implicit = 0`
	case store.ImplicitOnly:
		return ` AND ` + alias + `.implicit = 1`
	}
	return ""
}

// nullableTime is NULL for the zero time.
// mergedAtColumn encodes a merge time; the column is empty when not merged.
func mergedAtColumn(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return formatTime(t)
}

func nullableTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return formatTime(t)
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
	now := s.now().UTC()
	created := createdOr(i.CreatedAt, now)
	res, err := s.q.ExecContext(ctx,
		`INSERT INTO initiatives (stable_id, project_id, slug, title, brief, parent_card, sprint, implicit, branch, base_commit, archived_at, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sid, i.ProjectID, i.Slug, i.Title, i.Brief, i.ParentCard, i.Sprint, implicitColumn(i.Implicit), i.Git.Branch, i.Git.BaseCommit, nullableTime(i.ArchivedAt), formatTime(created), formatTime(now))
	if err != nil {
		return mapError(err, what, false)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	i.ID, i.StableID, i.CreatedAt, i.UpdatedAt = id, sid, created, now
	return nil
}

// GetInitiative returns the initiative with the ID.
func (s *Store) GetInitiative(ctx context.Context, id int64) (domain.Initiative, error) {
	i, err := scanInitiative(s.q.QueryRowContext(ctx, `SELECT `+initiativeColumns+` FROM initiatives WHERE id = ?`, id))
	return i, mapError(err, fmt.Sprintf("initiative %d", id), false)
}

// ListInitiatives returns a project's initiatives in ascending ID order.
func (s *Store) ListInitiatives(ctx context.Context, f store.InitiativeFilter) ([]domain.Initiative, error) {
	if f.ProjectID == 0 {
		return nil, fmt.Errorf("listing initiatives: project ID is required: %w", domain.ErrInvalid)
	}
	query := `SELECT ` + initiativeColumns + ` FROM initiatives WHERE project_id = ?`
	if f.ExcludeArchived {
		query += ` AND archived_at IS NULL`
	}
	query += implicitClause("initiatives", f.Implicit)
	rows, err := s.q.QueryContext(ctx, query+` ORDER BY id`, f.ProjectID)
	if err != nil {
		return nil, fmt.Errorf("listing initiatives: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []domain.Initiative
	for rows.Next() {
		i, err := scanInitiative(rows)
		if err != nil {
			return nil, fmt.Errorf("listing initiatives: %w", err)
		}
		out = append(out, i)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing initiatives: %w", err)
	}
	return out, nil
}

// UpdateInitiative writes the slug, title, brief, parent card and sprint and sets UpdatedAt.
func (s *Store) UpdateInitiative(ctx context.Context, i *domain.Initiative) error {
	if err := i.Validate(); err != nil {
		return err
	}
	what := fmt.Sprintf("updating initiative %d", i.ID)
	now := s.now().UTC()
	res, err := s.q.ExecContext(ctx,
		`UPDATE initiatives SET slug = ?, title = ?, brief = ?, parent_card = ?, sprint = ?, updated_at = ? WHERE id = ?`,
		i.Slug, i.Title, i.Brief, i.ParentCard, i.Sprint, formatTime(now), i.ID)
	if err != nil {
		return mapError(err, what, false)
	}
	if err := affectedOne(res, what); err != nil {
		return err
	}
	i.UpdatedAt = now
	return nil
}

// SetInitiativeArchived sets the archive time; a zero time clears it.
func (s *Store) SetInitiativeArchived(ctx context.Context, id int64, at time.Time) error {
	what := fmt.Sprintf("archiving initiative %d", id)
	res, err := s.q.ExecContext(ctx, `UPDATE initiatives SET archived_at = ? WHERE id = ?`, nullableTime(at), id)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}

// ClearInitiativeImplicit clears the implicit marker.
func (s *Store) ClearInitiativeImplicit(ctx context.Context, id int64) error {
	what := fmt.Sprintf("clearing the implicit marker of initiative %d", id)
	res, err := s.q.ExecContext(ctx, `UPDATE initiatives SET implicit = 0 WHERE id = ?`, id)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}

// SetInitiativeImplicit sets the implicit marker.
func (s *Store) SetInitiativeImplicit(ctx context.Context, id int64) error {
	what := fmt.Sprintf("setting the implicit marker of initiative %d", id)
	res, err := s.q.ExecContext(ctx, `UPDATE initiatives SET implicit = 1 WHERE id = ?`, id)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}

// SetInitiativeGit records the initiative's git state.
func (s *Store) SetInitiativeGit(ctx context.Context, id int64, g domain.InitiativeGit) error {
	what := fmt.Sprintf("recording git state of initiative %d", id)
	res, err := s.q.ExecContext(ctx,
		`UPDATE initiatives SET branch = ?, base_commit = ? WHERE id = ?`,
		g.Branch, g.BaseCommit, id)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}

// DeleteInitiative deletes the initiative; the schema cascades its children.
func (s *Store) DeleteInitiative(ctx context.Context, id int64) error {
	return s.deleteResource(ctx, domain.KindInitiative, id, fmt.Sprintf("deleting initiative %d", id))
}

const milestoneColumns = `m.id, m.stable_id, m.initiative_id, m.repository_id, m.slug, m.title, m.description, m.position,
	m.branch, m.base_commit, m.head_commit, m.pr_provider, m.pr_namespace, m.pr_repository, m.pr_number,
	m.merged_at, m.created_at, m.updated_at`

func scanMilestone(row scanner) (domain.Milestone, error) {
	var m domain.Milestone
	var repo sql.NullInt64
	var merged, created, updated string
	if err := row.Scan(&m.ID, &m.StableID, &m.InitiativeID, &repo, &m.Slug, &m.Title, &m.Description, &m.Position,
		&m.Git.Branch, &m.Git.BaseCommit, &m.Git.HeadCommit,
		&m.PullRequest.Provider, &m.PullRequest.Namespace, &m.PullRequest.Repository, &m.PullRequest.Number,
		&merged, &created, &updated); err != nil {
		return domain.Milestone{}, err
	}
	if repo.Valid {
		m.RepositoryID = &repo.Int64
	}
	var err error
	if merged != "" {
		if m.MergedAt, err = parseTime(merged); err != nil {
			return domain.Milestone{}, err
		}
	}
	if m.CreatedAt, err = parseTime(created); err != nil {
		return domain.Milestone{}, err
	}
	if m.UpdatedAt, err = parseTime(updated); err != nil {
		return domain.Milestone{}, err
	}
	return m, nil
}

func nullableID(id *int64) any {
	if id == nil {
		return nil
	}
	return *id
}

// checkMilestoneRepository verifies, inside the transaction, that the
// milestone's initiative exists and that its repository, when set, exists and
// belongs to the initiative's project.
func (s *Store) checkMilestoneRepository(ctx context.Context, initiativeID int64, repositoryID *int64, what string) error {
	var projectID int64
	if err := s.q.QueryRowContext(ctx, `SELECT project_id FROM initiatives WHERE id = ?`, initiativeID).Scan(&projectID); err != nil {
		return mapError(err, what+": initiative", false)
	}
	if repositoryID == nil {
		return nil
	}
	var repoProject int64
	if err := s.q.QueryRowContext(ctx, `SELECT project_id FROM repositories WHERE id = ?`, *repositoryID).Scan(&repoProject); err != nil {
		return mapError(err, what+": repository", false)
	}
	if repoProject != projectID {
		return fmt.Errorf("%s: repository %d belongs to another project: %w", what, *repositoryID, domain.ErrInvalid)
	}
	return nil
}

// CreateMilestone stores a milestone.
func (s *Store) CreateMilestone(ctx context.Context, m *domain.Milestone) error {
	if err := m.Validate(); err != nil {
		return err
	}
	sid, err := stableID(m.StableID)
	if err != nil {
		return err
	}
	what := fmt.Sprintf("creating milestone %q", m.Slug)
	created := *m
	err = s.inTx(ctx, func(tx *Store) error {
		if err := tx.checkMilestoneRepository(ctx, m.InitiativeID, m.RepositoryID, what); err != nil {
			return err
		}
		now := tx.now().UTC()
		at := createdOr(m.CreatedAt, now)
		res, err := tx.q.ExecContext(ctx,
			`INSERT INTO milestones (stable_id, initiative_id, repository_id, slug, title, description, position,
				branch, base_commit, head_commit, pr_provider, pr_namespace, pr_repository, pr_number, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			sid, m.InitiativeID, nullableID(m.RepositoryID), m.Slug, m.Title, m.Description, m.Position,
			m.Git.Branch, m.Git.BaseCommit, m.Git.HeadCommit,
			m.PullRequest.Provider, m.PullRequest.Namespace, m.PullRequest.Repository, m.PullRequest.Number,
			formatTime(at), formatTime(now))
		if err != nil {
			return mapError(err, what, false)
		}
		created.ID, err = res.LastInsertId()
		if err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		created.StableID, created.CreatedAt, created.UpdatedAt = sid, at, now
		return nil
	})
	if err != nil {
		return err
	}
	*m = created
	return nil
}

// GetMilestone returns the milestone with the ID.
func (s *Store) GetMilestone(ctx context.Context, id int64) (domain.Milestone, error) {
	m, err := scanMilestone(s.q.QueryRowContext(ctx, `SELECT `+milestoneColumns+` FROM milestones m WHERE m.id = ?`, id))
	return m, mapError(err, fmt.Sprintf("milestone %d", id), false)
}

// ListMilestones returns a project's milestones by initiative ID, position, then ID.
func (s *Store) ListMilestones(ctx context.Context, f store.MilestoneFilter) ([]domain.Milestone, error) {
	if f.ProjectID == 0 {
		return nil, fmt.Errorf("listing milestones: project ID is required: %w", domain.ErrInvalid)
	}
	query := `SELECT ` + milestoneColumns + ` FROM milestones m JOIN initiatives i ON i.id = m.initiative_id WHERE i.project_id = ?`
	args := []any{f.ProjectID}
	if f.InitiativeID != 0 {
		query += ` AND m.initiative_id = ?`
		args = append(args, f.InitiativeID)
	}
	if f.ExcludeArchived {
		query += ` AND i.archived_at IS NULL`
	}
	query += implicitClause("i", f.Implicit)
	rows, err := s.q.QueryContext(ctx, query+` ORDER BY m.initiative_id, m.position, m.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("listing milestones: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []domain.Milestone
	for rows.Next() {
		m, err := scanMilestone(rows)
		if err != nil {
			return nil, fmt.Errorf("listing milestones: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing milestones: %w", err)
	}
	return out, nil
}

// UpdateMilestone writes the repository, slug, title, description and position
// and sets UpdatedAt.
func (s *Store) UpdateMilestone(ctx context.Context, m *domain.Milestone) error {
	if err := m.Validate(); err != nil {
		return err
	}
	what := fmt.Sprintf("updating milestone %d", m.ID)
	var updatedAt time.Time
	err := s.inTx(ctx, func(tx *Store) error {
		var initiativeID int64
		if err := tx.q.QueryRowContext(ctx, `SELECT initiative_id FROM milestones WHERE id = ?`, m.ID).Scan(&initiativeID); err != nil {
			return mapError(err, what, false)
		}
		if err := tx.checkMilestoneRepository(ctx, initiativeID, m.RepositoryID, what); err != nil {
			return err
		}
		updatedAt = tx.now().UTC()
		res, err := tx.q.ExecContext(ctx,
			`UPDATE milestones SET repository_id = ?, slug = ?, title = ?, description = ?, position = ?, updated_at = ? WHERE id = ?`,
			nullableID(m.RepositoryID), m.Slug, m.Title, m.Description, m.Position, formatTime(updatedAt), m.ID)
		if err != nil {
			return mapError(err, what, false)
		}
		return affectedOne(res, what)
	})
	if err != nil {
		return err
	}
	m.UpdatedAt = updatedAt
	return nil
}

// SetMilestoneGit records the milestone's git state.
func (s *Store) SetMilestoneGit(ctx context.Context, id int64, g domain.MilestoneGit) error {
	what := fmt.Sprintf("recording git state of milestone %d", id)
	res, err := s.q.ExecContext(ctx,
		`UPDATE milestones SET branch = ?, base_commit = ?, head_commit = ? WHERE id = ?`,
		g.Branch, g.BaseCommit, g.HeadCommit, id)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}

// SetMilestonePullRequest records the pull request; a zero record clears it.
func (s *Store) SetMilestonePullRequest(ctx context.Context, id int64, pr domain.PullRequestRecord) error {
	what := fmt.Sprintf("recording pull request of milestone %d", id)
	res, err := s.q.ExecContext(ctx,
		`UPDATE milestones SET pr_provider = ?, pr_namespace = ?, pr_repository = ?, pr_number = ? WHERE id = ?`,
		pr.Provider, pr.Namespace, pr.Repository, pr.Number, id)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}

// SetMilestoneMerged records when the milestone merged; a milestone already
// merged keeps its first time.
func (s *Store) SetMilestoneMerged(ctx context.Context, id int64, at time.Time) error {
	what := fmt.Sprintf("recording merge of milestone %d", id)
	if at.IsZero() {
		return fmt.Errorf("%s: time is required: %w", what, domain.ErrInvalid)
	}
	res, err := s.q.ExecContext(ctx,
		`UPDATE milestones SET merged_at = CASE WHEN merged_at = '' THEN ? ELSE merged_at END WHERE id = ?`,
		formatTime(at), id)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}

// ReplaceMilestoneMerged writes the merge time; a zero time clears it.
func (s *Store) ReplaceMilestoneMerged(ctx context.Context, id int64, at time.Time) error {
	what := fmt.Sprintf("replacing the merge time of milestone %d", id)
	res, err := s.q.ExecContext(ctx, `UPDATE milestones SET merged_at = ? WHERE id = ?`, mergedAtColumn(at), id)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}

// SetMilestoneInitiative moves the milestone within its project.
func (s *Store) SetMilestoneInitiative(ctx context.Context, id, initiativeID int64) error {
	what := fmt.Sprintf("moving milestone %d", id)
	return s.inTx(ctx, func(tx *Store) error {
		var from, to int64
		if err := tx.q.QueryRowContext(ctx,
			`SELECT i.project_id FROM milestones m JOIN initiatives i ON i.id = m.initiative_id WHERE m.id = ?`, id).Scan(&from); err != nil {
			return mapError(err, what, false)
		}
		if err := tx.q.QueryRowContext(ctx, `SELECT project_id FROM initiatives WHERE id = ?`, initiativeID).Scan(&to); err != nil {
			return mapError(err, what+": initiative", false)
		}
		if from != to {
			return fmt.Errorf("%s: initiative %d belongs to another project: %w", what, initiativeID, domain.ErrInvalid)
		}
		res, err := tx.q.ExecContext(ctx, `UPDATE milestones SET initiative_id = ? WHERE id = ?`, initiativeID, id)
		if err != nil {
			return mapError(err, what, false)
		}
		return affectedOne(res, what)
	})
}

// DeleteMilestone deletes the milestone; the schema cascades its children and edges.
func (s *Store) DeleteMilestone(ctx context.Context, id int64) error {
	return s.deleteResource(ctx, domain.KindMilestone, id, fmt.Sprintf("deleting milestone %d", id))
}

// SetMilestoneDependencies replaces the milestone's dependency set.
func (s *Store) SetMilestoneDependencies(ctx context.Context, id int64, dependsOn []int64) error {
	what := fmt.Sprintf("setting dependencies of milestone %d", id)
	distinct := make([]int64, 0, len(dependsOn))
	seen := make(map[int64]bool, len(dependsOn))
	for _, d := range dependsOn {
		if d == id {
			return fmt.Errorf("%s: a milestone cannot depend on itself: %w", what, domain.ErrInvalid)
		}
		if !seen[d] {
			seen[d] = true
			distinct = append(distinct, d)
		}
	}
	return s.inTx(ctx, func(tx *Store) error {
		for _, m := range append([]int64{id}, distinct...) {
			var found int64
			if err := tx.q.QueryRowContext(ctx, `SELECT id FROM milestones WHERE id = ?`, m).Scan(&found); err != nil {
				return mapError(err, fmt.Sprintf("%s: milestone %d", what, m), false)
			}
		}
		if _, err := tx.q.ExecContext(ctx, `DELETE FROM milestone_dependencies WHERE milestone_id = ?`, id); err != nil {
			return mapError(err, what, false)
		}
		now := formatTime(tx.now())
		for _, d := range distinct {
			if _, err := tx.q.ExecContext(ctx,
				`INSERT INTO milestone_dependencies (milestone_id, depends_on_id, created_at) VALUES (?, ?, ?)`,
				id, d, now); err != nil {
				return mapError(err, what, false)
			}
		}
		return nil
	})
}

// ListMilestoneDependencies maps each milestone that has dependencies to them,
// ascending, for one initiative or, when initiativeID is zero, the project.
func (s *Store) ListMilestoneDependencies(ctx context.Context, projectID, initiativeID int64) (map[int64][]int64, error) {
	if projectID == 0 {
		return nil, fmt.Errorf("listing milestone dependencies: project ID is required: %w", domain.ErrInvalid)
	}
	var b strings.Builder
	b.WriteString(`SELECT d.milestone_id, d.depends_on_id FROM milestone_dependencies d
		JOIN milestones m ON m.id = d.milestone_id
		JOIN initiatives i ON i.id = m.initiative_id
		WHERE i.project_id = ?`)
	args := []any{projectID}
	if initiativeID != 0 {
		b.WriteString(` AND m.initiative_id = ?`)
		args = append(args, initiativeID)
	}
	b.WriteString(` ORDER BY d.milestone_id, d.depends_on_id`)
	rows, err := s.q.QueryContext(ctx, b.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("listing milestone dependencies: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[int64][]int64{}
	for rows.Next() {
		var from, to int64
		if err := rows.Scan(&from, &to); err != nil {
			return nil, fmt.Errorf("listing milestone dependencies: %w", err)
		}
		out[from] = append(out[from], to)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing milestone dependencies: %w", err)
	}
	return out, nil
}

// ListDependents returns the milestones that depend on the milestone, ascending.
func (s *Store) ListDependents(ctx context.Context, id int64) ([]int64, error) {
	rows, err := s.q.QueryContext(ctx,
		`SELECT milestone_id FROM milestone_dependencies WHERE depends_on_id = ? ORDER BY milestone_id`, id)
	if err != nil {
		return nil, fmt.Errorf("listing dependents of milestone %d: %w", id, err)
	}
	defer func() { _ = rows.Close() }()
	var out []int64
	for rows.Next() {
		var d int64
		if err := rows.Scan(&d); err != nil {
			return nil, fmt.Errorf("listing dependents of milestone %d: %w", id, err)
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing dependents of milestone %d: %w", id, err)
	}
	return out, nil
}
