package migrate

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/migrate/migratetest"
)

func seededSource(t *testing.T) *Source {
	t.Helper()
	src, err := Read(t.Context(), migratetest.PoCDatabase(t, migratetest.SeedPlan))
	if err != nil {
		t.Fatalf("reading the fixture: %v", err)
	}
	return src
}

func counterOptions() Options {
	var n atomic.Int64
	return Options{ProjectID: 7, PrimaryRepositoryID: 3, NewStableID: func() (string, error) {
		return fmt.Sprintf("0192f3a0-7b1e-7c3d-9a4b-%012x", n.Add(1)), nil
	}}
}

func mapSeeded(t *testing.T, edit func(*Source)) (Mapping, error) {
	t.Helper()
	src := seededSource(t)
	if edit != nil {
		edit(src)
	}
	return Map(src, counterOptions())
}

func mustMap(t *testing.T, edit func(*Source)) Mapping {
	t.Helper()
	got, err := mapSeeded(t, edit)
	if err != nil {
		t.Fatalf("Map: %v", err)
	}
	return got
}

func utc(s string) time.Time {
	v, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return v.UTC()
}

func TestMapSeeded(t *testing.T) {
	t.Parallel()

	src := seededSource(t)
	got, err := Map(src, counterOptions())
	if err != nil {
		t.Fatalf("Map: %v", err)
	}
	s := got.Snapshot
	assertEqual(t, "project", s.ProjectID, int64(7))

	assertEqual(t, "initiative count", len(s.Initiatives), len(src.Initiatives))
	for i, in := range src.Initiatives {
		o := s.Initiatives[i]
		assertEqual(t, "initiative id", o.ID, in.ID)
		assertEqual(t, "initiative project", o.ProjectID, int64(7))
		assertEqual(t, "initiative slug", o.Slug, in.Slug)
		assertEqual(t, "initiative title", o.Title, in.Title)
		assertEqual(t, "initiative brief", o.Brief, in.Brief)
		assertEqual(t, "initiative created", o.CreatedAt, utc(in.CreatedAt))
		assertEqual(t, "initiative updated", o.UpdatedAt, utc(in.UpdatedAt))
	}
	assertEqual(t, "active initiative archived", s.Initiatives[0].ArchivedAt, time.Time{})
	assertEqual(t, "archived initiative", s.Initiatives[1].ArchivedAt, utc("2026-04-01T08:00:00Z"))

	assertEqual(t, "milestone count", len(s.Milestones), len(src.Milestones))
	for i, ms := range src.Milestones {
		o := s.Milestones[i]
		assertEqual(t, "milestone id", o.ID, ms.ID)
		assertEqual(t, "milestone initiative", o.InitiativeID, ms.InitiativeID)
		assertEqual(t, "milestone repository", o.RepositoryID, (*int64)(nil))
		assertEqual(t, "milestone slug", o.Slug, ms.Slug)
		assertEqual(t, "milestone title", o.Title, ms.Title)
		assertEqual(t, "milestone description", o.Description, ms.Description)
		assertEqual(t, "milestone position", int64(o.Position), ms.Position)
		assertEqual(t, "milestone git", o.Git, domain.MilestoneGit{Branch: ms.Branch, BaseCommit: ms.BaseCommit, HeadCommit: ms.HeadCommit})
		assertEqual(t, "milestone pull request", o.PullRequest,
			domain.PullRequestRecord{Provider: ms.PRProvider, Namespace: ms.PRNamespace, Repository: ms.PRRepository, Number: int(ms.PRNumber)})
	}
	if !s.Milestones[1].PullRequest.IsZero() || s.Milestones[2].Git.Branch == "" || !s.Milestones[2].PullRequest.IsZero() {
		t.Errorf("branch without a pull request record must stay that way: %+v", s.Milestones)
	}

	assertEqual(t, "dependency count", len(s.Dependencies), len(src.Dependencies))
	for i, d := range src.Dependencies {
		assertEqual(t, "dependency milestone", s.Dependencies[i].MilestoneID, d.MilestoneID)
		assertEqual(t, "dependency target", s.Dependencies[i].DependsOnID, d.DependsOnID)
		assertEqual(t, "dependency created", s.Dependencies[i].CreatedAt, utc(d.CreatedAt))
	}

	assertEqual(t, "task count", len(s.Tasks), len(src.Tasks))
	for i, tk := range src.Tasks {
		o := s.Tasks[i]
		assertEqual(t, "task id", o.ID, tk.ID)
		assertEqual(t, "task milestone", o.MilestoneID, tk.MilestoneID)
		assertEqual(t, "task title", o.Title, tk.Title)
		assertEqual(t, "task description", o.Description, tk.Description)
		assertEqual(t, "task criteria", o.AcceptanceCriteria, tk.AcceptanceCriteria)
		assertEqual(t, "task status", string(o.Status), tk.Status)
		assertEqual(t, "task position", int64(o.Position), tk.Position)
		assertEqual(t, "task failures", int64(o.FailureCount), tk.FailureCount)
		assertEqual(t, "task blocked reason", o.BlockedReason, tk.BlockedReason)
		assertEqual(t, "task commit", o.Commit, tk.CommitHash)
		assertEqual(t, "task created", o.CreatedAt, utc(tk.CreatedAt))
		assertEqual(t, "task updated", o.UpdatedAt, utc(tk.UpdatedAt))
	}

	assertEqual(t, "note count", len(s.Notes), len(src.Notes))
	for i, n := range src.Notes {
		o := s.Notes[i]
		assertEqual(t, "note id", o.ID, n.ID)
		assertEqual(t, "note task", o.TaskID, n.TaskID)
		assertEqual(t, "note kind", string(o.Kind), n.Kind)
		assertEqual(t, "note body", o.Body, n.Body)
		assertEqual(t, "note created", o.CreatedAt, utc(n.CreatedAt))
	}

	assertEqual(t, "document count", len(s.Documents), len(src.Documents))
	for i, d := range src.Documents {
		o := s.Documents[i]
		assertEqual(t, "document id", o.ID, d.ID)
		assertEqual(t, "document project", o.ProjectID, int64(7))
		assertEqual(t, "document initiative", o.InitiativeID, d.InitiativeID)
		assertEqual(t, "document origin", o.OriginInitiativeID, d.OriginInitiativeID)
		assertEqual(t, "document kind", string(o.Kind), d.Kind)
		assertEqual(t, "document slug", o.Slug, d.Slug)
		assertEqual(t, "document title", o.Title, d.Title)
		assertEqual(t, "document body", o.Body, d.Body)
		assertEqual(t, "document created", o.CreatedAt, utc(d.CreatedAt))
	}
	if s.Documents[0].InitiativeID != nil {
		t.Errorf("document 1 must be project-wide, has initiative %d", *s.Documents[0].InitiativeID)
	}
	assertEqual(t, "document 3 archived", s.Documents[2].ArchivedAt, utc("2026-04-01T08:00:00Z"))
	assertEqual(t, "document 4 origin", *s.Documents[3].OriginInitiativeID, int64(3))

	assertEqual(t, "import count", len(s.Imports), len(src.Imports))
	for i, im := range src.Imports {
		o := s.Imports[i]
		assertEqual(t, "import id", o.ID, im.ID)
		assertEqual(t, "import project", o.ProjectID, int64(7))
		assertEqual(t, "import path", o.Path, im.Path)
		assertEqual(t, "import status", string(o.Status), im.Status)
		assertEqual(t, "import content", o.Content, im.Content)
		assertEqual(t, "import hash", o.ContentHash, im.ContentHash)
		assertEqual(t, "import size", o.Size, im.Size)
		assertEqual(t, "import last done hash", o.LastDoneHash, im.LastDoneHash)
		assertEqual(t, "import note", o.Note, im.Note)
		assertEqual(t, "import queued", o.QueuedAt, utc(im.QueuedAt))
	}
	assertEqual(t, "unprocessed import", s.Imports[1].ProcessedAt, time.Time{})
	assertEqual(t, "processed import", s.Imports[0].ProcessedAt, utc("2026-03-01T08:30:00Z"))

	assertEqual(t, "link count", len(s.ImportLinks), len(src.ImportLinks))
	for i, l := range src.ImportLinks {
		o := s.ImportLinks[i]
		assertEqual(t, "link import", o.ImportID, l.ImportID)
		assertEqual(t, "link document", o.DocumentID, l.DocumentID)
		assertEqual(t, "link relation", string(o.Relation), l.Relation)
		assertEqual(t, "link created", o.CreatedAt, utc(l.CreatedAt))
	}

	wantMeta := map[string]string{}
	for _, e := range src.Meta {
		wantMeta[e.Key] = e.Value
	}
	assertEqual(t, "meta", s.Meta, wantMeta)
	assertEqual(t, "sequences", s.Sequences, src.Sequences)
}

func TestMapTimes(t *testing.T) {
	t.Parallel()

	t.Run("round trip", func(t *testing.T) {
		t.Parallel()
		got := mustMap(t, func(s *Source) {
			s.Initiatives[0].CreatedAt = "2026-03-01T11:00:00.123456789+02:00"
			s.Initiatives[0].ArchivedAt = ""
			s.Imports[0].ProcessedAt = ""
		})
		in := got.Snapshot.Initiatives[0]
		assertEqual(t, "created", in.CreatedAt, time.Date(2026, 3, 1, 9, 0, 0, 123456789, time.UTC))
		assertEqual(t, "location", in.CreatedAt.Location(), time.UTC)
		assertEqual(t, "nanoseconds", got.Snapshot.Initiatives[0].UpdatedAt.Nanosecond(), 123456789)
		assertEqual(t, "archived", in.ArchivedAt, time.Time{})
		assertEqual(t, "processed", got.Snapshot.Imports[0].ProcessedAt, time.Time{})
	})

	cases := []struct {
		name string
		edit func(*Source)
		want []string
	}{
		{"unparseable created", func(s *Source) { s.Tasks[0].CreatedAt = "yesterday" }, []string{"tasks", "id 1", "created_at"}},
		{"empty updated", func(s *Source) { s.Milestones[1].UpdatedAt = "" }, []string{"milestones", "id 2", "updated_at"}},
		{"no zone", func(s *Source) { s.Notes[2].CreatedAt = "2026-03-01T09:00:00" }, []string{"task_notes", "id 3", "created_at"}},
		{"empty queued", func(s *Source) { s.Imports[2].QueuedAt = "" }, []string{"imports", "id 3", "queued_at"}},
		{"bad archived", func(s *Source) { s.Documents[2].ArchivedAt = "soon" }, []string{"documents", "id 3", "archived_at"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := mapSeeded(t, tc.edit)
			if err == nil {
				t.Fatal("Map succeeded")
			}
			for _, part := range tc.want {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error %q does not contain %q", err, part)
				}
			}
		})
	}
}

func TestMapStableIDs(t *testing.T) {
	t.Parallel()

	src := seededSource(t)
	got, err := Map(src, Options{ProjectID: 1})
	if err != nil {
		t.Fatalf("Map: %v", err)
	}
	s := got.Snapshot
	var ids []string
	for _, v := range s.Initiatives {
		ids = append(ids, v.StableID)
	}
	for _, v := range s.Milestones {
		ids = append(ids, v.StableID)
	}
	for _, v := range s.Tasks {
		ids = append(ids, v.StableID)
	}
	for _, v := range s.Notes {
		ids = append(ids, v.StableID)
	}
	for _, v := range s.Documents {
		ids = append(ids, v.StableID)
	}
	assertEqual(t, "id count", len(ids), len(src.Initiatives)+len(src.Milestones)+len(src.Tasks)+len(src.Notes)+len(src.Documents))
	seen := map[string]bool{}
	for _, id := range ids {
		if err := domain.ValidStableID(id); err != nil {
			t.Errorf("stable id: %v", err)
		}
		if seen[id] {
			t.Errorf("stable id %s is not distinct", id)
		}
		seen[id] = true
	}

	counted, err := Map(src, counterOptions())
	if err != nil {
		t.Fatalf("Map: %v", err)
	}
	var want []string
	for i := range ids {
		want = append(want, fmt.Sprintf("0192f3a0-7b1e-7c3d-9a4b-%012x", i+1))
	}
	var order []string
	c := counted.Snapshot
	for _, v := range c.Initiatives {
		order = append(order, v.StableID)
	}
	for _, v := range c.Milestones {
		order = append(order, v.StableID)
	}
	for _, v := range c.Tasks {
		order = append(order, v.StableID)
	}
	for _, v := range c.Notes {
		order = append(order, v.StableID)
	}
	for _, v := range c.Documents {
		order = append(order, v.StableID)
	}
	assertEqual(t, "ascending table and ID order", order, want)
}

func TestMapRejects(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		edit func(*Source)
		want []string
	}{
		{"position 0", func(s *Source) { s.Milestones[0].Position = 0 }, []string{"milestones id 1", "Position"}},
		{"empty title", func(s *Source) { s.Tasks[1].Title = " " }, []string{"tasks id 2", "Title"}},
		{"unknown task status", func(s *Source) { s.Tasks[2].Status = "STUCK" }, []string{"tasks id 3", "STUCK"}},
		{"unknown note kind", func(s *Source) { s.Notes[0].Kind = "MEMO" }, []string{"task_notes id 1", "MEMO"}},
		{"unknown document kind", func(s *Source) { s.Documents[1].Kind = "essay" }, []string{"documents id 2", "essay"}},
		{"dependency to missing milestone", func(s *Source) { s.Dependencies[0].DependsOnID = 99 }, []string{"milestone_dependencies id 2", "99"}},
		{"task to missing milestone", func(s *Source) { s.Tasks[0].MilestoneID = 99 }, []string{"tasks id 1", "milestone 99"}},
		{"note to missing task", func(s *Source) { s.Notes[0].TaskID = 99 }, []string{"task_notes id 1", "task 99"}},
		{"duplicate milestone slug", func(s *Source) { s.Milestones[1].Slug = s.Milestones[0].Slug }, []string{"milestones id 2", "first-steps"}},
		{"duplicate document slug", func(s *Source) { s.Documents[4].Slug = "overall-design" }, []string{"documents id 6", "overall-design"}},
		{"link to missing document", func(s *Source) { s.ImportLinks[0].DocumentID = 99 }, []string{"import_documents id 1", "document 99"}},
		{"milestone to missing initiative", func(s *Source) { s.Milestones[0].InitiativeID = 99 }, []string{"milestones id 1", "initiative 99"}},
		{"origin to missing initiative", func(s *Source) { *s.Documents[3].OriginInitiativeID = 99 }, []string{"documents id 4", "origin initiative 99"}},
		{"duplicate initiative slug", func(s *Source) { s.Initiatives[1].Slug = s.Initiatives[0].Slug }, []string{"initiatives id 3", "reach-parity"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := mapSeeded(t, tc.edit)
			if err == nil {
				t.Fatal("Map succeeded")
			}
			if !reflect.DeepEqual(got, Mapping{}) {
				t.Error("Map returned a non-zero Mapping with an error")
			}
			for _, part := range tc.want {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error %q does not contain %q", err, part)
				}
			}
		})
	}

	t.Run("reports the first twenty", func(t *testing.T) {
		t.Parallel()
		_, err := mapSeeded(t, func(s *Source) {
			for i := range 25 {
				s.Tasks = append(s.Tasks, Task{
					ID: int64(100 + i), MilestoneID: 1, Title: "t", Status: "TODO", Position: 0,
					CreatedAt: "2026-03-01T00:00:00Z", UpdatedAt: "2026-03-01T00:00:00Z",
				})
			}
		})
		if err == nil {
			t.Fatal("Map succeeded")
		}
		lines := strings.Split(err.Error(), "\n")
		assertEqual(t, "reported violations", len(lines), 20)
		if !strings.Contains(lines[0], "tasks id 100") || !strings.Contains(lines[19], "tasks id 119") {
			t.Errorf("not the first twenty: first %q, last %q", lines[0], lines[19])
		}
	})
}

func TestMapWarnings(t *testing.T) {
	t.Parallel()

	got := mustMap(t, nil)
	want := []Warning{{Table: "tasks", ID: 4, Message: "task is IN_PROGRESS in the source; it stays IN_PROGRESS"}}
	assertEqual(t, "warnings", got.Warnings, want)
	assertEqual(t, "status kept", got.Snapshot.Tasks[3].Status, domain.StatusInProgress)
}

func TestMapRefusesCardData(t *testing.T) {
	t.Parallel()

	const prefix = "source holds card data, which this migration does not carry over: "
	cases := []struct {
		name string
		edit func(*Source)
		want string
	}{
		{"cards only", func(s *Source) { s.CardCount = 3 }, "3 card records"},
		{"parent card only", func(s *Source) { s.Initiatives[1].ParentCard = "PROJ-1" }, "initiative 3 has a parent card"},
		{"sprint only", func(s *Source) { s.Initiatives[0].Sprint = "Sprint 4" }, "initiative 1 has a sprint"},
		{"all of them", func(s *Source) {
			s.CardCount = 3
			s.Initiatives[0].ParentCard, s.Initiatives[0].Sprint = "PROJ-1", "Sprint 4"
			s.Initiatives[1].ParentCard, s.Initiatives[1].Sprint = "PROJ-2", "Sprint 5"
		}, "3 card records; initiative 1 has a parent card; initiative 3 has a parent card; initiative 1 has a sprint; initiative 3 has a sprint"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := mapSeeded(t, tc.edit)
			if !errors.Is(err, ErrCardData) {
				t.Fatalf("error = %v, want ErrCardData", err)
			}
			assertEqual(t, "message", err.Error(), prefix+tc.want)
			if !reflect.DeepEqual(got, Mapping{}) {
				t.Error("Map returned a non-zero Mapping")
			}
		})
	}

	t.Run("none", func(t *testing.T) {
		t.Parallel()
		if _, err := mapSeeded(t, nil); errors.Is(err, ErrCardData) {
			t.Errorf("unchanged fixture refused: %v", err)
		}
	})
}
