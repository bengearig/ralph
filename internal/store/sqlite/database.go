package sqlite

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// ListDependencyRows returns every dependency by milestone, then dependency.
func (s *Store) ListDependencyRows(ctx context.Context) ([]store.MilestoneDependency, error) {
	const what = "listing dependency rows"
	rows, err := s.q.QueryContext(ctx,
		`SELECT milestone_id, depends_on_id, created_at FROM milestone_dependencies ORDER BY milestone_id, depends_on_id`)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	out := []store.MilestoneDependency{}
	for rows.Next() {
		var d store.MilestoneDependency
		var created string
		if err := rows.Scan(&d.MilestoneID, &d.DependsOnID, &created); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		if d.CreatedAt, err = parseTime(created); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

// ListAllCards returns every card record by kind, entity ID, then provider.
func (s *Store) ListAllCards(ctx context.Context) ([]taskmanager.Record, error) {
	return s.queryCards(ctx, "listing all card records",
		`SELECT `+cardColumns+` FROM cards ORDER BY kind, entity_id, provider`)
}

// ListAllOriginIDs returns every origin ID by kind, entity ID, then origin
// store ID.
func (s *Store) ListAllOriginIDs(ctx context.Context) ([]store.OriginID, error) {
	return s.queryOriginIDs(ctx, "listing all origin IDs",
		`SELECT `+originColumns+` FROM origin_ids ORDER BY kind, entity_id, origin_store_id`)
}

// ListMeta returns every metadata key and value.
func (s *Store) ListMeta(ctx context.Context) (map[string]string, error) {
	const what = "listing metadata"
	rows, err := s.q.QueryContext(ctx, `SELECT key, value FROM store_meta`)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out[key] = value
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

// HighestIDs returns the highest ID each table of store.CounterTables issued.
func (s *Store) HighestIDs(ctx context.Context) (map[string]int64, error) {
	const what = "listing highest IDs"
	rows, err := s.q.QueryContext(ctx, `SELECT name, seq FROM sqlite_sequence WHERE seq > 0`)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int64{}
	for rows.Next() {
		var table string
		var seq int64
		if err := rows.Scan(&table, &seq); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		if slices.Contains(store.CounterTables, table) {
			out[table] = seq
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

// RestoreDatabase loads a whole database into the empty store in one
// transaction. It writes no event and no chunk.
func (s *Store) RestoreDatabase(ctx context.Context, d store.DatabaseSnapshot) error {
	return s.inTx(ctx, func(tx *Store) error {
		if err := tx.requireEmptyDatabase(ctx); err != nil {
			return err
		}
		if err := tx.insertDatabaseRows(ctx, d); err != nil {
			return err
		}
		if err := tx.restoreSequences(ctx, store.CounterTables, d.Sequences); err != nil {
			return err
		}
		return tx.checkForeignKeys(ctx)
	})
}

// CheckDatabaseRestore returns the error RestoreDatabase gives when the store
// is not empty.
func (s *Store) CheckDatabaseRestore(ctx context.Context, _ store.DatabaseSnapshot) error {
	return s.inReadTx(ctx, func(tx *Store) error { return tx.requireEmptyDatabase(ctx) })
}

func (s *Store) requireEmptyDatabase(ctx context.Context) error {
	found := map[string]int{}
	for _, table := range store.CopiedTables {
		var n int
		// The table names are constants.
		if err := s.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&n); err != nil {
			return fmt.Errorf("restoring database: checking %s is empty: %w", table, err)
		}
		found[table] = n
	}
	return store.CopyTargetError(found)
}

func (s *Store) insertDatabaseRows(ctx context.Context, d store.DatabaseSnapshot) error {
	insert := func(what, query string, args ...any) error {
		if _, err := s.q.ExecContext(ctx, query, args...); err != nil {
			return mapError(err, "restoring "+what, false)
		}
		return nil
	}
	if err := insert("metadata", `DELETE FROM store_meta`); err != nil {
		return err
	}
	for _, p := range d.Projects {
		if err := insert(fmt.Sprintf("project %d", p.ID),
			`INSERT INTO projects (id, stable_id, slug, name, created_at, updated_at, archived_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			p.ID, p.StableID, p.Slug, p.Name, formatTime(p.CreatedAt), formatTime(p.UpdatedAt),
			nullableTime(p.ArchivedAt)); err != nil {
			return err
		}
	}
	for _, p := range d.Principals {
		if err := insert(fmt.Sprintf("principal %d", p.ID),
			`INSERT INTO principals (`+principalColumns+`) VALUES (?, ?, ?, ?, ?, ?)`,
			p.ID, p.Name, string(p.Kind), p.Admin, formatTime(p.CreatedAt), optionalTimeColumn(p.DisabledAt)); err != nil {
			return err
		}
	}
	for _, k := range d.APIKeys {
		if err := insert(fmt.Sprintf("API key %d", k.ID),
			`INSERT INTO api_keys (`+apiKeyColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			k.ID, k.PrincipalID, k.Name, k.Prefix, k.Hash, formatTime(k.CreatedAt), nullableID(k.CreatedBy),
			optionalTimeColumn(k.ExpiresAt), optionalTimeColumn(k.RevokedAt), nullableID(k.RevokedBy),
			optionalTimeColumn(k.LastUsedAt)); err != nil {
			return err
		}
	}
	for _, g := range d.Grants {
		if err := insert(fmt.Sprintf("grant of principal %d on project %d", g.PrincipalID, g.ProjectID),
			`INSERT INTO project_access (`+grantColumns+`) VALUES (?, ?, ?, ?, ?)`,
			g.PrincipalID, g.ProjectID, string(g.Role), formatTime(g.CreatedAt), nullableID(g.CreatedBy)); err != nil {
			return err
		}
	}
	for _, r := range d.Repositories {
		if err := insert(fmt.Sprintf("repository %d (%s)", r.ID, r.Name),
			`INSERT INTO repositories (id, stable_id, project_id, name, remote_url, base_branch, is_primary, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.StableID, r.ProjectID, r.Name, r.RemoteURL, r.BaseBranch, r.Primary, formatTime(r.CreatedAt)); err != nil {
			return err
		}
	}
	if err := s.insertSnapshotRows(ctx, store.PlanSnapshot{
		Initiatives: d.Initiatives, Milestones: d.Milestones, Dependencies: d.Dependencies, Tasks: d.Tasks,
		Notes: d.Notes, Documents: d.Documents, Imports: d.Imports, ImportLinks: d.ImportLinks, Sources: d.Sources,
		Cards: d.Cards, Meta: d.Meta,
	}); err != nil {
		return err
	}
	for _, o := range d.OriginIDs {
		if err := insert(fmt.Sprintf("origin ID of %s %d", o.Kind, o.EntityID),
			`INSERT INTO origin_ids (`+originColumns+`) VALUES (?, ?, ?, ?)`,
			string(o.Kind), o.EntityID, o.StoreID, o.Display); err != nil {
			return err
		}
	}
	for _, w := range d.Webhooks {
		types, err := json.Marshal(w.EventTypes)
		if err != nil {
			return fmt.Errorf("restoring webhook %d: %w", w.ID, err)
		}
		if err := insert(fmt.Sprintf("webhook %d (%s)", w.ID, w.Name),
			`INSERT INTO webhook_subscriptions (id, project_id, name, url, secret_env, event_types, active, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			w.ID, w.ProjectID, w.Name, w.URL, w.SecretEnv, string(types), w.Active, formatTime(w.CreatedAt)); err != nil {
			return err
		}
	}
	for _, j := range d.CardJobs {
		params, err := json.Marshal(j.Params)
		if err != nil {
			return fmt.Errorf("restoring card job %d: %w", j.ID, err)
		}
		var requestedBy *int64
		if j.RequestedBy != 0 {
			requestedBy = &j.RequestedBy
		}
		if err := insert(fmt.Sprintf("card job %d", j.ID),
			`INSERT INTO card_jobs (id, project_id, kind, params, state, report, error, requested_by, attempts,
				created_at, started_at, finished_at, claimed_until)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			j.ID, j.ProjectID, string(j.Kind), string(params), string(j.State), string(j.Report), j.Error,
			nullableID(requestedBy), j.Attempts, formatTime(j.CreatedAt), formatOptionalTime(j.StartedAt),
			formatOptionalTime(j.FinishedAt), formatOptionalTime(j.ClaimedUntil)); err != nil {
			return err
		}
	}
	return nil
}
