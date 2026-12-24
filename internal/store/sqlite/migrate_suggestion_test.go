package sqlite

import (
	"io/fs"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store/sqlmigrate"
)

const suggestionMigration = "0020_suggestion_notes.sql"

// migrationsBefore holds the real migrations that come before the named one.
func migrationsBefore(t *testing.T, name string) fstest.MapFS {
	t.Helper()
	ms, err := sqlmigrate.Load(migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	fsys := fstest.MapFS{}
	for _, m := range ms {
		if m.Name == name {
			return fsys
		}
		body, err := fs.ReadFile(migrationFS, sqlmigrate.Dir+"/"+m.Name)
		if err != nil {
			t.Fatal(err)
		}
		fsys[sqlmigrate.Dir+"/"+m.Name] = &fstest.MapFile{Data: body}
	}
	t.Fatalf("no migration %s", name)
	return nil
}

func TestMigrationAddsSuggestionNotes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name          string
		added, delete int
	}{
		{"no note was ever added", 0, 0},
		{"every note was deleted", 2, 2},
		{"the newest notes were deleted", 4, 2},
		{"notes kept", 3, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "ralph.db")
			old, err := openWith(ctx, path, migrationsBefore(t, suggestionMigration), func() time.Time { return backupClock }, WithoutSync())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = old.Close() })
			exec := func(s *Store, query string, args ...any) {
				t.Helper()
				if _, err := s.db.ExecContext(ctx, query, args...); err != nil {
					t.Fatalf("%s: %v", query, err)
				}
			}
			const at = "2026-01-02T03:04:05Z"
			exec(old, `INSERT INTO projects (id, stable_id, slug, name, created_at, updated_at) VALUES (1, 'p', 'p', 'P', ?1, ?1)`, at)
			exec(old, `INSERT INTO initiatives (id, stable_id, project_id, slug, title, created_at, updated_at) VALUES (1, 'i', 1, 'i', 'I', ?1, ?1)`, at)
			exec(old, `INSERT INTO milestones (id, stable_id, initiative_id, slug, title, position, created_at, updated_at) VALUES (1, 'm', 1, 'm', 'M', 1, ?1, ?1)`, at)
			exec(old, `INSERT INTO tasks (id, stable_id, milestone_id, title, status, position, created_at, updated_at) VALUES (1, 't', 1, 'T', 'TODO', 1, ?1, ?1)`, at)

			kinds := []domain.NoteKind{domain.NoteGeneral, domain.NoteKickback, domain.NoteIteration}
			for i := range c.added {
				n := domain.TaskNote{TaskID: 1, Kind: kinds[i%len(kinds)], Body: "body\nof a note"}
				if err := old.AddTaskNote(ctx, &n); err != nil {
					t.Fatal(err)
				}
			}
			exec(old, `DELETE FROM task_notes WHERE id > ?`, c.added-c.delete)
			before, err := old.ListTaskNotes(ctx, 1)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := old.db.ExecContext(ctx, `INSERT INTO task_notes (stable_id, task_id, kind, body, created_at) VALUES ('x', 1, 'SUGGESTION', 'b', ?)`, at); err == nil {
				t.Fatal("the previous schema takes a SUGGESTION note, so this does not test the upgrade")
			}
			if err := old.Close(); err != nil {
				t.Fatal(err)
			}

			s := openStore(t, path)
			after, err := s.ListTaskNotes(ctx, 1)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(after, before) {
				t.Errorf("notes after = %+v, want %+v", after, before)
			}
			n := domain.TaskNote{TaskID: 1, Kind: domain.NoteSuggestion, Body: "try this"}
			if err := s.AddTaskNote(ctx, &n); err != nil {
				t.Fatal(err)
			}
			if n.ID != int64(c.added)+1 {
				t.Errorf("next note ID = %d, want %d", n.ID, c.added+1)
			}
			if got, err := s.GetTaskNote(ctx, n.ID); err != nil || got.Kind != domain.NoteSuggestion {
				t.Errorf("note = %+v, %v", got, err)
			}
			if _, err := s.db.ExecContext(ctx, `INSERT INTO task_notes (stable_id, task_id, kind, body, created_at) VALUES ('y', 1, 'MEMO', 'b', ?)`, at); err == nil {
				t.Error("the kind CHECK is gone")
			}
			if _, err := s.db.ExecContext(ctx, `INSERT INTO task_notes (stable_id, task_id, kind, body, created_at) VALUES ('z', 99, 'NOTE', 'b', ?)`, at); err == nil {
				t.Error("the task foreign key is gone")
			}
			if !slices.Contains(schemaObjects(t, s.db, "index"), "task_notes_by_task") {
				t.Error("task_notes_by_task is gone")
			}
			if slices.Contains(schemaObjects(t, s.db, "table"), "task_notes_new") {
				t.Error("task_notes_new is left behind")
			}
			if got := countRows(t, s, `SELECT COUNT(*) FROM sqlite_sequence WHERE name LIKE 'task_notes%'`); got != 1 {
				t.Errorf("%d note sequences, want 1", got)
			}
			if got := countRows(t, s, `SELECT COUNT(*) FROM pragma_foreign_key_check`); got != 0 {
				t.Errorf("%d foreign key violations", got)
			}
			exec(s, `DELETE FROM tasks WHERE id = 1`)
			if got := countRows(t, s, `SELECT COUNT(*) FROM task_notes`); got != 0 {
				t.Errorf("%d notes outlive their task", got)
			}
		})
	}
}
