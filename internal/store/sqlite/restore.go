package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/store"
)

var _ store.Restorer = (*Store)(nil)

// restoredTables are the AUTOINCREMENT tables RestorePlan fills, which are the
// only ones whose counters it sets.
var restoredTables = []string{"initiatives", "milestones", "tasks", "task_notes", "documents", "imports"}

// RestorePlan loads the snapshot into the empty project with its IDs, stable
// IDs and times, in one transaction. It writes no event and no chunk.
func (s *Store) RestorePlan(ctx context.Context, p store.PlanSnapshot) error {
	return s.inTx(ctx, func(tx *Store) error {
		if err := tx.requireEmptyProject(ctx, p.ProjectID); err != nil {
			return err
		}
		if err := tx.insertSnapshotRows(ctx, p); err != nil {
			return err
		}
		for key, value := range p.Meta {
			if _, err := tx.q.ExecContext(ctx,
				`INSERT INTO store_meta (key, value) VALUES (?, ?)
				 ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value); err != nil {
				return mapError(err, fmt.Sprintf("restoring metadata %q", key), false)
			}
		}
		if err := tx.restoreSequences(ctx, p.Sequences); err != nil {
			return err
		}
		return tx.checkForeignKeys(ctx)
	})
}

func (s *Store) requireEmptyProject(ctx context.Context, projectID int64) error {
	const what = "restoring plan"
	var exists int64
	if err := s.q.QueryRowContext(ctx, `SELECT id FROM projects WHERE id = ?`, projectID).Scan(&exists); err != nil {
		return mapError(err, fmt.Sprintf("%s: project %d", what, projectID), false)
	}
	var initiatives, documents, imports int
	if err := s.q.QueryRowContext(ctx,
		`SELECT (SELECT COUNT(*) FROM initiatives WHERE project_id = ?1),
			(SELECT COUNT(*) FROM documents WHERE project_id = ?1),
			(SELECT COUNT(*) FROM imports WHERE project_id = ?1)`, projectID).Scan(&initiatives, &documents, &imports); err != nil {
		return fmt.Errorf("%s: checking the project is empty: %w", what, err)
	}
	var found []string
	for _, c := range []struct {
		n    int
		noun string
	}{{initiatives, "initiative"}, {documents, "document"}, {imports, "import"}} {
		if c.n == 0 {
			continue
		}
		noun := c.noun
		if c.n != 1 {
			noun += "s"
		}
		found = append(found, fmt.Sprintf("%d %s", c.n, noun))
	}
	if len(found) > 0 {
		return fmt.Errorf("%s: target project already holds %s: %w", what, strings.Join(found, ", "), store.ErrConflict)
	}
	return nil
}

func (s *Store) insertSnapshotRows(ctx context.Context, p store.PlanSnapshot) error {
	insert := func(what, query string, args ...any) error {
		if _, err := s.q.ExecContext(ctx, query, args...); err != nil {
			return mapError(err, "restoring "+what, false)
		}
		return nil
	}
	for _, i := range p.Initiatives {
		if err := insert(fmt.Sprintf("initiative %d (%s)", i.ID, i.Slug),
			`INSERT INTO initiatives (id, stable_id, project_id, slug, title, brief, archived_at, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			i.ID, i.StableID, p.ProjectID, i.Slug, i.Title, i.Brief, nullableTime(i.ArchivedAt),
			formatTime(i.CreatedAt), formatTime(i.UpdatedAt)); err != nil {
			return err
		}
	}
	for _, m := range p.Milestones {
		if err := insert(fmt.Sprintf("milestone %d (%s)", m.ID, m.Slug),
			`INSERT INTO milestones (id, stable_id, initiative_id, repository_id, slug, title, description, position,
				branch, base_commit, head_commit, pr_provider, pr_namespace, pr_repository, pr_number, created_at, updated_at)
			 VALUES (?, ?, ?, NULL, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			m.ID, m.StableID, m.InitiativeID, m.Slug, m.Title, m.Description, m.Position,
			m.Git.Branch, m.Git.BaseCommit, m.Git.HeadCommit,
			m.PullRequest.Provider, m.PullRequest.Namespace, m.PullRequest.Repository, m.PullRequest.Number,
			formatTime(m.CreatedAt), formatTime(m.UpdatedAt)); err != nil {
			return err
		}
	}
	for _, d := range p.Dependencies {
		if err := insert(fmt.Sprintf("dependency of milestone %d on %d", d.MilestoneID, d.DependsOnID),
			`INSERT INTO milestone_dependencies (milestone_id, depends_on_id, created_at) VALUES (?, ?, ?)`,
			d.MilestoneID, d.DependsOnID, formatTime(d.CreatedAt)); err != nil {
			return err
		}
	}
	for _, t := range p.Tasks {
		if err := insert(fmt.Sprintf("task %d", t.ID),
			`INSERT INTO tasks (id, stable_id, milestone_id, title, description, acceptance_criteria, status, position,
				failure_count, blocked_reason, commit_hash, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			t.ID, t.StableID, t.MilestoneID, t.Title, t.Description, t.AcceptanceCriteria, string(t.Status), t.Position,
			t.FailureCount, t.BlockedReason, t.Commit, formatTime(t.CreatedAt), formatTime(t.UpdatedAt)); err != nil {
			return err
		}
	}
	for _, n := range p.Notes {
		if err := insert(fmt.Sprintf("note %d", n.ID),
			`INSERT INTO task_notes (id, stable_id, task_id, kind, body, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			n.ID, n.StableID, n.TaskID, string(n.Kind), n.Body, formatTime(n.CreatedAt)); err != nil {
			return err
		}
	}
	for _, d := range p.Documents {
		if err := insert(fmt.Sprintf("document %d (%s)", d.ID, d.Slug),
			`INSERT INTO documents (id, stable_id, project_id, initiative_id, origin_initiative_id, kind, slug, title, body,
				archived_at, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			d.ID, d.StableID, p.ProjectID, nullableID(d.InitiativeID), nullableID(d.OriginInitiativeID), string(d.Kind),
			d.Slug, d.Title, d.Body, nullableTime(d.ArchivedAt), formatTime(d.CreatedAt), formatTime(d.UpdatedAt)); err != nil {
			return err
		}
	}
	for _, im := range p.Imports {
		if err := insert(fmt.Sprintf("import %d (%s)", im.ID, im.Path),
			`INSERT INTO imports (id, project_id, path, status, content, content_hash, size, last_done_hash, note,
				queued_at, processed_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			im.ID, p.ProjectID, im.Path, string(im.Status), im.Content, im.ContentHash, im.Size, im.LastDoneHash, im.Note,
			formatTime(im.QueuedAt), formatOptionalTime(im.ProcessedAt)); err != nil {
			return err
		}
	}
	for _, l := range p.ImportLinks {
		if err := insert(fmt.Sprintf("link of import %d to document %d", l.ImportID, l.DocumentID),
			`INSERT INTO import_documents (import_id, document_id, relation, created_at) VALUES (?, ?, ?, ?)`,
			l.ImportID, l.DocumentID, string(l.Relation), formatTime(l.CreatedAt)); err != nil {
			return err
		}
	}
	return nil
}

// restoreSequences raises each restored table's counter to the larger of the
// snapshot's value and the table's largest ID.
func (s *Store) restoreSequences(ctx context.Context, sequences map[string]int64) error {
	for _, table := range restoredTables {
		var largest int64
		// The table name comes from restoredTables, never from the snapshot.
		if err := s.q.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM `+table).Scan(&largest); err != nil {
			return fmt.Errorf("restoring %s counter: %w", table, err)
		}
		seq := max(largest, sequences[table])
		var current int64
		err := s.q.QueryRowContext(ctx, `SELECT seq FROM sqlite_sequence WHERE name = ?`, table).Scan(&current)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			_, err = s.q.ExecContext(ctx, `INSERT INTO sqlite_sequence (name, seq) VALUES (?, ?)`, table, seq)
		case err == nil:
			_, err = s.q.ExecContext(ctx, `UPDATE sqlite_sequence SET seq = ? WHERE name = ?`, seq, table)
		}
		if err != nil {
			return fmt.Errorf("restoring %s counter: %w", table, err)
		}
	}
	return nil
}

func (s *Store) checkForeignKeys(ctx context.Context) error {
	const what = "restoring plan: foreign key check"
	rows, err := s.q.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	var findings []string
	for rows.Next() {
		var table, parent string
		var rowid sql.NullInt64
		var fkid int64
		if err := rows.Scan(&table, &rowid, &parent, &fkid); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		findings = append(findings, fmt.Sprintf("%s row %d refers to a missing row of %s", table, rowid.Int64, parent))
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if len(findings) > 0 {
		return fmt.Errorf("%s: %s", what, strings.Join(findings, "; "))
	}
	return nil
}
