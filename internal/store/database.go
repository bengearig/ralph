package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/webhook"
)

// DatabaseSnapshot is what a copy of a whole database carries, every row exactly
// as it must be stored. It holds the rows of CopiedTables.
type DatabaseSnapshot struct {
	Projects     []domain.Project
	Repositories []domain.Repository
	Initiatives  []domain.Initiative
	Milestones   []domain.Milestone
	Dependencies []MilestoneDependency
	Tasks        []domain.Task
	Notes        []domain.TaskNote
	Documents    []domain.Document
	Imports      []domain.Import
	ImportLinks  []ImportLinkRow
	Sources      []domain.InitiativeSource
	// Cards keep their delivery state, and include those of deleted resources,
	// whose cancellation is still owed to the tracker.
	Cards     []taskmanager.Record
	OriginIDs []OriginID
	Webhooks  []webhook.Subscription
	// CardJobs holds the finished jobs. A queued or running one is left behind:
	// running it again on the copy could repeat what it already did.
	CardJobs   []taskmanager.Job
	Principals []domain.Principal
	APIKeys    []domain.APIKey
	Grants     []domain.Grant
	// Meta holds every key, as each describes the data rather than the database
	// holding it. StoreIDMetaKey in particular is carried because origin IDs of
	// other clones, and the identifier each checkout recorded, name this store.
	Meta map[string]string
	// Sequences maps a table of CounterTables to the highest ID it has ever
	// issued; a table that issued none is absent.
	Sequences map[string]int64
}

// CopiedTables are the tables a database copy carries, each after those it
// refers to.
var CopiedTables = []string{
	"projects", "principals", "api_keys", "project_access", "repositories", "initiatives", "milestones",
	"milestone_dependencies", "tasks", "task_notes", "documents", "imports", "import_documents",
	"initiative_sources", "cards", "origin_ids", "webhook_subscriptions", "card_jobs", "store_meta",
}

// LeftBehindTables are the tables a database copy leaves empty: the outbox and
// what tracks its delivery, this clone's sync base, the search index, which
// indexing rebuilds, and the claims of runs, which their holders take again.
var LeftBehindTables = []string{
	"events", "event_consumers", "event_deliveries", "webhook_deliveries", "plan_sync_base", "index_inbox", "chunks",
	"milestone_claims",
}

// CounterTables are the tables whose highest issued ID a database copy keeps.
// Events are left behind, but webhook receivers tell deliveries apart by event
// ID, so a copy must not issue one again.
var CounterTables = []string{
	"projects", "principals", "api_keys", "repositories", "initiatives", "milestones", "tasks", "task_notes",
	"documents", "imports", "webhook_subscriptions", "card_jobs", "events",
}

// CopyTargetError returns the error RestoreDatabase gives when the target holds
// the given numbers of rows by table, or nil when it holds none. Metadata does
// not count, as a restore replaces it.
func CopyTargetError(rows map[string]int) error {
	var found []string
	for _, table := range CopiedTables {
		n := rows[table]
		if n == 0 || table == "store_meta" {
			continue
		}
		noun := "row"
		if n != 1 {
			noun = "rows"
		}
		found = append(found, fmt.Sprintf("%d %s of %s", n, noun, table))
	}
	if len(found) == 0 {
		return nil
	}
	return fmt.Errorf("restoring database: target already holds %s: %w", strings.Join(found, ", "), ErrConflict)
}

// ReadDatabase reads the whole database in one transaction. The store must be
// an IdentityStore.
func ReadDatabase(ctx context.Context, st Store) (DatabaseSnapshot, error) {
	var d DatabaseSnapshot
	err := st.InTx(ctx, func(tx Store) error {
		var err error
		d, err = readDatabase(ctx, tx)
		return err
	})
	if err != nil {
		return DatabaseSnapshot{}, fmt.Errorf("reading database: %w", err)
	}
	return d, nil
}

func readDatabase(ctx context.Context, st Store) (d DatabaseSnapshot, err error) {
	ids, ok := st.(IdentityStore)
	if !ok {
		return d, errors.New("this store holds no identities to read")
	}
	if d.Projects, err = st.ListProjects(ctx); err != nil {
		return d, err
	}
	for _, p := range d.Projects {
		if err := d.readProject(ctx, st, p.ID); err != nil {
			return d, fmt.Errorf("project %d: %w", p.ID, err)
		}
	}
	sortByID(d.Repositories, func(r domain.Repository) int64 { return r.ID })
	sortByID(d.Initiatives, func(i domain.Initiative) int64 { return i.ID })
	sortByID(d.Milestones, func(m domain.Milestone) int64 { return m.ID })
	sortByID(d.Tasks, func(t domain.Task) int64 { return t.ID })
	sortByID(d.Notes, func(n domain.TaskNote) int64 { return n.ID })
	sortByID(d.Documents, func(doc domain.Document) int64 { return doc.ID })
	sortByID(d.Imports, func(im domain.Import) int64 { return im.ID })
	sortByID(d.Sources, func(s domain.InitiativeSource) int64 { return s.InitiativeID })
	sortByID(d.Webhooks, func(w webhook.Subscription) int64 { return w.ID })
	sortByID(d.CardJobs, func(j taskmanager.Job) int64 { return j.ID })
	slices.SortFunc(d.ImportLinks, func(a, b ImportLinkRow) int {
		return cmp.Or(cmp.Compare(a.ImportID, b.ImportID), cmp.Compare(a.DocumentID, b.DocumentID),
			cmp.Compare(a.Relation, b.Relation))
	})

	if d.Dependencies, err = st.ListDependencyRows(ctx); err != nil {
		return d, err
	}
	if d.Cards, err = st.ListAllCards(ctx); err != nil {
		return d, err
	}
	if d.OriginIDs, err = st.ListAllOriginIDs(ctx); err != nil {
		return d, err
	}
	if d.Principals, err = ids.ListPrincipals(ctx); err != nil {
		return d, err
	}
	if d.APIKeys, err = ids.ListAPIKeys(ctx, 0); err != nil {
		return d, err
	}
	if d.Grants, err = ids.ListGrants(ctx, GrantFilter{}); err != nil {
		return d, err
	}
	if d.Meta, err = st.ListMeta(ctx); err != nil {
		return d, err
	}
	d.Sequences, err = st.HighestIDs(ctx)
	return d, err
}

func (d *DatabaseSnapshot) readProject(ctx context.Context, st Store, projectID int64) error {
	repos, err := st.ListRepositories(ctx, projectID)
	if err != nil {
		return err
	}
	initiatives, err := st.ListInitiatives(ctx, InitiativeFilter{ProjectID: projectID})
	if err != nil {
		return err
	}
	milestones, err := st.ListMilestones(ctx, MilestoneFilter{ProjectID: projectID})
	if err != nil {
		return err
	}
	tasks, err := st.ListTasks(ctx, TaskFilter{ProjectID: projectID})
	if err != nil {
		return err
	}
	for _, t := range tasks {
		notes, err := st.ListTaskNotes(ctx, t.ID)
		if err != nil {
			return err
		}
		d.Notes = append(d.Notes, notes...)
	}
	documents, err := st.ListDocuments(ctx, DocumentFilter{ProjectID: projectID})
	if err != nil {
		return err
	}
	imports, err := st.ListImports(ctx, projectID, nil)
	if err != nil {
		return err
	}
	for _, im := range imports {
		links, err := st.ListImportLinks(ctx, im.ID)
		if err != nil {
			return err
		}
		for _, l := range links {
			d.ImportLinks = append(d.ImportLinks,
				ImportLinkRow{ImportID: im.ID, DocumentID: l.DocumentID, Relation: l.Relation, CreatedAt: l.CreatedAt})
		}
	}
	sources, err := st.ListInitiativeSources(ctx, projectID)
	if err != nil {
		return err
	}
	webhooks, err := st.ListWebhooks(ctx, projectID, false)
	if err != nil {
		return err
	}
	jobs, err := st.ListCardJobs(ctx, projectID, taskmanager.JobFilter{})
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if j.State == taskmanager.JobDone || j.State == taskmanager.JobFailed {
			d.CardJobs = append(d.CardJobs, j)
		}
	}
	d.Repositories = append(d.Repositories, repos...)
	d.Initiatives = append(d.Initiatives, initiatives...)
	d.Milestones = append(d.Milestones, milestones...)
	d.Tasks = append(d.Tasks, tasks...)
	d.Documents = append(d.Documents, documents...)
	d.Imports = append(d.Imports, imports...)
	d.Sources = append(d.Sources, sources...)
	d.Webhooks = append(d.Webhooks, webhooks...)
	return nil
}

func sortByID[T any](rows []T, id func(T) int64) {
	slices.SortFunc(rows, func(a, b T) int { return cmp.Compare(id(a), id(b)) })
}
