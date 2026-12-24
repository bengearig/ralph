package store

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// PlanSnapshot is a whole plan with every row exactly as it must be stored:
// IDs, stable IDs and times are kept, not generated.
type PlanSnapshot struct {
	ProjectID    int64
	Initiatives  []domain.Initiative
	Milestones   []domain.Milestone
	Dependencies []MilestoneDependency
	Tasks        []domain.Task
	Notes        []domain.TaskNote
	Documents    []domain.Document
	Imports      []domain.Import
	ImportLinks  []ImportLinkRow
	Sources      []domain.InitiativeSource
	// Cards are restored without their delivery state.
	Cards []taskmanager.Record
	Meta  map[string]string
	// Sequences maps a table to the highest ID it has ever issued.
	Sequences map[string]int64
}

// MilestoneDependency says MilestoneID needs DependsOnID merged first.
type MilestoneDependency struct {
	MilestoneID int64
	DependsOnID int64
	CreatedAt   time.Time
}

// ImportLinkRow ties an import to a document it produced.
type ImportLinkRow struct {
	ImportID   int64
	DocumentID int64
	Relation   domain.ImportRelation
	CreatedAt  time.Time
}

// Restorer is implemented by a store that can load a snapshot into an empty
// project, or a whole database into an empty store. RestorePlan keeps the
// snapshot's IDs and times, emits no events and creates no chunks. It is
// optional: the Store interface does not include it.
//
// ListOrphanCards returns the card records whose initiative, milestone or task
// is in no project, ordered by kind, entity ID and provider, leaving out those
// that another project's events are about. RestorePlan into projectID deletes
// them, so that none attaches to a resource that reuses the number. It also
// deletes, without their being listed, any others in no project whose number the
// snapshot restores.
//
// RestoreDatabase loads a whole database, as ReadDatabase reads it, in one
// transaction and on the same terms, but keeping each row's project and the
// cards' delivery state. It replaces the metadata and raises the counters of
// CounterTables, never lowering one, so one can end above the snapshot's. It
// returns CopyTargetError when the store holds any row of CopiedTables other
// than metadata.
//
// CheckDatabaseRestore writes nothing and returns the error RestoreDatabase
// would give for a store that is not empty, or for text this store cannot hold.
type Restorer interface {
	RestorePlan(ctx context.Context, p PlanSnapshot) error
	ListOrphanCards(ctx context.Context, projectID int64) ([]taskmanager.Record, error)
	RestoreDatabase(ctx context.Context, d DatabaseSnapshot) error
	CheckDatabaseRestore(ctx context.Context, d DatabaseSnapshot) error
}

// AsStored returns the plan's rows as RestorePlan stores them: in the plan's
// project, and with cards that have no delivery state.
func (p PlanSnapshot) AsStored() PlanSnapshot {
	p.Initiatives = slices.Clone(p.Initiatives)
	for i := range p.Initiatives {
		p.Initiatives[i].ProjectID = p.ProjectID
	}
	p.Documents = slices.Clone(p.Documents)
	for i := range p.Documents {
		p.Documents[i].ProjectID = p.ProjectID
	}
	p.Imports = slices.Clone(p.Imports)
	for i := range p.Imports {
		p.Imports[i].ProjectID = p.ProjectID
	}
	p.Cards = slices.Clone(p.Cards)
	for i, c := range p.Cards {
		p.Cards[i] = taskmanager.Record{
			Kind: c.Kind, EntityID: c.EntityID, Provider: c.Provider, Key: c.Key, URL: c.URL, ParentKey: c.ParentKey,
		}
	}
	return p
}

// CheckRestoreTarget fails the way RestorePlan does when the project already
// holds a plan, so a caller can tell before writing.
func CheckRestoreTarget(ctx context.Context, st Store, projectID int64) error {
	initiatives, err := st.ListInitiatives(ctx, InitiativeFilter{ProjectID: projectID, Implicit: ImplicitAny})
	if err != nil {
		return err
	}
	documents, err := st.ListDocuments(ctx, DocumentFilter{ProjectID: projectID})
	if err != nil {
		return err
	}
	imports, err := st.ListImports(ctx, projectID, nil)
	if err != nil {
		return err
	}
	sources, err := st.ListInitiativeSources(ctx, projectID)
	if err != nil {
		return err
	}
	cards, err := st.ListProjectCards(ctx, projectID)
	if err != nil {
		return err
	}
	return RestoreTargetError(len(initiatives), len(documents), len(imports), len(sources), len(cards))
}

// RestoreTargetError returns the error RestorePlan gives when the project
// already holds the given numbers of initiatives, documents, imports, source
// links and card records, or nil when all are zero.
func RestoreTargetError(initiatives, documents, imports, sources, cards int) error {
	var found []string
	for _, c := range []struct {
		n    int
		noun string
	}{{initiatives, "initiative"}, {documents, "document"}, {imports, "import"}, {sources, "source link"}, {cards, "card record"}} {
		if c.n == 0 {
			continue
		}
		noun := c.noun
		if c.n != 1 {
			noun += "s"
		}
		found = append(found, fmt.Sprintf("%d %s", c.n, noun))
	}
	if len(found) == 0 {
		return nil
	}
	return fmt.Errorf("restoring plan: target project already holds %s: %w", strings.Join(found, ", "), ErrConflict)
}

// CardOwner names a resource that can have a card.
type CardOwner struct {
	Kind domain.Kind
	ID   int64
}

// CardOwners lists the initiatives, milestones and tasks of the snapshot.
func (p PlanSnapshot) CardOwners() []CardOwner {
	owners := make([]CardOwner, 0, len(p.Initiatives)+len(p.Milestones)+len(p.Tasks))
	for _, i := range p.Initiatives {
		owners = append(owners, CardOwner{domain.KindInitiative, i.ID})
	}
	for _, m := range p.Milestones {
		owners = append(owners, CardOwner{domain.KindMilestone, m.ID})
	}
	for _, t := range p.Tasks {
		owners = append(owners, CardOwner{domain.KindTask, t.ID})
	}
	return owners
}

// CheckSnapshotMeta refuses a snapshot that would change a metadata value of a
// database holding several projects, which all of them share.
func CheckSnapshotMeta(ctx context.Context, st Store, p PlanSnapshot) error {
	if len(p.Meta) == 0 {
		return nil
	}
	projects, err := st.ListProjects(ctx)
	if err != nil {
		return fmt.Errorf("restoring plan: %w", err)
	}
	if len(projects) <= 1 {
		return nil
	}
	for _, key := range slices.Sorted(maps.Keys(p.Meta)) {
		value, err := st.GetMeta(ctx, key)
		switch {
		case errors.Is(err, ErrNotFound):
		case err != nil:
			return fmt.Errorf("restoring plan: %w", err)
		case value != p.Meta[key]:
			return fmt.Errorf("restoring plan: the database's other projects share its metadata %q, which holds another value: %w",
				key, ErrConflict)
		}
	}
	return nil
}

// CheckSnapshotOwners requires the initiative of every source and the entity of
// every card to be in the snapshot. Cards have no foreign key, and that of a
// source also accepts another project's initiative.
func CheckSnapshotOwners(p PlanSnapshot) error {
	owners := map[CardOwner]bool{}
	for _, o := range p.CardOwners() {
		owners[o] = true
	}
	for _, src := range p.Sources {
		if !owners[CardOwner{domain.KindInitiative, src.InitiativeID}] {
			return fmt.Errorf("restoring plan: source %s: initiative %d is not in the snapshot: %w", src.Ref(), src.InitiativeID, ErrNotFound)
		}
	}
	for _, c := range p.Cards {
		if !owners[CardOwner{c.Kind, c.EntityID}] {
			return fmt.Errorf("restoring plan: %s card %q: %s %d is not in the snapshot: %w", c.Provider, c.Key, c.Kind, c.EntityID, ErrNotFound)
		}
	}
	return nil
}

// CheckSnapshotRepositories requires the repository a milestone names to be one
// of the project's, which the foreign key alone does not.
func CheckSnapshotRepositories(ctx context.Context, st Store, p PlanSnapshot) error {
	repos, err := st.ListRepositories(ctx, p.ProjectID)
	if err != nil {
		return fmt.Errorf("restoring plan: %w", err)
	}
	bound := map[int64]bool{}
	for _, r := range repos {
		bound[r.ID] = true
	}
	for _, m := range p.Milestones {
		if m.RepositoryID != nil && !bound[*m.RepositoryID] {
			return fmt.Errorf("restoring plan: milestone %d (%s): repository %d is not bound to the project: %w",
				m.ID, m.Slug, *m.RepositoryID, ErrNotFound)
		}
	}
	return nil
}
