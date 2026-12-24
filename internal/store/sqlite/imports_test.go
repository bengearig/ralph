package sqlite

import (
	"database/sql"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store/sqlmigrate"
)

func TestMigrationsIncludeImports(t *testing.T) {
	t.Parallel()

	t.Run("fresh database", func(t *testing.T) {
		t.Parallel()
		s := openStore(t, filepath.Join(t.TempDir(), "ralph.db"))
		tables := schemaObjects(t, s.db, "table")
		for _, want := range []string{"imports", "import_documents"} {
			if !slices.Contains(tables, want) {
				t.Errorf("tables %v lack %s", tables, want)
			}
		}
		var unique int
		if err := s.db.QueryRowContext(t.Context(),
			`SELECT COUNT(*) FROM pragma_index_list('imports') WHERE "unique" = 1 AND origin = 'u'`).Scan(&unique); err != nil || unique != 1 {
			t.Fatalf("unique indexes on imports = %d, err %v; want 1", unique, err)
		}
		var cols []string
		rows, err := s.db.QueryContext(t.Context(),
			`SELECT name FROM pragma_index_info((SELECT name FROM pragma_index_list('imports') WHERE origin = 'u'))`)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				t.Fatal(err)
			}
			cols = append(cols, c)
		}
		if !slices.Equal(cols, []string{"project_id", "path"}) {
			t.Errorf("unique index columns = %v, want [project_id path]", cols)
		}
	})

	t.Run("upgrade from the previous schema keeps existing data", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "ralph.db")
		old, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
		if err != nil {
			t.Fatal(err)
		}
		ms, err := sqlmigrate.Load(migrationFS)
		if err != nil {
			t.Fatal(err)
		}
		const last = 2
		if len(ms) <= last || ms[last].Name != "0003_imports.sql" {
			t.Fatalf("migration %d is not 0003_imports.sql", last+1)
		}
		stmts := []string{`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`}
		for _, m := range ms[:last] {
			stmts = append(stmts, m.SQL,
				`INSERT INTO schema_migrations VALUES (`+strconv.Itoa(m.Version)+`, '`+m.Name+`', '2026-01-01T00:00:00Z')`)
		}
		stmts = append(stmts,
			`INSERT INTO projects (stable_id, slug, name, created_at, updated_at) VALUES ('s', 'kept', 'Kept', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
			`INSERT INTO documents (stable_id, project_id, kind, slug, title, body, created_at, updated_at)
			 VALUES ('d', 1, 'design', 'doc', 'Doc', 'Body', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`)
		for _, stmt := range stmts {
			if _, err := old.ExecContext(t.Context(), stmt); err != nil {
				t.Fatal(err)
			}
		}
		if err := old.Close(); err != nil {
			t.Fatal(err)
		}

		s := openStore(t, path)
		p, err := s.GetProjectBySlug(t.Context(), "kept")
		if err != nil {
			t.Fatalf("project after upgrade: %v", err)
		}
		docs, err := s.GetDocument(t.Context(), 1)
		if err != nil || docs.Slug != "doc" {
			t.Fatalf("document after upgrade: %+v, err %v", docs, err)
		}
		if !slices.Contains(schemaObjects(t, s.db, "table"), "imports") {
			t.Fatal("upgrade did not create imports")
		}
		im := domain.Import{ProjectID: p.ID, Path: "a.md", Status: domain.ImportPending, Content: "c", ContentHash: "h", Size: 1}
		if err := s.CreateImport(t.Context(), &im); err != nil {
			t.Fatal(err)
		}
		if err := s.AddImportLink(t.Context(), im.ID, docs.ID, domain.ImportCreated); err != nil {
			t.Fatal(err)
		}
		if links, err := s.ListImportLinks(t.Context(), im.ID); err != nil || len(links) != 1 {
			t.Fatalf("links after upgrade: %+v, err %v", links, err)
		}
	})
}

func TestProjectDeleteRemovesImportsAndLinks(t *testing.T) {
	t.Parallel()
	s, p, _ := planningFixture(t)
	doc := domain.Document{ProjectID: p.ID, Kind: domain.DocDesign, Slug: "d", Title: "D"}
	if err := s.CreateDocument(t.Context(), &doc); err != nil {
		t.Fatal(err)
	}
	im := domain.Import{ProjectID: p.ID, Path: "a.md", Status: domain.ImportPending, Content: "c", ContentHash: "h", Size: 1}
	if err := s.CreateImport(t.Context(), &im); err != nil {
		t.Fatal(err)
	}
	if err := s.AddImportLink(t.Context(), im.ID, doc.ID, domain.ImportCreated); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(t.Context(), `DELETE FROM projects WHERE id = ?`, p.ID); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"imports", "import_documents"} {
		if n := countRows(t, s, `SELECT COUNT(*) FROM `+table); n != 0 {
			t.Errorf("%d rows remain in %s after the project delete", n, table)
		}
	}
}

func TestImportQueuedTimeIsStoredAsUTCText(t *testing.T) {
	t.Parallel()
	s, p, _ := planningFixture(t)
	im := domain.Import{ProjectID: p.ID, Path: "a.md", Status: domain.ImportPending, Content: "c", ContentHash: "h", Size: 1}
	if err := s.CreateImport(t.Context(), &im); err != nil {
		t.Fatal(err)
	}
	var queued, processed string
	if err := s.db.QueryRowContext(t.Context(), `SELECT queued_at, processed_at FROM imports WHERE id = ?`, im.ID).Scan(&queued, &processed); err != nil {
		t.Fatal(err)
	}
	if queued != formatTime(im.QueuedAt) || processed != "" {
		t.Errorf("stored queued_at %q, processed_at %q; want %q and an empty string", queued, processed, formatTime(im.QueuedAt))
	}
}
