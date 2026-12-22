package sqlite

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

func restoreStore(t *testing.T) (*Store, domain.Project) {
	t.Helper()
	s := openStore(t, filepath.Join(t.TempDir(), "ralph.db"))
	p := domain.Project{Slug: "restore", Name: "Restore"}
	if err := s.CreateProject(t.Context(), &p); err != nil {
		t.Fatal(err)
	}
	return s, p
}

func stable(t *testing.T) string {
	t.Helper()
	id, err := domain.NewStableID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func ptr(n int64) *int64 { return &n }

// testSnapshot builds a snapshot with gaps in every ID range, nanosecond times
// and a row of each shape.
func testSnapshot(t *testing.T, projectID int64) store.PlanSnapshot {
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

func rowCounts(t *testing.T, s *Store) map[string]int64 {
	t.Helper()
	rows, err := s.db.QueryContext(t.Context(), `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	_ = rows.Close()
	out := map[string]int64{}
	for _, n := range names {
		var c int64
		if err := s.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM "`+n+`"`).Scan(&c); err != nil {
			t.Fatal(err)
		}
		out[n] = c
	}
	seqs, err := s.db.QueryContext(t.Context(), `SELECT name, seq FROM sqlite_sequence`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = seqs.Close() }()
	for seqs.Next() {
		var n string
		var v int64
		if err := seqs.Scan(&n, &v); err != nil {
			t.Fatal(err)
		}
		out["sequence:"+n] = v
	}
	return out
}

func assertUnchanged(t *testing.T, s *Store, before map[string]int64) {
	t.Helper()
	if after := rowCounts(t, s); !maps.Equal(before, after) {
		t.Fatalf("store changed:\nbefore %v\nafter  %v", before, after)
	}
}

func TestRestorePlanRoundTrip(t *testing.T) {
	t.Parallel()
	s, p := restoreStore(t)
	ctx := t.Context()
	snap := testSnapshot(t, p.ID)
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

func TestRestorePlanReplacesMeta(t *testing.T) {
	t.Parallel()
	s, p := restoreStore(t)
	if _, err := s.SetMetaIfAbsent(t.Context(), "alpha", "old"); err != nil {
		t.Fatal(err)
	}
	if err := s.RestorePlan(t.Context(), testSnapshot(t, p.ID)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetMeta(t.Context(), "alpha"); err != nil || got != "1" {
		t.Fatalf("alpha = %q, %v; want 1", got, err)
	}
}

// createOneOfEach creates a row in each restored table and returns their IDs.
func createOneOfEach(t *testing.T, s *Store, p domain.Project, name string) map[string]int64 {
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

func TestRestorePlanSequences(t *testing.T) {
	t.Parallel()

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
			s, p := restoreStore(t)
			snap := testSnapshot(t, p.ID)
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

func TestRestorePlanKeepsHigherCounters(t *testing.T) {
	t.Parallel()
	s, p := restoreStore(t)
	ctx := t.Context()
	snap := testSnapshot(t, p.ID)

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
	if _, err := s.db.ExecContext(ctx, `DELETE FROM imports`); err != nil {
		t.Fatal(err)
	}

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
		if got := rowIDs(t, s, table); !slices.Equal(got, ids) {
			t.Errorf("%s: restored IDs %v, want %v", table, got, ids)
		}
	}

	for table, id := range createOneOfEach(t, s, p, "new") {
		if id != issued[table]+1 {
			t.Errorf("%s: next ID %d, want %d", table, id, issued[table]+1)
		}
	}
}

func rowIDs(t *testing.T, s *Store, table string) []int64 {
	t.Helper()
	rows, err := s.db.QueryContext(t.Context(), `SELECT id FROM `+table+` ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return ids
}

func TestRestorePlanRequiresEmptyProject(t *testing.T) {
	t.Parallel()

	seeds := map[string]func(t *testing.T, s *Store, p domain.Project){
		"initiative": func(t *testing.T, s *Store, p domain.Project) {
			if err := s.CreateInitiative(t.Context(), &domain.Initiative{ProjectID: p.ID, Slug: "x", Title: "X"}); err != nil {
				t.Fatal(err)
			}
		},
		"document": func(t *testing.T, s *Store, p domain.Project) {
			if err := s.CreateDocument(t.Context(), &domain.Document{ProjectID: p.ID, Kind: domain.DocNote, Slug: "x", Title: "X"}); err != nil {
				t.Fatal(err)
			}
		},
		"import": func(t *testing.T, s *Store, p domain.Project) {
			im := domain.Import{ProjectID: p.ID, Path: "x.md", Status: domain.ImportPending, Content: "c", ContentHash: "h", Size: 1}
			if err := s.CreateImport(t.Context(), &im); err != nil {
				t.Fatal(err)
			}
		},
	}
	for noun, seed := range seeds {
		t.Run(noun, func(t *testing.T) {
			t.Parallel()
			s, p := restoreStore(t)
			seed(t, s, p)
			before := rowCounts(t, s)
			err := s.RestorePlan(t.Context(), testSnapshot(t, p.ID))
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
		s, p := restoreStore(t)
		for _, seed := range seeds {
			seed(t, s, p)
		}
		err := s.RestorePlan(t.Context(), testSnapshot(t, p.ID))
		if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "1 initiative, 1 document, 1 import") {
			t.Fatalf("error %v", err)
		}
	})

	t.Run("missing project", func(t *testing.T) {
		t.Parallel()
		s, p := restoreStore(t)
		before := rowCounts(t, s)
		err := s.RestorePlan(t.Context(), testSnapshot(t, p.ID+100))
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("error %v does not wrap ErrNotFound", err)
		}
		assertUnchanged(t, s, before)
	})
}

func TestRestorePlanAtomic(t *testing.T) {
	t.Parallel()
	s, p := restoreStore(t)
	before := rowCounts(t, s)
	snap := testSnapshot(t, p.ID)
	snap.ImportLinks = append(snap.ImportLinks, store.ImportLinkRow{ImportID: 9, DocumentID: 999, Relation: domain.ImportUpdated, CreatedAt: snap.Imports[0].QueuedAt})
	if err := s.RestorePlan(t.Context(), snap); err == nil {
		t.Fatal("RestorePlan succeeded with a link to a missing document")
	}
	assertUnchanged(t, s, before)
}

func TestRestorePlanConflicts(t *testing.T) {
	t.Parallel()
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
			s, p := restoreStore(t)
			before := rowCounts(t, s)
			snap := testSnapshot(t, p.ID)
			mutate(&snap)
			err := s.RestorePlan(t.Context(), snap)
			if !errors.Is(err, store.ErrConflict) {
				t.Fatalf("error %v does not wrap ErrConflict", err)
			}
			assertUnchanged(t, s, before)
		})
	}
}

func TestRestorePlanNoSideEffects(t *testing.T) {
	t.Parallel()
	s, p := restoreStore(t)
	ctx := t.Context()
	if err := s.RestorePlan(ctx, testSnapshot(t, p.ID)); err != nil {
		t.Fatal(err)
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT name FROM sqlite_master WHERE type = 'table' AND (name LIKE '%outbox%' OR name LIKE '%inbox%' OR name = 'chunks')`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	_ = rows.Close()
	if !slices.Contains(names, "chunks") {
		t.Fatalf("no chunks table among %v", names)
	}
	for _, n := range names {
		var c int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM "`+n+`"`).Scan(&c); err != nil || c != 0 {
			t.Errorf("table %s holds %d rows, err %v; want none", n, c, err)
		}
	}
	hits, err := s.KeywordSearch(ctx, "uniqueterm", store.ChunkFilter{ProjectID: p.ID}, 10)
	if err != nil || len(hits) != 0 {
		t.Errorf("search found %d hits, err %v; want none", len(hits), err)
	}
}

func TestRestorePlanInTransaction(t *testing.T) {
	t.Parallel()
	restorer := func(st store.Store) store.Restorer {
		r, ok := st.(store.Restorer)
		if !ok {
			t.Fatal("a store bound to a transaction is not a Restorer")
		}
		return r
	}

	t.Run("error rolls back", func(t *testing.T) {
		t.Parallel()
		s, p := restoreStore(t)
		before := rowCounts(t, s)
		boom := errors.New("boom")
		err := s.InTx(t.Context(), func(tx store.Store) error {
			if err := restorer(tx).RestorePlan(t.Context(), testSnapshot(t, p.ID)); err != nil {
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
		assertUnchanged(t, s, before)
	})

	t.Run("nil commits", func(t *testing.T) {
		t.Parallel()
		s, p := restoreStore(t)
		err := s.InTx(t.Context(), func(tx store.Store) error {
			return restorer(tx).RestorePlan(t.Context(), testSnapshot(t, p.ID))
		})
		if err != nil {
			t.Fatal(err)
		}
		if got, err := s.GetInitiative(t.Context(), 3); err != nil || got.Slug != "first" {
			t.Fatalf("initiative 3 = %+v, %v", got, err)
		}
	})
}

// linkedSnapshot is testSnapshot with source links and cards. The cards carry
// delivery state that a restore must drop.
func linkedSnapshot(t *testing.T, projectID int64) store.PlanSnapshot {
	t.Helper()
	at := func(n int) time.Time { return time.Date(2025, 4, 5, 6, 7, 8, 987654321+n, time.UTC) }
	snap := testSnapshot(t, projectID)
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

func TestRestorePlanSourcesAndCards(t *testing.T) {
	t.Parallel()
	s, p := restoreStore(t)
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

func TestRestorePlanCardWithoutEntityIsAnError(t *testing.T) {
	t.Parallel()
	for name, card := range map[string]taskmanager.Record{
		"missing task":                 {Kind: domain.KindTask, EntityID: 999},
		"ID of another kind":           {Kind: domain.KindMilestone, EntityID: 10},
		"kind the snapshot cannot own": {Kind: domain.KindDocument, EntityID: 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, p := restoreStore(t)
			before := rowCounts(t, s)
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

func TestRestorePlanSourceWithoutInitiativeIsAnError(t *testing.T) {
	t.Parallel()
	refuses := func(t *testing.T, s *Store, p domain.Project, initiativeID int64) {
		t.Helper()
		before := rowCounts(t, s)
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
		s, p := restoreStore(t)
		refuses(t, s, p, 999)
	})

	t.Run("another project's initiative", func(t *testing.T) {
		t.Parallel()
		s, p := restoreStore(t)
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

func TestRestorePlanRefusesProjectWithCards(t *testing.T) {
	t.Parallel()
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
			s, p := restoreStore(t)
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
			before := rowCounts(t, s)
			err := s.RestorePlan(ctx, linkedSnapshot(t, p.ID))
			if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want ErrConflict containing %q", err, tc.want)
			}
			assertUnchanged(t, s, before)
		})
	}
}

func TestRestorePlanWritesNoEventOrChunk(t *testing.T) {
	t.Parallel()
	s, p := restoreStore(t)
	before := rowCounts(t, s)
	if err := s.RestorePlan(t.Context(), linkedSnapshot(t, p.ID)); err != nil {
		t.Fatal(err)
	}
	after := rowCounts(t, s)
	for _, table := range []string{"events", "event_deliveries", "chunks", "plan_sync_base"} {
		if _, ok := after[table]; !ok {
			t.Fatalf("no table %s among %v", table, after)
		}
		if after[table] != before[table] {
			t.Errorf("table %s went from %d to %d rows", table, before[table], after[table])
		}
	}
}

func TestRestorePlanKeepsMilestoneRepository(t *testing.T) {
	t.Parallel()
	s, p := restoreStore(t)
	repo := domain.Repository{ProjectID: p.ID, Name: "docs", BaseBranch: "main"}
	if err := s.CreateRepository(t.Context(), &repo); err != nil {
		t.Fatal(err)
	}
	snap := testSnapshot(t, p.ID)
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

func saveCards(t *testing.T, s *Store, cards ...taskmanager.Record) {
	t.Helper()
	for _, c := range cards {
		if err := s.SaveCard(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}
}

func orphans(t *testing.T, s *Store) []taskmanager.Record {
	t.Helper()
	got, err := s.ListOrphanCards(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// otherPlan gives a second project an initiative, a milestone and a task, each
// with a card record, and returns the records in listing order.
func otherPlan(t *testing.T, s *Store) (domain.Project, []taskmanager.Record) {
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

func TestRestorePlanRemovesLeftoverCards(t *testing.T) {
	t.Parallel()
	s, p := restoreStore(t)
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
	if n := rowCounts(t, s)["cards"]; n != int64(len(want)) {
		t.Errorf("cards table holds %d rows, want %d", n, len(want))
	}
}

func TestRestorePlanKeepsOtherProjectsCards(t *testing.T) {
	t.Parallel()
	s, p := restoreStore(t)
	other, want := otherPlan(t, s)
	saveCards(t, s, taskmanager.Record{Kind: domain.KindTask, EntityID: 100, Provider: "jira", Key: "OLD-1"})

	// The snapshot's IDs must not clash with the other project's.
	snap := testSnapshot(t, p.ID)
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

func TestListOrphanCards(t *testing.T) {
	t.Parallel()
	s, _ := restoreStore(t)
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

func TestRestorePlanFailureKeepsLeftoverCards(t *testing.T) {
	t.Parallel()
	s, p := restoreStore(t)
	saveCards(t, s, taskmanager.Record{Kind: domain.KindTask, EntityID: 100, Provider: "jira", Key: "OLD-1"})
	before := rowCounts(t, s)
	want := orphans(t, s)
	snap := testSnapshot(t, p.ID)
	snap.Notes[1].ID = snap.Notes[0].ID
	if err := s.RestorePlan(t.Context(), snap); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("error = %v, want %v", err, store.ErrConflict)
	}
	assertUnchanged(t, s, before)
	if got := orphans(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("leftovers = %+v, want %+v", got, want)
	}
}

func TestRestorePlanRefusesUnboundRepository(t *testing.T) {
	t.Parallel()
	s, p := restoreStore(t)
	other := domain.Project{Slug: "other", Name: "Other"}
	if err := s.CreateProject(t.Context(), &other); err != nil {
		t.Fatal(err)
	}
	repo := domain.Repository{ProjectID: other.ID, Name: "theirs", BaseBranch: "main"}
	if err := s.CreateRepository(t.Context(), &repo); err != nil {
		t.Fatal(err)
	}
	snap := testSnapshot(t, p.ID)
	snap.Milestones[0].RepositoryID = ptr(repo.ID)
	before := rowCounts(t, s)
	if err := s.RestorePlan(t.Context(), snap); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("error = %v, want %v", err, store.ErrNotFound)
	}
	if after := rowCounts(t, s); !reflect.DeepEqual(before, after) {
		t.Errorf("rows changed from %v to %v", before, after)
	}
}
