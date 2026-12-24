package store

import (
	"context"
	"fmt"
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
// project. RestorePlan keeps the snapshot's IDs and times, emits no events and
// creates no chunks. It is optional: the Store interface does not include it.
//
// ListOrphanCards returns the card records whose initiative, milestone or task
// is in no project, ordered by kind, entity ID and provider. RestorePlan deletes
// them, so that none attaches to a resource that reuses the number.
type Restorer interface {
	RestorePlan(ctx context.Context, p PlanSnapshot) error
	ListOrphanCards(ctx context.Context) ([]taskmanager.Record, error)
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

// CheckSnapshotOwners requires the initiative of every source and the entity of
// every card to be in the snapshot. Cards have no foreign key, and that of a
// source also accepts another project's initiative.
func CheckSnapshotOwners(p PlanSnapshot) error {
	type owner struct {
		kind domain.Kind
		id   int64
	}
	owners := map[owner]bool{}
	for _, i := range p.Initiatives {
		owners[owner{domain.KindInitiative, i.ID}] = true
	}
	for _, m := range p.Milestones {
		owners[owner{domain.KindMilestone, m.ID}] = true
	}
	for _, t := range p.Tasks {
		owners[owner{domain.KindTask, t.ID}] = true
	}
	for _, src := range p.Sources {
		if !owners[owner{domain.KindInitiative, src.InitiativeID}] {
			return fmt.Errorf("restoring plan: source %s: initiative %d is not in the snapshot: %w", src.Ref(), src.InitiativeID, ErrNotFound)
		}
	}
	for _, c := range p.Cards {
		if !owners[owner{c.Kind, c.EntityID}] {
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
