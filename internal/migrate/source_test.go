package migrate

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/migrate/migratetest"
)

func openWritable(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("opening %s: %v", path, err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func mustExec(t *testing.T, db interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func ptr(v int64) *int64 { return &v }

func assertEqual[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %+v, want %+v", what, got, want)
	}
}

func TestReadSeeded(t *testing.T) {
	t.Parallel()
	path := migratetest.PoCDatabase(t, migratetest.SeedPlan)

	src, err := Read(t.Context(), path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}

	if src.Path != path || !filepath.IsAbs(src.Path) {
		t.Errorf("Path = %q, want %q", src.Path, path)
	}
	if src.SchemaVersion != SupportedSchemaVersion {
		t.Errorf("SchemaVersion = %d, want %d", src.SchemaVersion, SupportedSchemaVersion)
	}
	for name, got := range map[string]int{
		"initiatives": len(src.Initiatives), "milestones": len(src.Milestones), "dependencies": len(src.Dependencies),
		"tasks": len(src.Tasks), "notes": len(src.Notes), "documents": len(src.Documents), "imports": len(src.Imports),
		"links": len(src.ImportLinks), "meta": len(src.Meta),
	} {
		want := map[string]int{
			"initiatives": 2, "milestones": 3, "dependencies": 3, "tasks": 8, "notes": 5, "documents": 5,
			"imports": 5, "links": 5, "meta": 2,
		}[name]
		if got != want {
			t.Errorf("%s rows = %d, want %d", name, got, want)
		}
	}

	assertEqual(t, "Initiatives[0]", src.Initiatives[0], Initiative{
		ID: 1, Slug: "reach-parity", Title: "Reach parity",
		Brief:     "Bring the new build to parity.\nSecond line with \"double\" and 'single' quotes, and non-ASCII: café, naïve, 日本語, 🚀.",
		CreatedAt: "2026-03-01T09:00:00Z", UpdatedAt: "2026-03-05T12:30:45.123456789Z",
	})
	assertEqual(t, "Initiatives[1]", src.Initiatives[1], Initiative{
		ID: 3, Slug: "legacy-work", Title: "Legacy work", ArchivedAt: "2026-04-01T08:00:00Z",
		CreatedAt: "2026-03-02T10:00:00Z", UpdatedAt: "2026-04-01T08:00:00Z",
	})
	for _, in := range src.Initiatives {
		if in.ParentCard != "" || in.Sprint != "" {
			t.Errorf("initiative %d has parent card %q and sprint %q", in.ID, in.ParentCard, in.Sprint)
		}
	}

	assertEqual(t, "Milestones[0]", src.Milestones[0], Milestone{
		ID: 1, InitiativeID: 1, Slug: "first-steps", Title: "First steps", Description: "The first group of tasks.", Position: 1,
		Branch: "ralph/M-1-first-steps", BaseCommit: strings.Repeat("1", 40), HeadCommit: strings.Repeat("2", 40),
		PRProvider: "github", PRNamespace: "bengearig", PRRepository: "ralph-cli", PRNumber: 7,
		CreatedAt: "2026-03-01T09:05:00Z", UpdatedAt: "2026-03-06T10:00:00Z",
	})
	assertEqual(t, "Milestones[1]", src.Milestones[1], Milestone{
		ID: 2, InitiativeID: 1, Slug: "second-steps", Title: "Second steps", Position: 2,
		CreatedAt: "2026-03-01T09:06:00Z", UpdatedAt: "2026-03-06T10:01:00Z",
	})
	if got := src.Milestones[2]; got.ID != 4 || got.InitiativeID != 3 || got.Branch != "ralph/M-4-old-cleanup" || got.PRNumber != 0 {
		t.Errorf("Milestones[2] = %+v", got)
	}

	assertEqual(t, "Dependencies", src.Dependencies, []Dependency{
		{MilestoneID: 2, DependsOnID: 1, CreatedAt: "2026-03-01T09:07:00Z"},
		{MilestoneID: 4, DependsOnID: 1, CreatedAt: "2026-03-02T10:06:00Z"},
		{MilestoneID: 4, DependsOnID: 2, CreatedAt: "2026-03-02T10:07:00.5Z"},
	})

	var taskIDs []int64
	for _, task := range src.Tasks {
		taskIDs = append(taskIDs, task.ID)
	}
	assertEqual(t, "task IDs", taskIDs, []int64{1, 2, 3, 4, 5, 6, 7, 9})
	assertEqual(t, "Tasks[1]", src.Tasks[1], Task{
		ID: 2, MilestoneID: 1, Title: "Write the mapper", Description: `Map "rows" to a snapshot.`,
		AcceptanceCriteria: "1. Maps.\n2. Refuses.", Status: "DONE", Position: 2, CommitHash: strings.Repeat("b", 40),
		CreatedAt: "2026-03-01T09:11:00Z", UpdatedAt: "2026-03-02T09:11:00Z",
	})
	assertEqual(t, "Tasks[4]", src.Tasks[4], Task{
		ID: 5, MilestoneID: 2, Title: "Choose a driver", Description: "Pick one.", AcceptanceCriteria: "Chosen.",
		Status: "BLOCKED", Position: 2, FailureCount: 3, BlockedReason: "needs a decision: \"which driver?\"\nasked on 2026-03-04",
		CommitHash: strings.Repeat("c", 40), CreatedAt: "2026-03-03T09:01:00Z", UpdatedAt: "2026-03-04T09:01:00Z",
	})
	var statuses []string
	for _, task := range src.Tasks {
		statuses = append(statuses, task.Status)
	}
	assertEqual(t, "task statuses", statuses, []string{"DONE", "DONE", "CANCELLED", "IN_PROGRESS", "BLOCKED", "TODO", "PROPOSED", "DONE"})
	if got := src.Tasks[3]; got.Status != "IN_PROGRESS" || got.FailureCount != 2 {
		t.Errorf("Tasks[3] = %+v", got)
	}

	assertEqual(t, "Notes[1]", src.Notes[1], Note{
		ID: 2, TaskID: 1, Kind: "ITERATION", Body: "Wrote the reader; \"tests\" remain.\nNext: run them.", CreatedAt: "2026-03-01T15:00:00Z",
	})
	var noteIDs []int64
	var noteKinds []string
	for _, n := range src.Notes {
		noteIDs = append(noteIDs, n.ID)
		noteKinds = append(noteKinds, n.Kind)
	}
	assertEqual(t, "note IDs", noteIDs, []int64{1, 2, 3, 5, 6})
	assertEqual(t, "note kinds", noteKinds, []string{"NOTE", "ITERATION", "KICKBACK", "NOTE", "NOTE"})

	assertEqual(t, "Documents[0]", src.Documents[0], Document{
		ID: 1, Kind: "decision", Slug: "project-conventions", Title: "Project conventions", Body: "Project-wide text.",
		CreatedAt: "2026-03-01T08:00:00Z", UpdatedAt: "2026-03-01T08:30:00Z",
	})
	assertEqual(t, "Documents[1].InitiativeID", src.Documents[1].InitiativeID, ptr(1))
	assertEqual(t, "Documents[2].ArchivedAt", src.Documents[2].ArchivedAt, "2026-04-01T08:00:00Z")
	assertEqual(t, "Documents[3]", [2]*int64{src.Documents[3].InitiativeID, src.Documents[3].OriginInitiativeID}, [2]*int64{nil, ptr(3)})
	if long := src.Documents[4]; long.ID != 6 || len(long.Body) != 48000 || !strings.HasPrefix(long.Body, "lorem ipsum lorem") {
		t.Errorf("Documents[4] = ID %d, body length %d", long.ID, len(long.Body))
	}

	assertEqual(t, "Imports[0]", src.Imports[0], Import{
		ID: 1, Path: "docs/design.md", Status: "done", Content: "# Design\nDone content.", ContentHash: "hash-design", Size: 22,
		LastDoneHash: "hash-design", Note: "integrated", QueuedAt: "2026-03-01T08:00:00Z", ProcessedAt: "2026-03-01T08:30:00Z",
	})
	var importIDs []int64
	var importStatuses []string
	for _, im := range src.Imports {
		importIDs = append(importIDs, im.ID)
		importStatuses = append(importStatuses, im.Status)
	}
	assertEqual(t, "import IDs", importIDs, []int64{1, 2, 3, 4, 6})
	assertEqual(t, "import statuses", importStatuses, []string{"done", "pending", "skipped", "deferred", "done"})

	assertEqual(t, "ImportLinks", src.ImportLinks, []ImportLink{
		{ImportID: 1, DocumentID: 1, Relation: "created", CreatedAt: "2026-03-01T08:30:00Z"},
		{ImportID: 1, DocumentID: 1, Relation: "decision", CreatedAt: "2026-03-01T08:30:00Z"},
		{ImportID: 1, DocumentID: 2, Relation: "updated", CreatedAt: "2026-03-01T09:31:00Z"},
		{ImportID: 6, DocumentID: 4, Relation: "updated", CreatedAt: "2026-03-07T08:10:00Z"},
		{ImportID: 6, DocumentID: 6, Relation: "created", CreatedAt: "2026-03-07T08:10:01Z"},
	})
	assertEqual(t, "Meta", src.Meta, []MetaEntry{
		{Key: "note", Value: "café"},
		{Key: "store_id", Value: "0192f3a0-7b1e-7c3d-9a4b-5c6d7e8f9a0b"},
	})
	assertEqual(t, "Sequences", src.Sequences, map[string]int64{
		"initiatives": 4, "milestones": 6, "tasks": 12, "task_notes": 9, "documents": 8, "imports": 9,
	})
	if src.CardCount != 0 {
		t.Errorf("CardCount = %d, want 0", src.CardCount)
	}
}

func TestReadEmpty(t *testing.T) {
	t.Parallel()
	src, err := Read(t.Context(), migratetest.PoCDatabase(t, migratetest.SeedNone))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	for name, got := range map[string]int{
		"initiatives": len(src.Initiatives), "milestones": len(src.Milestones), "dependencies": len(src.Dependencies),
		"tasks": len(src.Tasks), "notes": len(src.Notes), "documents": len(src.Documents), "imports": len(src.Imports),
		"links": len(src.ImportLinks), "meta": len(src.Meta), "cards": src.CardCount,
	} {
		if got != 0 {
			t.Errorf("%s = %d, want 0", name, got)
		}
	}
	assertEqual(t, "Sequences", src.Sequences, map[string]int64{
		"initiatives": 0, "milestones": 0, "tasks": 0, "task_notes": 0, "documents": 0, "imports": 0,
	})
}

func TestReadCardData(t *testing.T) {
	t.Parallel()
	src, err := Read(t.Context(), migratetest.PoCDatabase(t, migratetest.SeedPlanWithCards))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if src.CardCount != 4 {
		t.Errorf("CardCount = %d, want 4", src.CardCount)
	}
	for _, in := range src.Initiatives {
		wantCard, wantSprint := "", ""
		if in.ID == 1 {
			wantCard, wantSprint = "PROJ-1", "Sprint 42"
		}
		if in.ParentCard != wantCard || in.Sprint != wantSprint {
			t.Errorf("initiative %d: parent card %q and sprint %q, want %q and %q", in.ID, in.ParentCard, in.Sprint, wantCard, wantSprint)
		}
	}
}

func TestReadSchemaVersions(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup string
		want  string
	}{
		{
			"older",
			`DELETE FROM schema_migrations WHERE version <> 12`,
			"source database is at schema version 12; open it once with the proof of concept so it upgrades, then run the migration again",
		},
		{
			"newer",
			`INSERT INTO schema_migrations (version, applied_at) VALUES (14, '2026-01-01T00:00:14Z')`,
			"source database schema version 14 is newer than this migration supports (13)",
		},
		{
			"gap",
			`DELETE FROM schema_migrations WHERE version = 5`,
			"source database schema_migrations is missing version 5",
		},
		{"not ralph", `DROP TABLE schema_migrations`, "not a ralph database"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := migratetest.PoCDatabase(t, migratetest.SeedNone)
			mustExec(t, openWritable(t, path), tt.setup)
			_, err := Read(t.Context(), path)
			if err == nil || err.Error() != tt.want {
				t.Errorf("Read error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestReadMissingAndDirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.db")

	if _, err := Read(t.Context(), missing); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("Read(missing) error = %v, want one saying it does not exist", err)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Errorf("Read created %s: %v", missing, err)
	}

	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(t.Context(), sub); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Errorf("Read(directory) error = %v, want one saying it is a directory", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Errorf("directory holds %v (err %v), want only sub", entries, err)
	}
}

func TestReadDoesNotChangeSource(t *testing.T) {
	t.Parallel()
	path := migratetest.PoCDatabase(t, migratetest.SeedPlan)
	db := openWritable(t, path)
	mustExec(t, db, `PRAGMA journal_mode = WAL`)

	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	mustExec(t, tx, `INSERT INTO store_meta (key, value) VALUES ('uncommitted', 'x')`)

	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	src, err := Read(t.Context(), path)
	if err != nil {
		t.Fatalf("Read beside an open write transaction: %v", err)
	}
	if len(src.Meta) != 2 {
		t.Errorf("Meta rows = %d, want 2: the uncommitted row must not be seen", len(src.Meta))
	}

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	afterInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("the file's bytes changed")
	}
	if !beforeInfo.ModTime().Equal(afterInfo.ModTime()) {
		t.Errorf("modification time changed from %v to %v", beforeInfo.ModTime(), afterInfo.ModTime())
	}
}

func TestReadConsistentSnapshot(t *testing.T) {
	t.Parallel()
	path := migratetest.PoCDatabase(t, migratetest.SeedPlan)
	db := openWritable(t, path)
	mustExec(t, db, `PRAGMA journal_mode = WAL`)

	wrote := false
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	readHooks.Store(abs, func(table string) {
		if table != "initiatives" {
			return
		}
		wrote = true
		mustExec(t, db, `INSERT INTO initiatives (slug, title, created_at, updated_at) VALUES ('late', 'Late', 't', 't')`)
		mustExec(t, db, `INSERT INTO milestones (initiative_id, slug, title, position, created_at, updated_at) VALUES (1, 'late', 'Late', 9, 't', 't')`)
	})
	t.Cleanup(func() { readHooks.Delete(abs) })

	src, err := Read(t.Context(), path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !wrote {
		t.Fatal("the hook did not run")
	}
	if len(src.Initiatives) != 2 || len(src.Milestones) != 3 {
		t.Errorf("read %d initiatives and %d milestones, want 2 and 3: the snapshot saw the later write", len(src.Initiatives), len(src.Milestones))
	}
	var n int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM milestones`).Scan(&n); err != nil || n != 4 {
		t.Errorf("milestones after the write = %d, err %v; want 4", n, err)
	}
}
