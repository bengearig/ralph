package store

import (
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/webhook"
)

// TableCount is the number of rows a snapshot holds of a table of CopiedTables.
type TableCount struct {
	Table string `json:"table"`
	Rows  int    `json:"rows"`
}

// DatabaseDifference is something two snapshots disagree on. It names no
// stored value, which could be a secret.
type DatabaseDifference struct {
	Table   string `json:"table"`
	Row     string `json:"row,omitempty"`
	Problem string `json:"problem"`
}

type snapshotRow struct {
	key   string
	value any
}

type snapshotTable struct {
	name string
	rows []snapshotRow
}

func keyed[T any](name string, rows []T, key func(T) string) snapshotTable {
	t := snapshotTable{name: name}
	for _, r := range rows {
		t.rows = append(t.rows, snapshotRow{key(r), r})
	}
	return t
}

func byID[T any](name string, rows []T, id func(T) int64) snapshotTable {
	return keyed(name, rows, func(r T) string { return fmt.Sprint(id(r)) })
}

type metaValue struct{ Value string }

// tables returns the snapshot's rows in the order of CopiedTables.
func (d DatabaseSnapshot) tables() []snapshotTable {
	meta := snapshotTable{name: "store_meta"}
	for _, k := range slices.Sorted(maps.Keys(d.Meta)) {
		meta.rows = append(meta.rows, snapshotRow{k, metaValue{d.Meta[k]}})
	}
	return []snapshotTable{
		byID("projects", d.Projects, func(r domain.Project) int64 { return r.ID }),
		byID("principals", d.Principals, func(r domain.Principal) int64 { return r.ID }),
		byID("api_keys", d.APIKeys, func(r domain.APIKey) int64 { return r.ID }),
		keyed("project_access", d.Grants, func(r domain.Grant) string {
			return fmt.Sprintf("principal %d, project %d", r.PrincipalID, r.ProjectID)
		}),
		byID("repositories", d.Repositories, func(r domain.Repository) int64 { return r.ID }),
		byID("initiatives", d.Initiatives, func(r domain.Initiative) int64 { return r.ID }),
		byID("milestones", d.Milestones, func(r domain.Milestone) int64 { return r.ID }),
		keyed("milestone_dependencies", d.Dependencies, func(r MilestoneDependency) string {
			return fmt.Sprintf("%d on %d", r.MilestoneID, r.DependsOnID)
		}),
		byID("tasks", d.Tasks, func(r domain.Task) int64 { return r.ID }),
		byID("task_notes", d.Notes, func(r domain.TaskNote) int64 { return r.ID }),
		byID("documents", d.Documents, func(r domain.Document) int64 { return r.ID }),
		byID("imports", d.Imports, func(r domain.Import) int64 { return r.ID }),
		keyed("import_documents", d.ImportLinks, func(r ImportLinkRow) string {
			return fmt.Sprintf("import %d, document %d, %s", r.ImportID, r.DocumentID, r.Relation)
		}),
		byID("initiative_sources", d.Sources, func(r domain.InitiativeSource) int64 { return r.InitiativeID }),
		keyed("cards", d.Cards, func(r taskmanager.Record) string {
			return fmt.Sprintf("%s %d, %s", r.Kind, r.EntityID, r.Provider)
		}),
		keyed("origin_ids", d.OriginIDs, func(r OriginID) string {
			return fmt.Sprintf("%s %d, %s", r.Kind, r.EntityID, r.StoreID)
		}),
		byID("webhook_subscriptions", d.Webhooks, func(r webhook.Subscription) int64 { return r.ID }),
		byID("card_jobs", d.CardJobs, func(r taskmanager.Job) int64 { return r.ID }),
		meta,
	}
}

// Counts returns the rows of each table of CopiedTables, in that order.
func (d DatabaseSnapshot) Counts() []TableCount {
	tables := d.tables()
	out := make([]TableCount, len(tables))
	for i, t := range tables {
		out[i] = TableCount{Table: t.name, Rows: len(t.rows)}
	}
	return out
}

// DiffDatabases compares what a restore of want must hold with got: every row,
// every field, and the counters, which may end above want's.
func DiffDatabases(want, got DatabaseSnapshot) []DatabaseDifference {
	out := []DatabaseDifference{}
	held := got.tables()
	for i, w := range want.tables() {
		g := map[string]any{}
		for _, r := range held[i].rows {
			g[r.key] = r.value
		}
		for _, r := range w.rows {
			other, ok := g[r.key]
			if !ok {
				out = append(out, DatabaseDifference{w.name, r.key, "missing from the target"})
				continue
			}
			delete(g, r.key)
			a, b := reflect.ValueOf(r.value), reflect.ValueOf(other)
			for f := range a.NumField() {
				if !reflect.DeepEqual(a.Field(f).Interface(), b.Field(f).Interface()) {
					out = append(out, DatabaseDifference{w.name, r.key, a.Type().Field(f).Name + " differs"})
				}
			}
		}
		for _, key := range slices.Sorted(maps.Keys(g)) {
			out = append(out, DatabaseDifference{w.name, key, "not in the source"})
		}
	}
	for _, table := range CounterTables {
		if got.Sequences[table] < want.Sequences[table] {
			out = append(out, DatabaseDifference{Table: table, Problem: "the highest issued ID is lower than in the source"})
		}
	}
	return out
}
