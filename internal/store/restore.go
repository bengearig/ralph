package store

import (
	"context"
	"time"

	"github.com/bengearig/ralph/internal/domain"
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
	Meta         map[string]string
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
type Restorer interface {
	RestorePlan(ctx context.Context, p PlanSnapshot) error
}
