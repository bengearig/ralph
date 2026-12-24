package postgres

import (
	"context"
	"fmt"

	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

var _ store.Restorer = (*Store)(nil)

// restoredTables are the identity tables RestorePlan fills, which are the only
// ones whose sequences it raises.
var restoredTables = []string{"initiatives", "milestones", "tasks", "task_notes", "documents", "imports"}

// leftoverCards is orphanCards without the records of resources that the events
// of a project other than $1 are about.
const leftoverCards = `(` + orphanCards + `) AND NOT EXISTS (SELECT 1 FROM events e
	WHERE e.project_id <> $1 AND e.kind = cards.kind AND e.resource_id = cards.entity_id)`

// ListOrphanCards returns the leftover records a restore into the project lists
// and deletes.
func (s *Store) ListOrphanCards(ctx context.Context, projectID int64) ([]taskmanager.Record, error) {
	return queryAll(ctx, s.q, "listing leftover card records", scanCard,
		`SELECT `+cardColumns+` FROM cards WHERE `+leftoverCards+` ORDER BY kind, entity_id, provider`, projectID)
}

// RestorePlan loads the snapshot into the empty project with its IDs, stable
// IDs and times, and deletes the leftover card records, in one transaction. It
// writes no event and no chunk. A restore that is rolled back may leave the
// identity sequences raised, which only skips numbers.
func (s *Store) RestorePlan(ctx context.Context, p store.PlanSnapshot) error {
	return s.write(ctx, func(tx *Store) error {
		if err := store.CheckSnapshotOwners(p); err != nil {
			return err
		}
		if err := tx.requireEmptyProject(ctx, p.ProjectID); err != nil {
			return err
		}
		if err := store.CheckSnapshotRepositories(ctx, tx, p); err != nil {
			return err
		}
		if err := store.CheckSnapshotMeta(ctx, tx, p); err != nil {
			return err
		}
		// Before the inserts, which can give a leftover record a resource again.
		if err := tx.deleteLeftoverCards(ctx, p); err != nil {
			return fmt.Errorf("restoring plan: deleting leftover card records: %w", err)
		}
		if err := tx.insertSnapshotRows(ctx, p.AsStored()); err != nil {
			return err
		}
		// Last, as a sequence change survives a rollback.
		return tx.raiseSequences(ctx, restoredTables, p.Sequences)
	})
}

func (s *Store) deleteLeftoverCards(ctx context.Context, p store.PlanSnapshot) error {
	if _, err := s.q.Exec(ctx, `DELETE FROM cards WHERE `+leftoverCards, p.ProjectID); err != nil {
		return err
	}
	for _, o := range p.CardOwners() {
		if _, err := s.q.Exec(ctx, `DELETE FROM cards WHERE kind = $1 AND entity_id = $2 AND (`+orphanCards+`)`,
			string(o.Kind), o.ID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) requireEmptyProject(ctx context.Context, projectID int64) error {
	const what = "restoring plan"
	var exists int64
	if err := s.q.QueryRow(ctx, `SELECT id FROM projects WHERE id = $1`, projectID).Scan(&exists); err != nil {
		return mapError(err, fmt.Sprintf("%s: project %d", what, projectID), false)
	}
	var initiatives, documents, imports, sources int
	if err := s.q.QueryRow(ctx,
		`SELECT (SELECT COUNT(*) FROM initiatives WHERE project_id = $1),
			(SELECT COUNT(*) FROM documents WHERE project_id = $1),
			(SELECT COUNT(*) FROM imports WHERE project_id = $1),
			(SELECT COUNT(*) FROM initiative_sources s JOIN initiatives i ON i.id = s.initiative_id WHERE i.project_id = $1)`,
		projectID).Scan(&initiatives, &documents, &imports, &sources); err != nil {
		return fmt.Errorf("%s: checking the project is empty: %w", what, err)
	}
	cards, err := s.ListProjectCards(ctx, projectID)
	if err != nil {
		return fmt.Errorf("%s: checking the project is empty: %w", what, err)
	}
	return store.RestoreTargetError(initiatives, documents, imports, sources, len(cards))
}

// restoreRow inserts one row of a restore. row identifies it by numbers alone;
// name adds stored text, which is quoted only once it is known to be text.
func (s *Store) restoreRow(ctx context.Context, row, name, query string, args ...any) error {
	what := "restoring " + row
	if name != "" && holdable(name) {
		what += " (" + name + ")"
	}
	for _, a := range args {
		if v, ok := a.(string); ok {
			if err := checkText(what, v); err != nil {
				return err
			}
		}
	}
	if s.checkOnly {
		return nil
	}
	if _, err := s.q.Exec(ctx, query, args...); err != nil {
		return mapError(err, what, false)
	}
	return nil
}

func (s *Store) insertSnapshotRows(ctx context.Context, p store.PlanSnapshot) error {
	insert := func(row, name, query string, args ...any) error {
		return s.restoreRow(ctx, row, name, query, args...)
	}
	for _, i := range p.Initiatives {
		if err := insert(fmt.Sprintf("initiative %d", i.ID), i.Slug,
			`INSERT INTO initiatives (id, stable_id, project_id, slug, title, brief, parent_card, sprint, implicit, branch, base_commit,
				archived_at, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
			i.ID, i.StableID, i.ProjectID, i.Slug, i.Title, i.Brief, i.ParentCard, i.Sprint, i.Implicit,
			i.Git.Branch, i.Git.BaseCommit, nullableTime(i.ArchivedAt),
			formatTime(i.CreatedAt), formatTime(i.UpdatedAt)); err != nil {
			return err
		}
	}
	for _, m := range p.Milestones {
		if err := insert(fmt.Sprintf("milestone %d", m.ID), m.Slug,
			`INSERT INTO milestones (id, stable_id, initiative_id, repository_id, slug, title, description, position,
				branch, base_commit, head_commit, pr_provider, pr_namespace, pr_repository, pr_number, merged_at, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)`,
			m.ID, m.StableID, m.InitiativeID, m.RepositoryID, m.Slug, m.Title, m.Description, m.Position,
			m.Git.Branch, m.Git.BaseCommit, m.Git.HeadCommit,
			m.PullRequest.Provider, m.PullRequest.Namespace, m.PullRequest.Repository, m.PullRequest.Number,
			formatOptionalTime(m.MergedAt), formatTime(m.CreatedAt), formatTime(m.UpdatedAt)); err != nil {
			return err
		}
	}
	for _, d := range p.Dependencies {
		if err := insert(fmt.Sprintf("dependency of milestone %d on %d", d.MilestoneID, d.DependsOnID), "",
			`INSERT INTO milestone_dependencies (milestone_id, depends_on_id, created_at) VALUES ($1, $2, $3)`,
			d.MilestoneID, d.DependsOnID, formatTime(d.CreatedAt)); err != nil {
			return err
		}
	}
	for _, t := range p.Tasks {
		if err := insert(fmt.Sprintf("task %d", t.ID), "",
			`INSERT INTO tasks (id, stable_id, milestone_id, title, description, acceptance_criteria, status, position,
				failure_count, blocked_reason, commit_hash, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
			t.ID, t.StableID, t.MilestoneID, t.Title, t.Description, t.AcceptanceCriteria, string(t.Status), t.Position,
			t.FailureCount, t.BlockedReason, t.Commit, formatTime(t.CreatedAt), formatTime(t.UpdatedAt)); err != nil {
			return err
		}
	}
	for _, n := range p.Notes {
		if err := insert(fmt.Sprintf("note %d", n.ID), "",
			`INSERT INTO task_notes (id, stable_id, task_id, kind, body, created_at) VALUES ($1, $2, $3, $4, $5, $6)`,
			n.ID, n.StableID, n.TaskID, string(n.Kind), n.Body, formatTime(n.CreatedAt)); err != nil {
			return err
		}
	}
	for _, d := range p.Documents {
		if err := insert(fmt.Sprintf("document %d", d.ID), d.Slug,
			`INSERT INTO documents (id, stable_id, project_id, initiative_id, origin_initiative_id, kind, slug, title, body,
				archived_at, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
			d.ID, d.StableID, d.ProjectID, d.InitiativeID, d.OriginInitiativeID, string(d.Kind),
			d.Slug, d.Title, d.Body, nullableTime(d.ArchivedAt), formatTime(d.CreatedAt), formatTime(d.UpdatedAt)); err != nil {
			return err
		}
	}
	for _, im := range p.Imports {
		if err := insert(fmt.Sprintf("import %d", im.ID), im.Path,
			`INSERT INTO imports (id, project_id, path, status, content, content_hash, size, last_done_hash, note,
				queued_at, processed_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
			im.ID, im.ProjectID, im.Path, string(im.Status), im.Content, im.ContentHash, im.Size, im.LastDoneHash, im.Note,
			formatTime(im.QueuedAt), formatOptionalTime(im.ProcessedAt)); err != nil {
			return err
		}
	}
	for _, l := range p.ImportLinks {
		if err := insert(fmt.Sprintf("link of import %d to document %d", l.ImportID, l.DocumentID), "",
			`INSERT INTO import_documents (import_id, document_id, relation, created_at) VALUES ($1, $2, $3, $4)`,
			l.ImportID, l.DocumentID, string(l.Relation), formatTime(l.CreatedAt)); err != nil {
			return err
		}
	}
	for _, src := range p.Sources {
		if err := insert(fmt.Sprintf("source of initiative %d", src.InitiativeID), "",
			`INSERT INTO initiative_sources (initiative_id, provider, namespace, repository, issue_number, url, snapshot_hash, revision,
				checked_at, drift_flagged_at, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
			src.InitiativeID, src.Provider, src.Namespace, src.Repository, src.IssueNumber, src.URL, src.SnapshotHash, src.Revision,
			formatOptionalTime(src.CheckedAt), formatOptionalTime(src.DriftFlaggedAt),
			formatTime(src.CreatedAt), formatTime(src.UpdatedAt)); err != nil {
			return err
		}
	}
	for _, c := range p.Cards {
		if err := insert(fmt.Sprintf("card of entity %d", c.EntityID), c.Provider+" "+string(c.Kind),
			`INSERT INTO cards (`+cardColumns+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
			string(c.Kind), c.EntityID, c.Provider, c.Key, c.URL, c.ParentKey, c.ContentHash, c.LastError,
			formatOptionalTime(c.AttemptedAt), formatOptionalTime(c.SyncedAt)); err != nil {
			return err
		}
	}
	for key, value := range p.Meta {
		if err := insert("metadata", key,
			`INSERT INTO store_meta (key, value) VALUES ($1, $2) ON CONFLICT (key) DO UPDATE SET value = excluded.value`,
			key, value); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) raiseSequences(ctx context.Context, tables []string, sequences map[string]int64) error {
	for _, table := range tables {
		if err := s.raiseSequence(ctx, table, sequences[table]); err != nil {
			return fmt.Errorf("restoring %s counter: %w", table, err)
		}
	}
	return nil
}

// issuedID returns the sequence of an identity table and the last ID it issued.
// The table name is written into SQL, so it must be a constant.
func (s *Store) issuedID(ctx context.Context, table string) (sequence string, issued int64, err error) {
	if err := s.q.QueryRow(ctx, `SELECT pg_get_serial_sequence($1, 'id')`, table).Scan(&sequence); err != nil {
		return "", 0, err
	}
	err = s.q.QueryRow(ctx, `SELECT CASE WHEN is_called THEN last_value ELSE last_value - 1 END FROM `+sequence).Scan(&issued)
	return sequence, issued, err
}

// raiseSequence raises an identity table's sequence so that it issues only IDs
// above atLeast and the table's largest, and never lowers it: a lower one would
// reissue IDs. The table name is written into SQL, so it must be a constant.
func (s *Store) raiseSequence(ctx context.Context, table string, atLeast int64) error {
	sequence, issued, err := s.issuedID(ctx, table)
	if err != nil {
		return err
	}
	var largest int64
	if err := s.q.QueryRow(ctx, `SELECT COALESCE(MAX(id), 0) FROM `+table).Scan(&largest); err != nil {
		return err
	}
	highest := max(atLeast, largest, issued)
	if highest <= 0 {
		return nil
	}
	_, err = s.q.Exec(ctx, `SELECT setval($1::text::regclass, $2)`, sequence, highest)
	return err
}
