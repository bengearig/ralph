package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// ListDependencyRows returns every dependency by milestone, then dependency.
func (s *Store) ListDependencyRows(ctx context.Context) ([]store.MilestoneDependency, error) {
	return queryAll(ctx, s.q, "listing dependency rows", func(row pgx.Row) (store.MilestoneDependency, error) {
		var d store.MilestoneDependency
		var created string
		if err := row.Scan(&d.MilestoneID, &d.DependsOnID, &created); err != nil {
			return store.MilestoneDependency{}, err
		}
		var err error
		d.CreatedAt, err = parseTime(created)
		return d, err
	}, `SELECT milestone_id, depends_on_id, created_at FROM milestone_dependencies ORDER BY milestone_id, depends_on_id`)
}

// ListAllCards returns every card record by kind, entity ID, then provider.
func (s *Store) ListAllCards(ctx context.Context) ([]taskmanager.Record, error) {
	return queryAll(ctx, s.q, "listing all card records", scanCard,
		`SELECT `+cardColumns+` FROM cards ORDER BY kind, entity_id, provider`)
}

// ListAllOriginIDs returns every origin ID by kind, entity ID, then origin
// store ID.
func (s *Store) ListAllOriginIDs(ctx context.Context) ([]store.OriginID, error) {
	return queryAll(ctx, s.q, "listing all origin IDs", scanOriginID,
		`SELECT `+originColumns+` FROM origin_ids ORDER BY kind, entity_id, origin_store_id`)
}

// ListMeta returns every metadata key and value.
func (s *Store) ListMeta(ctx context.Context) (map[string]string, error) {
	type pair struct{ key, value string }
	pairs, err := queryAll(ctx, s.q, "listing metadata", func(row pgx.Row) (p pair, err error) {
		err = row.Scan(&p.key, &p.value)
		return p, err
	}, `SELECT key, value FROM store_meta`)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(pairs))
	for _, p := range pairs {
		out[p.key] = p.value
	}
	return out, nil
}

// HighestIDs returns the highest ID each table of store.CounterTables issued.
// An ID taken by a write that was rolled back counts.
func (s *Store) HighestIDs(ctx context.Context) (map[string]int64, error) {
	out := map[string]int64{}
	for _, table := range store.CounterTables {
		_, issued, err := s.issuedID(ctx, table)
		if err != nil {
			return nil, fmt.Errorf("listing highest IDs: %s: %w", table, err)
		}
		if issued > 0 {
			out[table] = issued
		}
	}
	return out, nil
}

// RestoreDatabase loads a whole database into the empty store in one
// transaction. It writes no event and no chunk. A restore that is rolled back
// may leave the identity sequences raised, which only skips numbers.
func (s *Store) RestoreDatabase(ctx context.Context, d store.DatabaseSnapshot) error {
	return s.write(ctx, func(tx *Store) error {
		if err := tx.requireEmptyDatabase(ctx); err != nil {
			return err
		}
		if err := tx.insertDatabaseRows(ctx, d); err != nil {
			return err
		}
		// Last, as a sequence change survives a rollback.
		return tx.raiseSequences(ctx, store.CounterTables, d.Sequences)
	})
}

// CheckDatabaseRestore returns the error RestoreDatabase would give for a store
// that is not empty or a value PostgreSQL cannot hold.
func (s *Store) CheckDatabaseRestore(ctx context.Context, d store.DatabaseSnapshot) error {
	return s.inReadTx(ctx, func(tx *Store) error {
		if err := tx.requireEmptyDatabase(ctx); err != nil {
			return err
		}
		check := *tx
		check.checkOnly = true
		return check.insertDatabaseRows(ctx, d)
	})
}

func (s *Store) requireEmptyDatabase(ctx context.Context) error {
	found := map[string]int{}
	for _, table := range store.CopiedTables {
		var n int
		// The table names are constants.
		if err := s.q.QueryRow(ctx, `SELECT COUNT(*) FROM `+table).Scan(&n); err != nil {
			return fmt.Errorf("restoring database: checking %s is empty: %w", table, err)
		}
		found[table] = n
	}
	return store.CopyTargetError(found)
}

// insertDatabaseRows inserts the snapshot. No error quotes a value of a
// principal or key, which could be a key.
func (s *Store) insertDatabaseRows(ctx context.Context, d store.DatabaseSnapshot) error {
	insert := func(row, name, query string, args ...any) error {
		return s.restoreRow(ctx, row, name, query, args...)
	}
	if err := insert("metadata", "", `DELETE FROM store_meta`); err != nil {
		return err
	}
	for _, p := range d.Projects {
		if err := insert(fmt.Sprintf("project %d", p.ID), p.Slug,
			`INSERT INTO projects (id, stable_id, slug, name, created_at, updated_at, archived_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			p.ID, p.StableID, p.Slug, p.Name, formatTime(p.CreatedAt), formatTime(p.UpdatedAt),
			nullableTime(p.ArchivedAt)); err != nil {
			return err
		}
	}
	for _, p := range d.Principals {
		if err := insert(fmt.Sprintf("principal %d", p.ID), "",
			`INSERT INTO principals (`+principalColumns+`) VALUES ($1, $2, $3, $4, $5, $6)`,
			p.ID, p.Name, string(p.Kind), p.Admin, formatTime(p.CreatedAt), optionalTimeColumn(p.DisabledAt)); err != nil {
			return err
		}
	}
	for _, k := range d.APIKeys {
		if err := insert(fmt.Sprintf("API key %d", k.ID), "",
			`INSERT INTO api_keys (`+apiKeyColumns+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
			k.ID, k.PrincipalID, k.Name, k.Prefix, k.Hash, formatTime(k.CreatedAt), k.CreatedBy,
			optionalTimeColumn(k.ExpiresAt), optionalTimeColumn(k.RevokedAt), k.RevokedBy,
			optionalTimeColumn(k.LastUsedAt)); err != nil {
			return err
		}
	}
	for _, g := range d.Grants {
		if err := insert(fmt.Sprintf("grant of principal %d on project %d", g.PrincipalID, g.ProjectID), "",
			`INSERT INTO project_access (`+grantColumns+`) VALUES ($1, $2, $3, $4, $5)`,
			g.PrincipalID, g.ProjectID, string(g.Role), formatTime(g.CreatedAt), g.CreatedBy); err != nil {
			return err
		}
	}
	for _, r := range d.Repositories {
		if err := insert(fmt.Sprintf("repository %d", r.ID), r.Name,
			`INSERT INTO repositories (id, stable_id, project_id, name, remote_url, base_branch, is_primary, created_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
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
		if err := insert(fmt.Sprintf("origin ID of entity %d", o.EntityID), string(o.Kind),
			`INSERT INTO origin_ids (`+originColumns+`) VALUES ($1, $2, $3, $4)`,
			string(o.Kind), o.EntityID, o.StoreID, o.Display); err != nil {
			return err
		}
	}
	for _, w := range d.Webhooks {
		types, err := json.Marshal(w.EventTypes)
		if err != nil {
			return fmt.Errorf("restoring webhook %d: %w", w.ID, err)
		}
		if err := insert(fmt.Sprintf("webhook %d", w.ID), w.Name,
			`INSERT INTO webhook_subscriptions (id, project_id, name, url, secret_env, event_types, active, created_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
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
		if err := insert(fmt.Sprintf("card job %d", j.ID), "",
			`INSERT INTO card_jobs (id, project_id, kind, params, state, report, error, requested_by, attempts,
				created_at, started_at, finished_at, claimed_until)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
			j.ID, j.ProjectID, string(j.Kind), string(params), string(j.State), string(j.Report), j.Error,
			requestedBy, j.Attempts, formatTime(j.CreatedAt), formatOptionalTime(j.StartedAt),
			formatOptionalTime(j.FinishedAt), formatOptionalTime(j.ClaimedUntil)); err != nil {
			return err
		}
	}
	return nil
}
