package migrate

import (
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

type target struct {
	st        *sqlite.Store
	path      string
	projectID int64
	src       *Source
}

func restoredTarget(t *testing.T) target {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ralph.db")
	st, err := sqlite.Open(t.Context(), path, sqlite.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	p := domain.Project{Slug: "target", Name: "Target"}
	if err := st.CreateProject(t.Context(), &p); err != nil {
		t.Fatal(err)
	}
	src := seededSource(t)
	m, err := Map(src, Options{ProjectID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RestorePlan(t.Context(), m.Snapshot); err != nil {
		t.Fatal(err)
	}
	return target{st: st, path: path, projectID: p.ID, src: src}
}

func (tg target) exec(t *testing.T, query string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+tg.path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(t.Context(), query); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func (tg target) verify(t *testing.T) Report {
	t.Helper()
	r, err := Verify(t.Context(), tg.st, tg.src, tg.projectID)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	return r
}

func TestVerifyMatches(t *testing.T) {
	t.Parallel()
	tg := restoredTarget(t)
	r := tg.verify(t)
	if !r.OK || len(r.Differences) != 0 {
		t.Fatalf("report = %+v", r)
	}
	if r.TargetProject != "Target" || r.DryRun || len(r.Tables) != 9 {
		t.Errorf("report = %+v", r)
	}
	for _, c := range r.Tables {
		if c.Source != c.Target || c.Source == 0 {
			t.Errorf("table %s: source %d, target %d", c.Name, c.Source, c.Target)
		}
	}
	if len(r.Warnings) != 1 {
		t.Errorf("warnings = %+v", r.Warnings)
	}
}

func TestVerifyDetectsChanges(t *testing.T) {
	t.Parallel()
	const later = "2031-02-03T04:05:06Z"
	tests := []struct {
		name  string
		query string
		want  []Difference
	}{
		{"title", `UPDATE tasks SET title = 'Other' WHERE id = 2`,
			[]Difference{{Table: "tasks", ID: 2, Field: "title", Source: "Write the mapper", Target: "Other"}}},
		{"status", `UPDATE tasks SET status = 'TODO' WHERE id = 7`,
			[]Difference{
				{Table: "tasks", ID: 7, Field: "status", Source: "PROPOSED", Target: "TODO"},
				{Table: "milestones", ID: 2, Field: "task_counts", Source: "BLOCKED=1 IN_PROGRESS=1 PROPOSED=1 TODO=1", Target: "BLOCKED=1 IN_PROGRESS=1 TODO=2"},
			}},
		{"timestamp", `UPDATE tasks SET updated_at = '` + later + `' WHERE id = 1`,
			[]Difference{{Table: "tasks", ID: 1, Field: "updated_at", Source: "2026-03-02T09:10:00Z", Target: later}}},
		{"deleted task", `DELETE FROM tasks WHERE id = 3`,
			[]Difference{
				{Table: "tasks", ID: 3, Field: "row", Source: "present", Target: "missing"},
				{Table: "milestones", ID: 1, Field: "task_counts", Source: "CANCELLED=1 DONE=2", Target: "DONE=2"},
			}},
		{"pull request number", `UPDATE milestones SET pr_number = 99 WHERE id = 1`, nil},
		{"meta", `UPDATE store_meta SET value = 'changed' WHERE key = 'note'`,
			[]Difference{{Table: "store_meta", Field: "note", Source: "café", Target: "changed"}}},
		{"dependency", `DELETE FROM milestone_dependencies WHERE milestone_id = 4 AND depends_on_id = 2`,
			[]Difference{{Table: "milestone_dependencies", ID: 4, Field: "depends_on", Source: "1,2", Target: "1"}}},
		{"archived time", `UPDATE initiatives SET archived_at = '` + later + `' WHERE id = 3`,
			[]Difference{{Table: "initiatives", ID: 3, Field: "archived_at", Source: "2026-04-01T08:00:00Z", Target: later}}},
		{"invalid stable id", `UPDATE tasks SET stable_id = 'not-a-uuid' WHERE id = 1`,
			[]Difference{{Table: "tasks", ID: 1, Field: "stable_id", Source: "a valid, unique UUIDv7", Target: "not-a-uuid (not valid)"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tg := restoredTarget(t)
			tg.exec(t, tt.query)
			r := tg.verify(t)
			if r.OK {
				t.Fatal("report is ok")
			}
			if tt.want == nil {
				want := Difference{Table: "milestones", ID: 1, Field: "pr_number", Source: "7", Target: "99"}
				if !slices.ContainsFunc(r.Differences, func(d Difference) bool {
					return d.Table == want.Table && d.ID == want.ID && d.Field == want.Field && d.Target == want.Target
				}) || len(r.Differences) != 1 {
					t.Errorf("differences = %+v, want only %+v", r.Differences, want)
				}
				return
			}
			if !slices.Equal(r.Differences, tt.want) {
				t.Errorf("differences = %+v\nwant %+v", r.Differences, tt.want)
			}
		})
	}
}

func TestVerifyExtraRow(t *testing.T) {
	t.Parallel()
	tg := restoredTarget(t)
	doc := domain.Document{ProjectID: tg.projectID, Kind: domain.DocNote, Slug: "extra", Title: "Extra"}
	doc.StableID, _ = domain.NewStableID()
	doc.CreatedAt = time.Now().UTC()
	doc.UpdatedAt = doc.CreatedAt
	if err := tg.st.CreateDocument(t.Context(), &doc); err != nil {
		t.Fatal(err)
	}
	want := []Difference{{Table: "documents", ID: doc.ID, Field: "row", Source: "missing", Target: "present"}}
	if r := tg.verify(t); !slices.Equal(r.Differences, want) {
		t.Errorf("differences = %+v, want %+v", r.Differences, want)
	}
}

func TestVerifyDuplicateStableID(t *testing.T) {
	t.Parallel()
	tg := restoredTarget(t)
	tg.exec(t, `UPDATE tasks SET stable_id = (SELECT stable_id FROM milestones WHERE id = 1) WHERE id = 1`)
	r := tg.verify(t)
	if len(r.Differences) != 1 || r.Differences[0].Field != "stable_id" || !strings.HasSuffix(r.Differences[0].Target, "(duplicate)") {
		t.Errorf("differences = %+v", r.Differences)
	}
}

func TestVerifyStableIDs(t *testing.T) {
	t.Parallel()
	tg := restoredTarget(t)
	tg.exec(t, `UPDATE tasks SET stable_id = '0192f3a0-7b1e-4c3d-9a4b-000000000001' WHERE id = 2`)
	r := tg.verify(t)
	if len(r.Differences) != 1 || r.Differences[0].Table != "tasks" || r.Differences[0].ID != 2 || r.Differences[0].Field != "stable_id" {
		t.Errorf("differences = %+v", r.Differences)
	}
}

func TestVerifyCapsDifferences(t *testing.T) {
	t.Parallel()
	tg := restoredTarget(t)
	for i := range 250 {
		extra := tg.src.Tasks[0]
		extra.ID = int64(1000 + i)
		tg.src.Tasks = append(tg.src.Tasks, extra)
	}
	r := tg.verify(t)
	if r.OK || len(r.Differences) != maxDifferences+1 {
		t.Fatalf("ok = %v, %d differences", r.OK, len(r.Differences))
	}
	last := r.Differences[maxDifferences]
	if last.Table != "differences" || !strings.HasPrefix(last.Target, "51 more differences") {
		t.Errorf("last = %+v", last)
	}
}

func TestVerifyShortensLongValues(t *testing.T) {
	t.Parallel()
	tg := restoredTarget(t)
	tg.exec(t, `UPDATE tasks SET description = '`+strings.Repeat("é", 300)+`' WHERE id = 2`)
	r := tg.verify(t)
	if len(r.Differences) != 1 {
		t.Fatalf("differences = %+v", r.Differences)
	}
	got := r.Differences[0].Target
	if n := len([]rune(got)); n != maxValueRunes || !strings.HasSuffix(got, "…") {
		t.Errorf("target = %q (%d runes)", got, n)
	}
}

func TestVerifyRefusesCardData(t *testing.T) {
	t.Parallel()
	tg := restoredTarget(t)
	tg.src.CardCount = 2
	_, err := Verify(t.Context(), tg.st, tg.src, tg.projectID)
	if !errors.Is(err, ErrCardData) {
		t.Errorf("error = %v, want ErrCardData", err)
	}
}
