package storetest

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// RestoreTarget is a new, empty store that implements store.Restorer, with what
// the restore cases need to look inside it.
type RestoreTarget struct {
	Store store.Store
	// Rows counts the rows of every table of the store.
	Rows func(t *testing.T) map[string]int64
	// Counters returns the last ID each table that RestorePlan fills has issued.
	Counters func(t *testing.T) map[string]int64
	// IDs returns the table's IDs in ascending order.
	IDs func(t *testing.T, table string) []int64
	// DeleteImports removes every import, which the port cannot.
	DeleteImports func(t *testing.T)
	// CountersRollBack says that a rolled back restore leaves the counters as
	// they were.
	CountersRollBack bool
}

type restoreFactory func(t *testing.T) RestoreTarget

type restorable interface {
	store.Store
	store.Restorer
}

type restoreWorld struct {
	restorable
	target    RestoreTarget
	projectID int64
}

var restoreCases = []struct {
	name string
	run  func(t *testing.T, f restoreFactory)
}{
	{"round-trip", restoreRoundTrip},
	{"replaces-meta", restoreReplacesMeta},
	{"sequences", restoreSequences},
	{"keeps-higher-counters", restoreKeepsHigherCounters},
	{"requires-empty-project", restoreRequiresEmptyProject},
	{"atomic", restoreAtomic},
	{"conflicts", restoreConflicts},
	{"in-transaction", restoreInTransaction},
	{"sources-and-cards", restoreSourcesAndCards},
	{"card-without-entity-is-an-error", restoreCardWithoutEntityIsAnError},
	{"source-without-initiative-is-an-error", restoreSourceWithoutInitiativeIsAnError},
	{"refuses-project-with-cards", restoreRefusesProjectWithCards},
	{"writes-no-event-or-chunk", restoreWritesNoEventOrChunk},
	{"keeps-milestone-repository", restoreKeepsMilestoneRepository},
	{"removes-leftover-cards", restoreRemovesLeftoverCards},
	{"keeps-other-projects-cards", restoreKeepsOtherProjectsCards},
	{"failure-keeps-leftover-cards", restoreFailureKeepsLeftoverCards},
	{"refuses-unbound-repository", restoreRefusesUnboundRepository},
	{"list-orphan-cards", restoreListOrphanCards},
	{"refuses-a-taken-id", restoreRefusesATakenID},
	{"keeps-other-projects-leftover-cards", restoreKeepsOtherProjectsLeftoverCards},
	{"keeps-shared-meta", restoreKeepsSharedMeta},
	{"database-round-trip", restoreDatabaseRoundTrip},
	{"database-continues-ids", restoreDatabaseContinuesIDs},
	{"database-leaves-tables-empty", restoreDatabaseLeavesTablesEmpty},
	{"database-replaces-meta", restoreDatabaseReplacesMeta},
	{"database-requires-empty-store", restoreDatabaseRequiresEmptyStore},
	{"database-atomic", restoreDatabaseAtomic},
}

// RunRestore checks store.Restorer against new targets from f.
func RunRestore(t *testing.T, f func(t *testing.T) RestoreTarget) {
	t.Helper()
	for _, c := range restoreCases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			c.run(t, f)
		})
	}
}

func newRestoreWorld(t *testing.T, f restoreFactory) (restoreWorld, domain.Project) {
	t.Helper()
	target := f(t)
	st, ok := target.Store.(restorable)
	if !ok {
		t.Fatalf("%T is not a store.Restorer", target.Store)
	}
	p := domain.Project{Slug: "restore", Name: "Restore"}
	if err := st.CreateProject(t.Context(), &p); err != nil {
		t.Fatal(err)
	}
	return restoreWorld{st, target, p.ID}, p
}

const counterPrefix = "counter:"

func isCounter(key string, _ int64) bool { return strings.HasPrefix(key, counterPrefix) }

// state is the row counts and the ID counters.
func (w restoreWorld) state(t *testing.T) map[string]int64 {
	t.Helper()
	state := w.target.Rows(t)
	for table, last := range w.target.Counters(t) {
		state[counterPrefix+table] = last
	}
	return state
}

func assertUnchanged(t *testing.T, s restoreWorld, before map[string]int64) {
	t.Helper()
	if after := s.state(t); !maps.Equal(before, after) {
		t.Fatalf("store changed:\nbefore %v\nafter  %v", before, after)
	}
}

func stable(t *testing.T) string {
	t.Helper()
	id, err := domain.NewStableID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// Snapshot builds a snapshot with gaps in every ID range, nanosecond times and a
// row of each shape, for restoring into the project.
func Snapshot(t *testing.T, projectID int64) store.PlanSnapshot {
	t.Helper()
	at := func(n int) time.Time { return time.Date(2025, 3, 4, 5, 6, 7, 123456789+n, time.UTC) }
	archived := at(900)
	return store.PlanSnapshot{
		ProjectID: projectID,
		Initiatives: []domain.Initiative{
			{ID: 3, StableID: stable(t), ProjectID: projectID, Slug: "first", Title: "First", Brief: "Brief one",
				Git:       domain.InitiativeGit{Branch: "ralph/initiative/first", BaseCommit: strings.Repeat("d", 40)},
				CreatedAt: at(1), UpdatedAt: at(2)},
			{ID: 7, StableID: stable(t), ProjectID: projectID, Slug: "second", Title: "Second", Brief: "Brief two", Implicit: true, CreatedAt: at(3), UpdatedAt: at(4), ArchivedAt: archived},
		},
		Milestones: []domain.Milestone{
			{ID: 5, StableID: stable(t), InitiativeID: 3, Slug: "m-a", Title: "A", Description: "desc a", Position: 1,
				Git:         domain.MilestoneGit{Branch: "ralph/a", BaseCommit: strings.Repeat("a", 40), HeadCommit: strings.Repeat("b", 40)},
				PullRequest: domain.PullRequestRecord{Provider: "github", Namespace: "acme", Repository: "ralph", Number: 12},
				CreatedAt:   at(5), UpdatedAt: at(6)},
			{ID: 9, StableID: stable(t), InitiativeID: 3, Slug: "m-b", Title: "B", Position: 2, CreatedAt: at(7), UpdatedAt: at(8)},
			{ID: 12, StableID: stable(t), InitiativeID: 7, Slug: "m-a", Title: "C", Position: 1, CreatedAt: at(9), UpdatedAt: at(10)},
		},
		Dependencies: []store.MilestoneDependency{
			{MilestoneID: 9, DependsOnID: 5, CreatedAt: at(11)},
			{MilestoneID: 12, DependsOnID: 5, CreatedAt: at(12)},
		},
		Tasks: []domain.Task{
			{ID: 10, StableID: stable(t), MilestoneID: 5, Title: "T1", Description: "d", AcceptanceCriteria: "ac", Status: domain.StatusDone,
				Position: 1, FailureCount: 2, Commit: strings.Repeat("c", 40), CreatedAt: at(13), UpdatedAt: at(14)},
			{ID: 20, StableID: stable(t), MilestoneID: 5, Title: "T2", Status: domain.StatusBlocked, Position: 2, BlockedReason: "waiting", CreatedAt: at(15), UpdatedAt: at(16)},
			{ID: 30, StableID: stable(t), MilestoneID: 12, Title: "T3", Status: domain.StatusInProgress, Position: 1, CreatedAt: at(17), UpdatedAt: at(18)},
		},
		Notes: []domain.TaskNote{
			{ID: 4, StableID: stable(t), TaskID: 10, Kind: domain.NoteGeneral, Body: "general", CreatedAt: at(19)},
			{ID: 8, StableID: stable(t), TaskID: 10, Kind: domain.NoteKickback, Body: "kickback", CreatedAt: at(20)},
			{ID: 15, StableID: stable(t), TaskID: 20, Kind: domain.NoteIteration, Body: "iteration", CreatedAt: at(21)},
		},
		Documents: []domain.Document{
			{ID: 2, StableID: stable(t), ProjectID: projectID, OriginInitiativeID: ptr(3), Kind: domain.DocDecision, Slug: "wide", Title: "Wide", Body: "uniqueterm body", CreatedAt: at(22), UpdatedAt: at(23)},
			{ID: 6, StableID: stable(t), ProjectID: projectID, InitiativeID: ptr(7), Kind: domain.DocDesign, Slug: "wide", Title: "Scoped", CreatedAt: at(24), UpdatedAt: at(25), ArchivedAt: archived},
			{ID: 11, StableID: stable(t), ProjectID: projectID, InitiativeID: ptr(3), Kind: domain.DocReference, Slug: "ref", Title: "Ref", CreatedAt: at(26), UpdatedAt: at(27)},
		},
		Imports: []domain.Import{
			{ID: 3, ProjectID: projectID, Path: "a.md", Status: domain.ImportDone, Content: "x", ContentHash: "h1", Size: 1, LastDoneHash: "h1", Note: "n", QueuedAt: at(28), ProcessedAt: at(29)},
			{ID: 9, ProjectID: projectID, Path: "b.md", Status: domain.ImportPending, Content: "yy", ContentHash: "h2", Size: 2, QueuedAt: at(30)},
		},
		ImportLinks: []store.ImportLinkRow{
			{ImportID: 3, DocumentID: 2, Relation: domain.ImportCreated, CreatedAt: at(31)},
			{ImportID: 3, DocumentID: 11, Relation: domain.ImportDecision, CreatedAt: at(32)},
		},
		Meta:      map[string]string{"alpha": "1", "beta": "two"},
		Sequences: map[string]int64{"initiatives": 8, "milestones": 12, "tasks": 30, "task_notes": 15, "documents": 11, "imports": 9},
	}
}

func restoreRoundTrip(t *testing.T, f restoreFactory) {
	s, p := newRestoreWorld(t, f)
	ctx := t.Context()
	snap := Snapshot(t, p.ID)
	if err := s.RestorePlan(ctx, snap); err != nil {
		t.Fatal(err)
	}

	check := func(name string, got, want any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, want)
		}
	}

	inits, err := s.ListInitiatives(ctx, store.InitiativeFilter{ProjectID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	check("initiatives", inits, snap.Initiatives)
	for _, want := range snap.Initiatives {
		got, err := s.GetInitiative(ctx, want.ID)
		if err != nil {
			t.Fatal(err)
		}
		check(fmt.Sprintf("initiative %d", want.ID), got, want)
	}

	ms, err := s.ListMilestones(ctx, store.MilestoneFilter{ProjectID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(ms, func(a, b domain.Milestone) int { return int(a.ID - b.ID) })
	check("milestones", ms, snap.Milestones)

	deps, err := s.ListMilestoneDependencies(ctx, p.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	check("dependencies", deps, map[int64][]int64{9: {5}, 12: {5}})

	tasks, err := s.ListTasks(ctx, store.TaskFilter{ProjectID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(tasks, func(a, b domain.Task) int { return int(a.ID - b.ID) })
	check("tasks", tasks, snap.Tasks)

	var notes []domain.TaskNote
	for _, task := range snap.Tasks {
		got, err := s.ListTaskNotes(ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		notes = append(notes, got...)
	}
	slices.SortFunc(notes, func(a, b domain.TaskNote) int { return int(a.ID - b.ID) })
	check("notes", notes, snap.Notes)

	docs, err := s.ListDocuments(ctx, store.DocumentFilter{ProjectID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	check("documents", docs, snap.Documents)

	imports, err := s.ListImports(ctx, p.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	check("imports", imports, snap.Imports)
	var links []store.ImportLinkRow
	for _, im := range snap.Imports {
		got, err := s.ListImportLinks(ctx, im.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range got {
			links = append(links, store.ImportLinkRow{ImportID: im.ID, DocumentID: l.DocumentID, Relation: l.Relation, CreatedAt: l.CreatedAt})
		}
	}
	slices.SortFunc(links, func(a, b store.ImportLinkRow) int { return int(a.DocumentID - b.DocumentID) })
	check("import links", links, snap.ImportLinks)

	for k, want := range snap.Meta {
		got, err := s.GetMeta(ctx, k)
		if err != nil || got != want {
			t.Errorf("meta %q = %q, %v; want %q", k, got, err, want)
		}
	}
}

func restoreReplacesMeta(t *testing.T, f restoreFactory) {
	s, p := newRestoreWorld(t, f)
	if _, err := s.SetMetaIfAbsent(t.Context(), "alpha", "old"); err != nil {
		t.Fatal(err)
	}
	if err := s.RestorePlan(t.Context(), Snapshot(t, p.ID)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetMeta(t.Context(), "alpha"); err != nil || got != "1" {
		t.Fatalf("alpha = %q, %v; want 1", got, err)
	}
}

// createOneOfEach creates a row in each restored table and returns their IDs.
func createOneOfEach(t *testing.T, s restoreWorld, p domain.Project, name string) map[string]int64 {
	t.Helper()
	ctx := t.Context()
	in := domain.Initiative{ProjectID: p.ID, Slug: name, Title: "New"}
	if err := s.CreateInitiative(ctx, &in); err != nil {
		t.Fatal(err)
	}
	m := domain.Milestone{InitiativeID: in.ID, Slug: name, Title: "New", Position: 1}
	if err := s.CreateMilestone(ctx, &m); err != nil {
		t.Fatal(err)
	}
	task := domain.Task{MilestoneID: m.ID, Title: "New", Status: domain.StatusTodo, Position: 1}
	if err := s.CreateTask(ctx, &task); err != nil {
		t.Fatal(err)
	}
	n := domain.TaskNote{TaskID: task.ID, Kind: domain.NoteGeneral, Body: "new"}
	if err := s.AddTaskNote(ctx, &n); err != nil {
		t.Fatal(err)
	}
	d := domain.Document{ProjectID: p.ID, Kind: domain.DocNote, Slug: name, Title: "New"}
	if err := s.CreateDocument(ctx, &d); err != nil {
		t.Fatal(err)
	}
	im := domain.Import{ProjectID: p.ID, Path: name + ".md", Status: domain.ImportPending, Content: "c", ContentHash: "h", Size: 1}
	if err := s.CreateImport(ctx, &im); err != nil {
		t.Fatal(err)
	}
	return map[string]int64{"initiatives": in.ID, "milestones": m.ID, "tasks": task.ID, "task_notes": n.ID, "documents": d.ID, "imports": im.ID}
}

func restoreSequences(t *testing.T, f restoreFactory) {
	for _, tc := range []struct {
		name string
		seq  func(largest int64) int64
	}{
		{"counter above the largest ID", func(largest int64) int64 { return largest + 100 }},
		{"counter below the largest ID", func(int64) int64 { return 1 }},
		{"counter missing", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, p := newRestoreWorld(t, f)
			snap := Snapshot(t, p.ID)
			largest := map[string]int64{"initiatives": 7, "milestones": 12, "tasks": 30, "task_notes": 15, "documents": 11, "imports": 9}
			snap.Sequences = map[string]int64{}
			if tc.seq != nil {
				for table, l := range largest {
					snap.Sequences[table] = tc.seq(l)
				}
			}
			if err := s.RestorePlan(t.Context(), snap); err != nil {
				t.Fatal(err)
			}
			for table, id := range createOneOfEach(t, s, p, "new") {
				want := max(largest[table], snap.Sequences[table])
				if id != want+1 {
					t.Errorf("%s: next ID %d, want %d", table, id, want+1)
				}
			}
		})
	}
}

func restoreKeepsHigherCounters(t *testing.T, f restoreFactory) {
	s, p := newRestoreWorld(t, f)
	ctx := t.Context()
	snap := Snapshot(t, p.ID)

	passed := func(ids map[string]int64) bool {
		for table, seq := range snap.Sequences {
			if ids[table] <= seq {
				return false
			}
		}
		return true
	}
	var created []map[string]int64
	issued := map[string]int64{}
	for !passed(issued) {
		issued = createOneOfEach(t, s, p, fmt.Sprintf("old-%d", len(created)))
		created = append(created, issued)
	}
	for _, ids := range created {
		for _, err := range []error{
			s.DeleteTaskNote(ctx, ids["task_notes"]),
			s.DeleteTask(ctx, ids["tasks"]),
			s.DeleteMilestone(ctx, ids["milestones"]),
			s.DeleteDocument(ctx, ids["documents"]),
			s.DeleteInitiative(ctx, ids["initiatives"]),
		} {
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	s.target.DeleteImports(t)

	if err := s.RestorePlan(ctx, snap); err != nil {
		t.Fatal(err)
	}

	want := map[string][]int64{}
	for _, i := range snap.Initiatives {
		want["initiatives"] = append(want["initiatives"], i.ID)
	}
	for _, m := range snap.Milestones {
		want["milestones"] = append(want["milestones"], m.ID)
	}
	for _, task := range snap.Tasks {
		want["tasks"] = append(want["tasks"], task.ID)
	}
	for _, n := range snap.Notes {
		want["task_notes"] = append(want["task_notes"], n.ID)
	}
	for _, d := range snap.Documents {
		want["documents"] = append(want["documents"], d.ID)
	}
	for _, im := range snap.Imports {
		want["imports"] = append(want["imports"], im.ID)
	}
	for table, ids := range want {
		if got := s.target.IDs(t, table); !slices.Equal(got, ids) {
			t.Errorf("%s: restored IDs %v, want %v", table, got, ids)
		}
	}

	for table, id := range createOneOfEach(t, s, p, "new") {
		if id != issued[table]+1 {
			t.Errorf("%s: next ID %d, want %d", table, id, issued[table]+1)
		}
	}
}

func restoreRequiresEmptyProject(t *testing.T, f restoreFactory) {
	seeds := map[string]func(t *testing.T, s restoreWorld, p domain.Project){
		"initiative": func(t *testing.T, s restoreWorld, p domain.Project) {
			if err := s.CreateInitiative(t.Context(), &domain.Initiative{ProjectID: p.ID, Slug: "x", Title: "X"}); err != nil {
				t.Fatal(err)
			}
		},
		"document": func(t *testing.T, s restoreWorld, p domain.Project) {
			if err := s.CreateDocument(t.Context(), &domain.Document{ProjectID: p.ID, Kind: domain.DocNote, Slug: "x", Title: "X"}); err != nil {
				t.Fatal(err)
			}
		},
		"import": func(t *testing.T, s restoreWorld, p domain.Project) {
			im := domain.Import{ProjectID: p.ID, Path: "x.md", Status: domain.ImportPending, Content: "c", ContentHash: "h", Size: 1}
			if err := s.CreateImport(t.Context(), &im); err != nil {
				t.Fatal(err)
			}
		},
	}
	for noun, seed := range seeds {
		t.Run(noun, func(t *testing.T) {
			t.Parallel()
			s, p := newRestoreWorld(t, f)
			seed(t, s, p)
			before := s.state(t)
			err := s.RestorePlan(t.Context(), Snapshot(t, p.ID))
			if !errors.Is(err, store.ErrConflict) {
				t.Fatalf("error %v does not wrap ErrConflict", err)
			}
			if want := "target project already holds 1 " + noun; !strings.Contains(err.Error(), want) {
				t.Errorf("error %q does not contain %q", err, want)
			}
			assertUnchanged(t, s, before)
		})
	}

	t.Run("several kinds", func(t *testing.T) {
		t.Parallel()
		s, p := newRestoreWorld(t, f)
		for _, seed := range seeds {
			seed(t, s, p)
		}
		err := s.RestorePlan(t.Context(), Snapshot(t, p.ID))
		if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "1 initiative, 1 document, 1 import") {
			t.Fatalf("error %v", err)
		}
	})

	t.Run("missing project", func(t *testing.T) {
		t.Parallel()
		s, p := newRestoreWorld(t, f)
		before := s.state(t)
		err := s.RestorePlan(t.Context(), Snapshot(t, p.ID+100))
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("error %v does not wrap ErrNotFound", err)
		}
		assertUnchanged(t, s, before)
	})
}

func restoreAtomic(t *testing.T, f restoreFactory) {
	s, p := newRestoreWorld(t, f)
	before := s.state(t)
	snap := Snapshot(t, p.ID)
	snap.ImportLinks = append(snap.ImportLinks, store.ImportLinkRow{ImportID: 9, DocumentID: 999, Relation: domain.ImportUpdated, CreatedAt: snap.Imports[0].QueuedAt})
	if err := s.RestorePlan(t.Context(), snap); err == nil {
		t.Fatal("RestorePlan succeeded with a link to a missing document")
	}
	assertUnchanged(t, s, before)
}

func restoreConflicts(t *testing.T, f restoreFactory) {
	cases := map[string]func(snap *store.PlanSnapshot){
		"duplicate stable ID": func(snap *store.PlanSnapshot) {
			snap.Tasks[1].StableID = snap.Tasks[0].StableID
		},
		"duplicate initiative slug": func(snap *store.PlanSnapshot) {
			snap.Initiatives[1].Slug = snap.Initiatives[0].Slug
		},
		"duplicate milestone slug": func(snap *store.PlanSnapshot) {
			snap.Milestones[2].InitiativeID = 3
		},
		"duplicate document slug": func(snap *store.PlanSnapshot) {
			snap.Documents[1].InitiativeID = nil
		},
		"duplicate ID": func(snap *store.PlanSnapshot) {
			snap.Notes[1].ID = snap.Notes[0].ID
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, p := newRestoreWorld(t, f)
			before := s.state(t)
			snap := Snapshot(t, p.ID)
			mutate(&snap)
			err := s.RestorePlan(t.Context(), snap)
			if !errors.Is(err, store.ErrConflict) {
				t.Fatalf("error %v does not wrap ErrConflict", err)
			}
			assertUnchanged(t, s, before)
		})
	}
}

func restoreInTransaction(t *testing.T, f restoreFactory) {
	restorer := func(st store.Store) store.Restorer {
		r, ok := st.(store.Restorer)
		if !ok {
			t.Fatal("a store bound to a transaction is not a Restorer")
		}
		return r
	}

	t.Run("error rolls back", func(t *testing.T) {
		t.Parallel()
		s, p := newRestoreWorld(t, f)
		before := s.state(t)
		boom := errors.New("boom")
		err := s.InTx(t.Context(), func(tx store.Store) error {
			if err := restorer(tx).RestorePlan(t.Context(), Snapshot(t, p.ID)); err != nil {
				return err
			}
			if _, err := tx.GetInitiative(t.Context(), 3); err != nil {
				return err
			}
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("error %v, want boom", err)
		}
		after := s.state(t)
		if !s.target.CountersRollBack {
			maps.DeleteFunc(before, isCounter)
			maps.DeleteFunc(after, isCounter)
		}
		if !maps.Equal(before, after) {
			t.Fatalf("store changed:\nbefore %v\nafter  %v", before, after)
		}
	})

	t.Run("nil commits", func(t *testing.T) {
		t.Parallel()
		s, p := newRestoreWorld(t, f)
		err := s.InTx(t.Context(), func(tx store.Store) error {
			return restorer(tx).RestorePlan(t.Context(), Snapshot(t, p.ID))
		})
		if err != nil {
			t.Fatal(err)
		}
		if got, err := s.GetInitiative(t.Context(), 3); err != nil || got.Slug != "first" {
			t.Fatalf("initiative 3 = %+v, %v", got, err)
		}
	})
}

// linkedSnapshot is Snapshot with source links and cards. The cards carry
// delivery state that a restore must drop.
func linkedSnapshot(t *testing.T, projectID int64) store.PlanSnapshot {
	t.Helper()
	at := func(n int) time.Time { return time.Date(2025, 4, 5, 6, 7, 8, 987654321+n, time.UTC) }
	snap := Snapshot(t, projectID)
	snap.Sources = []domain.InitiativeSource{
		{InitiativeID: 3, Provider: "github", Namespace: "acme", Repository: "ralph", IssueNumber: 42, URL: "https://example.test/issues/42",
			SnapshotHash: "hash", Revision: "rev", CheckedAt: at(1), DriftFlaggedAt: at(2), CreatedAt: at(3), UpdatedAt: at(4)},
		{InitiativeID: 7, Provider: "github", Namespace: "acme", Repository: "ralph", IssueNumber: 43, CreatedAt: at(5), UpdatedAt: at(6)},
	}
	delivered := func(r taskmanager.Record) taskmanager.Record {
		r.ContentHash, r.LastError, r.AttemptedAt, r.SyncedAt = "content", "boom", at(7), at(8)
		return r
	}
	snap.Cards = []taskmanager.Record{
		delivered(taskmanager.Record{Kind: domain.KindInitiative, EntityID: 3, Provider: "jira", Key: "RAL-1", URL: "https://example.test/RAL-1"}),
		delivered(taskmanager.Record{Kind: domain.KindMilestone, EntityID: 5, Provider: "jira", Key: "RAL-2", URL: "https://example.test/RAL-2", ParentKey: "RAL-1"}),
		delivered(taskmanager.Record{Kind: domain.KindTask, EntityID: 10, Provider: "jira", Key: "RAL-3", ParentKey: "RAL-2"}),
	}
	return snap
}

func restoreSourcesAndCards(t *testing.T, f restoreFactory) {
	s, p := newRestoreWorld(t, f)
	ctx := t.Context()
	snap := linkedSnapshot(t, p.ID)
	if err := s.RestorePlan(ctx, snap); err != nil {
		t.Fatal(err)
	}

	sources, err := s.ListInitiativeSources(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sources, snap.Sources) {
		t.Errorf("sources:\n got %+v\nwant %+v", sources, snap.Sources)
	}

	cards, err := s.ListProjectCards(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := slices.Clone(snap.Cards)
	for i := range want {
		want[i].ContentHash, want[i].LastError, want[i].AttemptedAt, want[i].SyncedAt = "", "", time.Time{}, time.Time{}
	}
	if !reflect.DeepEqual(cards, want) {
		t.Errorf("cards:\n got %+v\nwant %+v", cards, want)
	}
}

func restoreCardWithoutEntityIsAnError(t *testing.T, f restoreFactory) {
	for name, card := range map[string]taskmanager.Record{
		"missing task":                 {Kind: domain.KindTask, EntityID: 999},
		"ID of another kind":           {Kind: domain.KindMilestone, EntityID: 10},
		"kind the snapshot cannot own": {Kind: domain.KindDocument, EntityID: 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, p := newRestoreWorld(t, f)
			before := s.state(t)
			snap := linkedSnapshot(t, p.ID)
			card.Provider, card.Key = "jira", "RAL-9"
			snap.Cards = append(snap.Cards, card)
			err := s.RestorePlan(t.Context(), snap)
			if !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("error %v does not wrap ErrNotFound", err)
			}
			if want := fmt.Sprintf(`jira card "RAL-9": %s %d is not in the snapshot`, card.Kind, card.EntityID); !strings.Contains(err.Error(), want) {
				t.Errorf("error %q does not contain %q", err, want)
			}
			assertUnchanged(t, s, before)
		})
	}
}

func restoreSourceWithoutInitiativeIsAnError(t *testing.T, f restoreFactory) {
	refuses := func(t *testing.T, s restoreWorld, p domain.Project, initiativeID int64) {
		t.Helper()
		before := s.state(t)
		snap := linkedSnapshot(t, p.ID)
		snap.Sources[1].InitiativeID = initiativeID
		err := s.RestorePlan(t.Context(), snap)
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("error %v does not wrap ErrNotFound", err)
		}
		if want := fmt.Sprintf("source acme/ralph#43: initiative %d is not in the snapshot", initiativeID); !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
		assertUnchanged(t, s, before)
	}

	t.Run("no such initiative", func(t *testing.T) {
		t.Parallel()
		s, p := newRestoreWorld(t, f)
		refuses(t, s, p, 999)
	})

	t.Run("another project's initiative", func(t *testing.T) {
		t.Parallel()
		s, p := newRestoreWorld(t, f)
		other := domain.Project{Slug: "other", Name: "Other"}
		if err := s.CreateProject(t.Context(), &other); err != nil {
			t.Fatal(err)
		}
		in := domain.Initiative{ProjectID: other.ID, Slug: "x", Title: "X"}
		if err := s.CreateInitiative(t.Context(), &in); err != nil {
			t.Fatal(err)
		}
		refuses(t, s, p, in.ID)
	})
}

func restoreRefusesProjectWithCards(t *testing.T, f restoreFactory) {
	for _, tc := range []struct {
		name         string
		source, card bool
		want         string
	}{
		{name: "card", card: true, want: "already holds 1 initiative, 1 card record:"},
		{name: "source", source: true, want: "already holds 1 initiative, 1 source link:"},
		{name: "both", source: true, card: true, want: "already holds 1 initiative, 1 source link, 1 card record:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, p := newRestoreWorld(t, f)
			ctx := t.Context()
			in := domain.Initiative{ProjectID: p.ID, Slug: "x", Title: "X"}
			if err := s.CreateInitiative(ctx, &in); err != nil {
				t.Fatal(err)
			}
			if tc.source {
				src := domain.InitiativeSource{InitiativeID: in.ID, Provider: "github", Namespace: "acme", Repository: "ralph", IssueNumber: 1}
				if err := s.CreateInitiativeSource(ctx, &src); err != nil {
					t.Fatal(err)
				}
			}
			if tc.card {
				if err := s.SaveCard(ctx, taskmanager.Record{Kind: domain.KindInitiative, EntityID: in.ID, Provider: "jira", Key: "RAL-1"}); err != nil {
					t.Fatal(err)
				}
			}
			before := s.state(t)
			err := s.RestorePlan(ctx, linkedSnapshot(t, p.ID))
			if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want ErrConflict containing %q", err, tc.want)
			}
			assertUnchanged(t, s, before)
		})
	}
}

func restoreWritesNoEventOrChunk(t *testing.T, f restoreFactory) {
	s, p := newRestoreWorld(t, f)
	before := s.state(t)
	if err := s.RestorePlan(t.Context(), linkedSnapshot(t, p.ID)); err != nil {
		t.Fatal(err)
	}
	after := s.state(t)
	for _, table := range []string{"events", "event_deliveries", "chunks", "index_inbox", "plan_sync_base"} {
		if _, ok := after[table]; !ok {
			t.Fatalf("no table %s among %v", table, after)
		}
		if after[table] != before[table] {
			t.Errorf("table %s went from %d to %d rows", table, before[table], after[table])
		}
	}
}

func restoreKeepsMilestoneRepository(t *testing.T, f restoreFactory) {
	s, p := newRestoreWorld(t, f)
	repo := domain.Repository{ProjectID: p.ID, Name: "docs", BaseBranch: "main"}
	if err := s.CreateRepository(t.Context(), &repo); err != nil {
		t.Fatal(err)
	}
	snap := Snapshot(t, p.ID)
	snap.Milestones[0].RepositoryID = ptr(repo.ID)
	if err := s.RestorePlan(t.Context(), snap); err != nil {
		t.Fatal(err)
	}
	for _, want := range snap.Milestones {
		got, err := s.GetMilestone(t.Context(), want.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got.RepositoryID, want.RepositoryID) {
			t.Errorf("milestone %d repository = %v, want %v", want.ID, got.RepositoryID, want.RepositoryID)
		}
	}
}

func saveCards(t *testing.T, s restoreWorld, cards ...taskmanager.Record) {
	t.Helper()
	for _, c := range cards {
		if err := s.SaveCard(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}
}

func orphans(t *testing.T, s restoreWorld) []taskmanager.Record {
	t.Helper()
	got, err := s.ListOrphanCards(t.Context(), s.projectID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// otherPlan gives a second project an initiative, a milestone and a task, each
// with a card record, and returns the records in listing order.
func otherPlan(t *testing.T, s restoreWorld) (domain.Project, []taskmanager.Record) {
	t.Helper()
	ctx := t.Context()
	p := domain.Project{Slug: "other", Name: "Other"}
	if err := s.CreateProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	in := domain.Initiative{ProjectID: p.ID, Slug: "x", Title: "X"}
	if err := s.CreateInitiative(ctx, &in); err != nil {
		t.Fatal(err)
	}
	m := domain.Milestone{InitiativeID: in.ID, Slug: "x", Title: "X", Position: 1}
	if err := s.CreateMilestone(ctx, &m); err != nil {
		t.Fatal(err)
	}
	task := domain.Task{MilestoneID: m.ID, Title: "X", Status: domain.StatusTodo, Position: 1}
	if err := s.CreateTask(ctx, &task); err != nil {
		t.Fatal(err)
	}
	cards := []taskmanager.Record{
		{Kind: domain.KindInitiative, EntityID: in.ID, Provider: "jira", Key: "OTH-1"},
		{Kind: domain.KindMilestone, EntityID: m.ID, Provider: "jira", Key: "OTH-2"},
		{Kind: domain.KindTask, EntityID: task.ID, Provider: "jira", Key: "OTH-3"},
	}
	saveCards(t, s, cards...)
	return p, cards
}

func restoreRemovesLeftoverCards(t *testing.T, f restoreFactory) {
	s, p := newRestoreWorld(t, f)
	saveCards(t, s,
		taskmanager.Record{Kind: domain.KindInitiative, EntityID: 100, Provider: "jira", Key: "OLD-1"},
		taskmanager.Record{Kind: domain.KindMilestone, EntityID: 100, Provider: "linear", Key: "OLD-2"},
		taskmanager.Record{Kind: domain.KindTask, EntityID: 100, Provider: "jira", Key: "OLD-3"},
		taskmanager.Record{Kind: domain.KindTask, EntityID: 100, Provider: "linear"},
		// Same primary key as a snapshot card.
		taskmanager.Record{Kind: domain.KindTask, EntityID: 10, Provider: "jira", Key: "OLD-4", ContentHash: "old", LastError: "old"},
		// Restored entities the snapshot has no card for.
		taskmanager.Record{Kind: domain.KindTask, EntityID: 20, Provider: "jira", Key: "OLD-5"},
		taskmanager.Record{Kind: domain.KindInitiative, EntityID: 3, Provider: "linear", Key: "OLD-6"},
	)

	snap := linkedSnapshot(t, p.ID)
	if err := s.RestorePlan(t.Context(), snap); err != nil {
		t.Fatal(err)
	}

	got, err := s.ListProjectCards(t.Context(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := slices.Clone(snap.Cards)
	for i := range want {
		want[i].ContentHash, want[i].LastError, want[i].AttemptedAt, want[i].SyncedAt = "", "", time.Time{}, time.Time{}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("cards:\n got %+v\nwant %+v", got, want)
	}
	if n := s.target.Rows(t)["cards"]; n != int64(len(want)) {
		t.Errorf("cards table holds %d rows, want %d", n, len(want))
	}
}

func restoreKeepsOtherProjectsCards(t *testing.T, f restoreFactory) {
	s, p := newRestoreWorld(t, f)
	other, want := otherPlan(t, s)
	saveCards(t, s, taskmanager.Record{Kind: domain.KindTask, EntityID: 100, Provider: "jira", Key: "OLD-1"})

	// The snapshot's IDs must not clash with the other project's.
	snap := Snapshot(t, p.ID)
	if err := s.RestorePlan(t.Context(), snap); err != nil {
		t.Fatal(err)
	}

	got, err := s.ListProjectCards(t.Context(), other.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("cards:\n got %+v\nwant %+v", got, want)
	}
	if left := orphans(t, s); len(left) != 0 {
		t.Errorf("leftovers = %+v", left)
	}
}

func restoreListOrphanCards(t *testing.T, f restoreFactory) {
	s, _ := newRestoreWorld(t, f)
	if got := orphans(t, s); got == nil || len(got) != 0 {
		t.Fatalf("leftovers of an empty store = %#v, want an empty slice", got)
	}
	otherPlan(t, s)
	want := []taskmanager.Record{
		{Kind: domain.KindInitiative, EntityID: 100, Provider: "jira", Key: "OLD-1"},
		{Kind: domain.KindMilestone, EntityID: 90, Provider: "jira"},
		{Kind: domain.KindMilestone, EntityID: 100, Provider: "jira", Key: "OLD-2"},
		{Kind: domain.KindTask, EntityID: 90, Provider: "linear", Key: "OLD-3"},
		{Kind: domain.KindTask, EntityID: 100, Provider: "jira", Key: "OLD-4"},
		{Kind: domain.KindTask, EntityID: 100, Provider: "linear", Key: "OLD-5"},
	}
	for _, c := range slices.Backward(want) {
		saveCards(t, s, c)
	}
	// Only the kinds a plan restores are leftovers.
	saveCards(t, s, taskmanager.Record{Kind: domain.KindDocument, EntityID: 100, Provider: "jira", Key: "DOC-1"})

	if got := orphans(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("leftovers:\n got %+v\nwant %+v", got, want)
	}
}

func restoreFailureKeepsLeftoverCards(t *testing.T, f restoreFactory) {
	s, p := newRestoreWorld(t, f)
	saveCards(t, s, taskmanager.Record{Kind: domain.KindTask, EntityID: 100, Provider: "jira", Key: "OLD-1"})
	before := s.state(t)
	want := orphans(t, s)
	snap := Snapshot(t, p.ID)
	snap.Notes[1].ID = snap.Notes[0].ID
	if err := s.RestorePlan(t.Context(), snap); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("error = %v, want %v", err, store.ErrConflict)
	}
	assertUnchanged(t, s, before)
	if got := orphans(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("leftovers = %+v, want %+v", got, want)
	}
}

func restoreRefusesUnboundRepository(t *testing.T, f restoreFactory) {
	s, p := newRestoreWorld(t, f)
	other := domain.Project{Slug: "other", Name: "Other"}
	if err := s.CreateProject(t.Context(), &other); err != nil {
		t.Fatal(err)
	}
	repo := domain.Repository{ProjectID: other.ID, Name: "theirs", BaseBranch: "main"}
	if err := s.CreateRepository(t.Context(), &repo); err != nil {
		t.Fatal(err)
	}
	snap := Snapshot(t, p.ID)
	snap.Milestones[0].RepositoryID = ptr(repo.ID)
	before := s.state(t)
	if err := s.RestorePlan(t.Context(), snap); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("error = %v, want %v", err, store.ErrNotFound)
	}
	assertUnchanged(t, s, before)
}

func restoreRefusesATakenID(t *testing.T, f restoreFactory) {
	s, p := newRestoreWorld(t, f)
	other := domain.Project{Slug: "other", Name: "Other"}
	if err := s.CreateProject(t.Context(), &other); err != nil {
		t.Fatal(err)
	}
	taken := domain.Initiative{ProjectID: other.ID, Slug: "x", Title: "X"}
	if err := s.CreateInitiative(t.Context(), &taken); err != nil {
		t.Fatal(err)
	}
	snap := Snapshot(t, p.ID)
	// The other project's initiative holds the ID of the snapshot's first.
	snap.Initiatives[0].ID = taken.ID
	before := s.state(t)
	if err := s.RestorePlan(t.Context(), snap); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("error = %v, want %v", err, store.ErrConflict)
	}
	assertUnchanged(t, s, before)
}

// A deleted resource's card record stays until its project's processor has
// cancelled the card.
func restoreKeepsOtherProjectsLeftoverCards(t *testing.T, f restoreFactory) {
	s, p := newRestoreWorld(t, f)
	ctx := t.Context()
	other, live := otherPlan(t, s)
	snap := Snapshot(t, p.ID)
	restored := snap.Tasks[0].ID
	gone := []taskmanager.Record{
		{Kind: domain.KindTask, EntityID: 100, Provider: "jira", Key: "OTH-4"},
		// Its number is one the snapshot restores.
		{Kind: domain.KindTask, EntityID: restored, Provider: "linear", Key: "OTH-5"},
	}
	saveCards(t, s, gone...)
	for _, c := range gone {
		e := event.Event{
			Type: event.TaskDeleted, Version: 1, ProjectID: other.ID, Kind: c.Kind, ResourceID: c.EntityID,
			Payload: []byte(`{}`),
		}
		if err := s.InTx(ctx, func(tx store.Store) error { return tx.AppendEvent(ctx, &e) }); err != nil {
			t.Fatal(err)
		}
	}
	if got := orphans(t, s); len(got) != 0 {
		t.Errorf("leftovers = %+v, want none of the other project's", got)
	}

	if err := s.RestorePlan(ctx, snap); err != nil {
		t.Fatal(err)
	}

	kept, err := s.GetCard(ctx, domain.KindTask, 100, "jira")
	if err != nil || kept.Key != "OTH-4" {
		t.Errorf("the other project's leftover = %+v, %v", kept, err)
	}
	if got, err := s.GetCard(ctx, domain.KindTask, restored, "linear"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a leftover attached to a restored task: %+v, %v", got, err)
	}
	got, err := s.ListProjectCards(ctx, other.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, live) {
		t.Errorf("cards:\n got %+v\nwant %+v", got, live)
	}
}

func restoreKeepsSharedMeta(t *testing.T, f restoreFactory) {
	s, p := newRestoreWorld(t, f)
	ctx := t.Context()
	otherPlan(t, s)
	if _, err := s.SetMetaIfAbsent(ctx, "alpha", "theirs"); err != nil {
		t.Fatal(err)
	}
	snap := Snapshot(t, p.ID)
	before := s.state(t)
	err := s.RestorePlan(ctx, snap)
	if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), `"alpha"`) || strings.Contains(err.Error(), "theirs") {
		t.Fatalf("error = %v, want ErrConflict naming the key and not its value", err)
	}
	assertUnchanged(t, s, before)

	snap.Meta["alpha"] = "theirs"
	if err := s.RestorePlan(ctx, snap); err != nil {
		t.Fatal(err)
	}
	for key, want := range snap.Meta {
		if got, err := s.GetMeta(ctx, key); err != nil || got != want {
			t.Errorf("metadata %q = %q, %v; want %q", key, got, err, want)
		}
	}
}
