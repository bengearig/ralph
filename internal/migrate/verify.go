package migrate

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

const (
	// maxDifferences is how many differences a report lists.
	maxDifferences = 200
	// maxValueRunes is the longest value a difference shows.
	maxValueRunes = 80
	// placeholderStableID stands in for the stable IDs, which the target makes.
	placeholderStableID = "0192f3a0-7b1e-7c3d-9a4b-000000000000"
)

type field struct{ name, value string }

// rowKey identifies a row; sub tells apart rows that share an ID.
type rowKey struct {
	id  int64
	sub string
}

type rowSet map[rowKey][]field

type table struct {
	name   string
	source rowSet
	target rowSet
}

func instant(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func optionalID(id *int64) string {
	if id == nil {
		return ""
	}
	return strconv.FormatInt(*id, 10)
}

func num[T ~int | ~int64](n T) string { return strconv.FormatInt(int64(n), 10) }

func initiativeRow(i domain.Initiative) []field {
	return []field{
		{"project_id", num(i.ProjectID)}, {"slug", i.Slug}, {"title", i.Title}, {"brief", i.Brief},
		{"created_at", instant(i.CreatedAt)}, {"updated_at", instant(i.UpdatedAt)}, {"archived_at", instant(i.ArchivedAt)},
	}
}

func milestoneRow(m domain.Milestone) []field {
	return []field{
		{"initiative_id", num(m.InitiativeID)}, {"slug", m.Slug}, {"title", m.Title}, {"description", m.Description},
		{"position", num(m.Position)},
		{"branch", m.Git.Branch}, {"base_commit", m.Git.BaseCommit}, {"head_commit", m.Git.HeadCommit},
		{"pr_provider", m.PullRequest.Provider}, {"pr_namespace", m.PullRequest.Namespace},
		{"pr_repository", m.PullRequest.Repository}, {"pr_number", num(m.PullRequest.Number)},
		{"created_at", instant(m.CreatedAt)}, {"updated_at", instant(m.UpdatedAt)},
	}
}

func taskRow(t domain.Task) []field {
	return []field{
		{"milestone_id", num(t.MilestoneID)}, {"title", t.Title}, {"description", t.Description},
		{"acceptance_criteria", t.AcceptanceCriteria}, {"status", string(t.Status)}, {"position", num(t.Position)},
		{"failure_count", num(t.FailureCount)}, {"blocked_reason", t.BlockedReason}, {"commit", t.Commit},
		{"created_at", instant(t.CreatedAt)}, {"updated_at", instant(t.UpdatedAt)},
	}
}

func noteRow(n domain.TaskNote) []field {
	return []field{{"task_id", num(n.TaskID)}, {"kind", string(n.Kind)}, {"body", n.Body}, {"created_at", instant(n.CreatedAt)}}
}

func documentRow(d domain.Document) []field {
	return []field{
		{"project_id", num(d.ProjectID)}, {"initiative_id", optionalID(d.InitiativeID)},
		{"origin_initiative_id", optionalID(d.OriginInitiativeID)}, {"kind", string(d.Kind)},
		{"slug", d.Slug}, {"title", d.Title}, {"body", d.Body},
		{"created_at", instant(d.CreatedAt)}, {"updated_at", instant(d.UpdatedAt)}, {"archived_at", instant(d.ArchivedAt)},
	}
}

func importRow(im domain.Import) []field {
	return []field{
		{"project_id", num(im.ProjectID)}, {"path", im.Path}, {"status", string(im.Status)}, {"content", im.Content},
		{"content_hash", im.ContentHash}, {"size", num(im.Size)}, {"last_done_hash", im.LastDoneHash}, {"note", im.Note},
		{"queued_at", instant(im.QueuedAt)}, {"processed_at", instant(im.ProcessedAt)},
	}
}

func dependencyRows(deps map[int64][]int64) rowSet {
	out := rowSet{}
	for id, on := range deps {
		if len(on) == 0 {
			continue
		}
		sorted := slices.Sorted(slices.Values(on))
		parts := make([]string, len(sorted))
		for i, d := range sorted {
			parts[i] = num(d)
		}
		out[rowKey{id: id}] = []field{{"depends_on", strings.Join(parts, ",")}}
	}
	return out
}

func linkKey(importID, documentID int64, relation domain.ImportRelation) rowKey {
	return rowKey{id: importID, sub: fmt.Sprintf("link to document %d (%s)", documentID, relation)}
}

func statusCounts(counts map[string]int) string {
	statuses := slices.Sorted(maps.Keys(counts))
	parts := make([]string, len(statuses))
	for i, s := range statuses {
		parts[i] = fmt.Sprintf("%s=%d", s, counts[s])
	}
	return strings.Join(parts, " ")
}

// Verify compares the source with the plan the store holds for the project,
// field by field, through the store's own methods. The stable IDs are not
// compared: each must be a valid UUIDv7, unique in the target. Verify returns
// Map's error for a source it refuses.
func Verify(ctx context.Context, st store.Store, src *Source, projectID int64) (Report, error) {
	mapping, err := Map(src, Options{ProjectID: projectID, NewStableID: func() (string, error) { return placeholderStableID, nil }})
	if err != nil {
		return Report{}, err
	}
	snap := mapping.Snapshot

	project, err := st.GetProject(ctx, projectID)
	if err != nil {
		return Report{}, err
	}
	initiatives, err := st.ListInitiatives(ctx, store.InitiativeFilter{ProjectID: projectID})
	if err != nil {
		return Report{}, err
	}
	milestones, err := st.ListMilestones(ctx, store.MilestoneFilter{ProjectID: projectID})
	if err != nil {
		return Report{}, err
	}
	deps, err := st.ListMilestoneDependencies(ctx, projectID, 0)
	if err != nil {
		return Report{}, err
	}
	tasks, err := st.ListTasks(ctx, store.TaskFilter{ProjectID: projectID})
	if err != nil {
		return Report{}, err
	}
	documents, err := st.ListDocuments(ctx, store.DocumentFilter{ProjectID: projectID})
	if err != nil {
		return Report{}, err
	}
	imports, err := st.ListImports(ctx, projectID, nil)
	if err != nil {
		return Report{}, err
	}

	var notes []domain.TaskNote
	for _, t := range tasks {
		ns, err := st.ListTaskNotes(ctx, t.ID)
		if err != nil {
			return Report{}, err
		}
		notes = append(notes, ns...)
	}

	links := rowSet{}
	linkCount := 0
	for _, im := range imports {
		ls, err := st.ListImportLinks(ctx, im.ID)
		if err != nil {
			return Report{}, err
		}
		for _, l := range ls {
			links[linkKey(im.ID, l.DocumentID, l.Relation)] = []field{{"created_at", instant(l.CreatedAt)}}
			linkCount++
		}
	}

	meta := rowSet{}
	targetMeta := 0
	for key := range snap.Meta {
		value, err := st.GetMeta(ctx, key)
		switch {
		case errors.Is(err, store.ErrNotFound):
			continue
		case err != nil:
			return Report{}, err
		}
		targetMeta++
		meta[rowKey{sub: key}] = []field{{key, value}}
	}

	tables := []table{
		{name: "initiatives", source: rowsOf(snap.Initiatives, func(i domain.Initiative) (int64, []field) { return i.ID, initiativeRow(i) }),
			target: rowsOf(initiatives, func(i domain.Initiative) (int64, []field) { return i.ID, initiativeRow(i) })},
		{name: "milestones", source: rowsOf(snap.Milestones, func(m domain.Milestone) (int64, []field) { return m.ID, milestoneRow(m) }),
			target: rowsOf(milestones, func(m domain.Milestone) (int64, []field) { return m.ID, milestoneRow(m) })},
		{name: "milestone_dependencies", source: dependencyRows(sourceDependencies(snap)), target: dependencyRows(deps)},
		{name: "tasks", source: rowsOf(snap.Tasks, func(t domain.Task) (int64, []field) { return t.ID, taskRow(t) }),
			target: rowsOf(tasks, func(t domain.Task) (int64, []field) { return t.ID, taskRow(t) })},
		{name: "task_notes", source: rowsOf(snap.Notes, func(n domain.TaskNote) (int64, []field) { return n.ID, noteRow(n) }),
			target: rowsOf(notes, func(n domain.TaskNote) (int64, []field) { return n.ID, noteRow(n) })},
		{name: "documents", source: rowsOf(snap.Documents, func(d domain.Document) (int64, []field) { return d.ID, documentRow(d) }),
			target: rowsOf(documents, func(d domain.Document) (int64, []field) { return d.ID, documentRow(d) })},
		{name: "imports", source: rowsOf(snap.Imports, func(im domain.Import) (int64, []field) { return im.ID, importRow(im) }),
			target: rowsOf(imports, func(im domain.Import) (int64, []field) { return im.ID, importRow(im) })},
		{name: "import_documents", source: linkRows(snap.ImportLinks), target: links},
		{name: "store_meta", source: metaRows(snap.Meta), target: meta},
	}

	var diffs []Difference
	for _, t := range tables {
		diffs = compareRows(diffs, t)
	}
	diffs = append(diffs, taskCountDifferences(src, tasks)...)
	diffs = append(diffs, stableIDDifferences(initiatives, milestones, tasks, notes, documents)...)

	report := NewReport(src, mapping, project.Name, false)
	report.Tables = []TableCount{
		{Name: "initiatives", Source: len(src.Initiatives), Target: len(initiatives)},
		{Name: "milestones", Source: len(src.Milestones), Target: len(milestones)},
		{Name: "milestone_dependencies", Source: len(src.Dependencies), Target: countDependencies(deps)},
		{Name: "tasks", Source: len(src.Tasks), Target: len(tasks)},
		{Name: "task_notes", Source: len(src.Notes), Target: len(notes)},
		{Name: "documents", Source: len(src.Documents), Target: len(documents)},
		{Name: "imports", Source: len(src.Imports), Target: len(imports)},
		{Name: "import_documents", Source: len(src.ImportLinks), Target: linkCount},
		{Name: "store_meta", Source: len(src.Meta), Target: targetMeta},
	}
	if len(diffs) > 0 {
		report.OK = false
		report.Differences = capDifferences(diffs)
	}
	return report, nil
}

func rowsOf[T any](items []T, row func(T) (int64, []field)) rowSet {
	out := make(rowSet, len(items))
	for _, item := range items {
		id, fields := row(item)
		out[rowKey{id: id}] = fields
	}
	return out
}

func linkRows(links []store.ImportLinkRow) rowSet {
	out := make(rowSet, len(links))
	for _, l := range links {
		out[linkKey(l.ImportID, l.DocumentID, l.Relation)] = []field{{"created_at", instant(l.CreatedAt)}}
	}
	return out
}

func metaRows(meta map[string]string) rowSet {
	out := make(rowSet, len(meta))
	for key, value := range meta {
		out[rowKey{sub: key}] = []field{{key, value}}
	}
	return out
}

func sourceDependencies(snap store.PlanSnapshot) map[int64][]int64 {
	out := map[int64][]int64{}
	for _, d := range snap.Dependencies {
		out[d.MilestoneID] = append(out[d.MilestoneID], d.DependsOnID)
	}
	return out
}

func countDependencies(deps map[int64][]int64) int {
	n := 0
	for _, on := range deps {
		n += len(on)
	}
	return n
}

func compareRows(diffs []Difference, t table) []Difference {
	keys := slices.Collect(maps.Keys(t.source))
	for k := range t.target {
		if _, ok := t.source[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, func(a, b rowKey) int {
		if a.id != b.id {
			return int(a.id - b.id)
		}
		return strings.Compare(a.sub, b.sub)
	})
	for _, k := range keys {
		want, inSource := t.source[k]
		got, inTarget := t.target[k]
		row := "row"
		if k.sub != "" {
			row = k.sub
		}
		switch {
		case !inTarget:
			diffs = append(diffs, Difference{Table: t.name, ID: k.id, Field: row, Source: "present", Target: "missing"})
		case !inSource:
			diffs = append(diffs, Difference{Table: t.name, ID: k.id, Field: row, Source: "missing", Target: "present"})
		default:
			for i, f := range want {
				if got[i].value != f.value {
					diffs = append(diffs, Difference{Table: t.name, ID: k.id, Field: f.name, Source: f.value, Target: got[i].value})
				}
			}
		}
	}
	return diffs
}

func taskCountDifferences(src *Source, tasks []domain.Task) []Difference {
	from := map[int64]map[string]int{}
	for _, t := range src.Tasks {
		if from[t.MilestoneID] == nil {
			from[t.MilestoneID] = map[string]int{}
		}
		from[t.MilestoneID][t.Status]++
	}
	to := map[int64]map[string]int{}
	for _, t := range tasks {
		if to[t.MilestoneID] == nil {
			to[t.MilestoneID] = map[string]int{}
		}
		to[t.MilestoneID][string(t.Status)]++
	}
	ids := map[int64]bool{}
	for id := range from {
		ids[id] = true
	}
	for id := range to {
		ids[id] = true
	}
	var diffs []Difference
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		a, b := statusCounts(from[id]), statusCounts(to[id])
		if a != b {
			diffs = append(diffs, Difference{Table: "milestones", ID: id, Field: "task_counts", Source: a, Target: b})
		}
	}
	return diffs
}

func stableIDDifferences(initiatives []domain.Initiative, milestones []domain.Milestone, tasks []domain.Task, notes []domain.TaskNote, documents []domain.Document) []Difference {
	const want = "a valid, unique UUIDv7"
	var diffs []Difference
	seen := map[string]bool{}
	check := func(table string, id int64, stable string) {
		reason := ""
		if err := domain.ValidStableID(stable); err != nil {
			reason = "not valid"
		} else if seen[stable] {
			reason = "duplicate"
		}
		seen[stable] = true
		if reason != "" {
			diffs = append(diffs, Difference{Table: table, ID: id, Field: "stable_id", Source: want, Target: fmt.Sprintf("%s (%s)", stable, reason)})
		}
	}
	for _, r := range initiatives {
		check("initiatives", r.ID, r.StableID)
	}
	for _, r := range milestones {
		check("milestones", r.ID, r.StableID)
	}
	for _, r := range tasks {
		check("tasks", r.ID, r.StableID)
	}
	for _, r := range notes {
		check("task_notes", r.ID, r.StableID)
	}
	for _, r := range documents {
		check("documents", r.ID, r.StableID)
	}
	return diffs
}

func shorten(s string) string {
	r := []rune(s)
	if len(r) <= maxValueRunes {
		return s
	}
	return string(r[:maxValueRunes-1]) + "…"
}

func capDifferences(diffs []Difference) []Difference {
	more := 0
	if len(diffs) > maxDifferences {
		more = len(diffs) - maxDifferences
		diffs = diffs[:maxDifferences]
	}
	out := make([]Difference, 0, len(diffs)+1)
	for _, d := range diffs {
		d.Source, d.Target = shorten(d.Source), shorten(d.Target)
		out = append(out, d)
	}
	if more > 0 {
		out = append(out, Difference{Table: "differences", Field: "more", Target: fmt.Sprintf("%d more differences not shown", more)})
	}
	return out
}
