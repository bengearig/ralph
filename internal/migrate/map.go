package migrate

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

// ErrCardData marks a source that holds card data, which the new store cannot
// carry.
var ErrCardData = errors.New("source holds card data")

// maxViolations is how many violations Map reports.
const maxViolations = 20

// Options configures Map.
type Options struct {
	ProjectID int64
	// PrimaryRepositoryID is informational: milestones keep a nil RepositoryID.
	PrimaryRepositoryID int64
	// NewStableID makes a stable ID; nil means domain.NewStableID.
	NewStableID func() (string, error)
}

// Mapping is a source mapped onto a plan snapshot.
type Mapping struct {
	Snapshot store.PlanSnapshot
	Warnings []Warning
}

// Warning reports something that does not stop the migration.
type Warning struct {
	Table   string `json:"table"`
	ID      int64  `json:"id"`
	Message string `json:"message"`
}

type mapper struct {
	violations []string
}

func (m *mapper) fail(table string, id int64, format string, args ...any) {
	m.violations = append(m.violations, fmt.Sprintf("%s id %d: %s", table, id, fmt.Sprintf(format, args...)))
}

// check records err and reports whether there was none.
func (m *mapper) check(table string, id int64, err error) bool {
	if err != nil {
		m.fail(table, id, "%v", err)
	}
	return err == nil
}

// time parses a stored time into UTC; an empty text is a zero time only when
// optional is set.
func (m *mapper) time(table string, id int64, column, text string, optional bool) time.Time {
	if text == "" {
		if !optional {
			m.fail(table, id, "%s is empty", column)
		}
		return time.Time{}
	}
	parsed, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		m.fail(table, id, "%s %q does not parse: %v", column, text, err)
		return time.Time{}
	}
	return parsed.UTC()
}

// cardFindings lists the card data a source holds.
func cardFindings(src *Source) []string {
	var findings []string
	if src.CardCount > 0 {
		findings = append(findings, fmt.Sprintf("%d card records", src.CardCount))
	}
	initiatives := slices.SortedFunc(slices.Values(src.Initiatives), func(a, b Initiative) int { return int(a.ID - b.ID) })
	for _, in := range initiatives {
		if in.ParentCard != "" {
			findings = append(findings, fmt.Sprintf("initiative %d has a parent card", in.ID))
		}
	}
	for _, in := range initiatives {
		if in.Sprint != "" {
			findings = append(findings, fmt.Sprintf("initiative %d has a sprint", in.ID))
		}
	}
	return findings
}

// Map maps src onto a plan snapshot. It refuses card data first, then reports
// up to 20 violations at once; on any error it returns the zero Mapping.
func Map(src *Source, opt Options) (Mapping, error) {
	if findings := cardFindings(src); len(findings) > 0 {
		return Mapping{}, fmt.Errorf("%w, which this migration does not carry over: %s", ErrCardData, strings.Join(findings, "; "))
	}
	newID := opt.NewStableID
	if newID == nil {
		newID = domain.NewStableID
	}

	m := &mapper{}
	snap := store.PlanSnapshot{
		ProjectID: opt.ProjectID,
		Meta:      make(map[string]string, len(src.Meta)),
		Sequences: maps.Clone(src.Sequences),
	}
	if snap.Sequences == nil {
		snap.Sequences = map[string]int64{}
	}
	var warnings []Warning

	initiatives := map[int64]bool{}
	slugs := map[string]int64{}
	for _, in := range src.Initiatives {
		const table = "initiatives"
		out := domain.Initiative{
			ID: in.ID, ProjectID: opt.ProjectID, Slug: in.Slug, Title: in.Title, Brief: in.Brief,
			CreatedAt:  m.time(table, in.ID, "created_at", in.CreatedAt, false),
			UpdatedAt:  m.time(table, in.ID, "updated_at", in.UpdatedAt, false),
			ArchivedAt: m.time(table, in.ID, "archived_at", in.ArchivedAt, true),
		}
		m.check(table, in.ID, out.Validate())
		if first, dup := slugs[in.Slug]; dup {
			m.fail(table, in.ID, "slug %q is already used by id %d", in.Slug, first)
		} else {
			slugs[in.Slug] = in.ID
		}
		initiatives[in.ID] = true
		snap.Initiatives = append(snap.Initiatives, out)
	}

	milestones := map[int64]bool{}
	milestoneSlugs := map[[2]any]int64{}
	for _, ms := range src.Milestones {
		const table = "milestones"
		out := domain.Milestone{
			ID: ms.ID, InitiativeID: ms.InitiativeID, Slug: ms.Slug, Title: ms.Title, Description: ms.Description,
			Position:    int(ms.Position),
			Git:         domain.MilestoneGit{Branch: ms.Branch, BaseCommit: ms.BaseCommit, HeadCommit: ms.HeadCommit},
			PullRequest: domain.PullRequestRecord{Provider: ms.PRProvider, Namespace: ms.PRNamespace, Repository: ms.PRRepository, Number: int(ms.PRNumber)},
			CreatedAt:   m.time(table, ms.ID, "created_at", ms.CreatedAt, false),
			UpdatedAt:   m.time(table, ms.ID, "updated_at", ms.UpdatedAt, false),
		}
		m.check(table, ms.ID, out.Validate())
		if !initiatives[ms.InitiativeID] {
			m.fail(table, ms.ID, "initiative %d does not exist", ms.InitiativeID)
		}
		key := [2]any{ms.InitiativeID, ms.Slug}
		if first, dup := milestoneSlugs[key]; dup {
			m.fail(table, ms.ID, "slug %q is already used by id %d in initiative %d", ms.Slug, first, ms.InitiativeID)
		} else {
			milestoneSlugs[key] = ms.ID
		}
		milestones[ms.ID] = true
		snap.Milestones = append(snap.Milestones, out)
	}

	for _, d := range src.Dependencies {
		const table = "milestone_dependencies"
		if !milestones[d.MilestoneID] {
			m.fail(table, d.MilestoneID, "milestone %d does not exist", d.MilestoneID)
		}
		if !milestones[d.DependsOnID] {
			m.fail(table, d.MilestoneID, "depends_on_id %d is not a milestone", d.DependsOnID)
		}
		snap.Dependencies = append(snap.Dependencies, store.MilestoneDependency{
			MilestoneID: d.MilestoneID, DependsOnID: d.DependsOnID,
			CreatedAt: m.time(table, d.MilestoneID, "created_at", d.CreatedAt, false),
		})
	}

	tasks := map[int64]bool{}
	for _, t := range src.Tasks {
		const table = "tasks"
		out := domain.Task{
			ID: t.ID, MilestoneID: t.MilestoneID, Title: t.Title, Description: t.Description,
			AcceptanceCriteria: t.AcceptanceCriteria, Position: int(t.Position), FailureCount: int(t.FailureCount),
			BlockedReason: t.BlockedReason, Commit: t.CommitHash,
			CreatedAt: m.time(table, t.ID, "created_at", t.CreatedAt, false),
			UpdatedAt: m.time(table, t.ID, "updated_at", t.UpdatedAt, false),
		}
		status, err := domain.ParseStatus(t.Status)
		if m.check(table, t.ID, err) {
			out.Status = status
			m.check(table, t.ID, out.Validate())
		}
		if !milestones[t.MilestoneID] {
			m.fail(table, t.ID, "milestone %d does not exist", t.MilestoneID)
		}
		if status == domain.StatusInProgress {
			warnings = append(warnings, Warning{Table: table, ID: t.ID, Message: "task is IN_PROGRESS in the source; it stays IN_PROGRESS"})
		}
		tasks[t.ID] = true
		snap.Tasks = append(snap.Tasks, out)
	}

	for _, n := range src.Notes {
		const table = "task_notes"
		out := domain.TaskNote{
			ID: n.ID, TaskID: n.TaskID, Body: n.Body,
			CreatedAt: m.time(table, n.ID, "created_at", n.CreatedAt, false),
		}
		kind, err := domain.ParseNoteKind(n.Kind)
		if m.check(table, n.ID, err) {
			out.Kind = kind
			m.check(table, n.ID, out.Validate())
		}
		if !tasks[n.TaskID] {
			m.fail(table, n.ID, "task %d does not exist", n.TaskID)
		}
		snap.Notes = append(snap.Notes, out)
	}

	documents := map[int64]bool{}
	documentSlugs := map[[2]any]int64{}
	for _, d := range src.Documents {
		const table = "documents"
		out := domain.Document{
			ID: d.ID, ProjectID: opt.ProjectID, InitiativeID: d.InitiativeID, OriginInitiativeID: d.OriginInitiativeID,
			Slug: d.Slug, Title: d.Title, Body: d.Body,
			CreatedAt:  m.time(table, d.ID, "created_at", d.CreatedAt, false),
			UpdatedAt:  m.time(table, d.ID, "updated_at", d.UpdatedAt, false),
			ArchivedAt: m.time(table, d.ID, "archived_at", d.ArchivedAt, true),
		}
		kind, err := domain.ParseDocKind(d.Kind)
		if m.check(table, d.ID, err) {
			out.Kind = kind
			m.check(table, d.ID, out.Validate())
		}
		var scope int64
		if d.InitiativeID != nil {
			scope = *d.InitiativeID
			if !initiatives[scope] {
				m.fail(table, d.ID, "initiative %d does not exist", scope)
			}
		}
		if d.OriginInitiativeID != nil && !initiatives[*d.OriginInitiativeID] {
			m.fail(table, d.ID, "origin initiative %d does not exist", *d.OriginInitiativeID)
		}
		key := [2]any{scope, d.Slug}
		if first, dup := documentSlugs[key]; dup {
			m.fail(table, d.ID, "slug %q is already used by id %d in the same scope", d.Slug, first)
		} else {
			documentSlugs[key] = d.ID
		}
		documents[d.ID] = true
		snap.Documents = append(snap.Documents, out)
	}

	imports := map[int64]bool{}
	for _, im := range src.Imports {
		const table = "imports"
		out := domain.Import{
			ID: im.ID, ProjectID: opt.ProjectID, Path: im.Path, Content: im.Content, ContentHash: im.ContentHash,
			Size: im.Size, LastDoneHash: im.LastDoneHash, Note: im.Note,
			QueuedAt:    m.time(table, im.ID, "queued_at", im.QueuedAt, false),
			ProcessedAt: m.time(table, im.ID, "processed_at", im.ProcessedAt, true),
		}
		status, err := domain.ParseImportStatus(im.Status)
		if m.check(table, im.ID, err) {
			out.Status = status
			m.check(table, im.ID, out.Validate())
		}
		imports[im.ID] = true
		snap.Imports = append(snap.Imports, out)
	}

	for _, l := range src.ImportLinks {
		const table = "import_documents"
		if !imports[l.ImportID] {
			m.fail(table, l.ImportID, "import %d does not exist", l.ImportID)
		}
		if !documents[l.DocumentID] {
			m.fail(table, l.ImportID, "document %d does not exist", l.DocumentID)
		}
		relation := domain.ImportRelation(l.Relation)
		if !slices.Contains(domain.ImportRelations(), relation) {
			m.fail(table, l.ImportID, "relation %q is not an import relation", l.Relation)
		}
		snap.ImportLinks = append(snap.ImportLinks, store.ImportLinkRow{
			ImportID: l.ImportID, DocumentID: l.DocumentID, Relation: relation,
			CreatedAt: m.time(table, l.ImportID, "created_at", l.CreatedAt, false),
		})
	}

	for _, e := range src.Meta {
		snap.Meta[e.Key] = e.Value
	}

	if len(m.violations) > 0 {
		return Mapping{}, errors.New(strings.Join(m.violations[:min(len(m.violations), maxViolations)], "\n"))
	}

	var err error
	for i := range snap.Initiatives {
		if snap.Initiatives[i].StableID, err = stableID(newID); err != nil {
			return Mapping{}, err
		}
	}
	for i := range snap.Milestones {
		if snap.Milestones[i].StableID, err = stableID(newID); err != nil {
			return Mapping{}, err
		}
	}
	for i := range snap.Tasks {
		if snap.Tasks[i].StableID, err = stableID(newID); err != nil {
			return Mapping{}, err
		}
	}
	for i := range snap.Notes {
		if snap.Notes[i].StableID, err = stableID(newID); err != nil {
			return Mapping{}, err
		}
	}
	for i := range snap.Documents {
		if snap.Documents[i].StableID, err = stableID(newID); err != nil {
			return Mapping{}, err
		}
	}
	return Mapping{Snapshot: snap, Warnings: warnings}, nil
}

func stableID(newID func() (string, error)) (string, error) {
	id, err := newID()
	if err != nil {
		return "", err
	}
	if err := domain.ValidStableID(id); err != nil {
		return "", err
	}
	return id, nil
}
