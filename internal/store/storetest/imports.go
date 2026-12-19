package storetest

import (
	"slices"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

var importTime = time.Date(2030, 4, 5, 6, 7, 8, 123456789, time.UTC)

func importValue(projectID int64) domain.Import {
	n := unique("import")
	return domain.Import{
		ProjectID:    projectID,
		Path:         "docs/" + n + ".md",
		Status:       domain.ImportPending,
		Content:      "Content of " + n,
		ContentHash:  "hash-" + n,
		Size:         int64(len(n)),
		LastDoneHash: "done-" + n,
		Note:         "Note of " + n,
		QueuedAt:     importTime,
	}
}

func newImport(t *testing.T, st store.Store, projectID int64) domain.Import {
	t.Helper()
	im := importValue(projectID)
	noErr(t, "CreateImport", st.CreateImport(t.Context(), &im))
	return im
}

func newImportAt(t *testing.T, st store.Store, projectID int64, path string, status domain.ImportStatus) domain.Import {
	t.Helper()
	im := importValue(projectID)
	im.Path, im.Status = path, status
	noErr(t, "CreateImport", st.CreateImport(t.Context(), &im))
	return im
}

func listImports(t *testing.T, st store.Store, projectID int64, statuses ...domain.ImportStatus) []domain.Import {
	t.Helper()
	list, err := st.ListImports(t.Context(), projectID, statuses)
	noErr(t, "ListImports", err)
	if list == nil {
		t.Fatal("ListImports returned a nil slice")
	}
	return list
}

func importPaths(items []domain.Import) []string {
	out := make([]string, len(items))
	for i, im := range items {
		out[i] = im.Path
	}
	return out
}

func importLinks(t *testing.T, st store.Store, importID int64) []domain.ImportLink {
	t.Helper()
	list, err := st.ListImportLinks(t.Context(), importID)
	noErr(t, "ListImportLinks", err)
	if list == nil {
		t.Fatal("ListImportLinks returned a nil slice")
	}
	return list
}

var importCases = []Case{
	{
		Name:   "create-assigns-an-id-and-keeps-the-project",
		Covers: []string{"CreateImport", "GetImportByPath"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			im := importValue(p.ID)
			im.ProcessedAt = importTime.Add(time.Hour)
			noErr(t, "CreateImport", st.CreateImport(t.Context(), &im))
			if im.ID <= 0 || im.ProjectID != p.ID {
				t.Fatalf("created import ID %d, project %d; want a positive ID and project %d", im.ID, im.ProjectID, p.ID)
			}
			got, err := st.GetImportByPath(t.Context(), p.ID, im.Path)
			noErr(t, "GetImportByPath", err)
			sameValue(t, "import", got, im)
		},
	},
	{
		Name:   "create-sets-the-queued-time-when-unset",
		Covers: []string{"CreateImport", "GetImportByPath"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			im := importValue(p.ID)
			im.QueuedAt = time.Time{}
			noErr(t, "CreateImport", st.CreateImport(t.Context(), &im))
			if im.QueuedAt.IsZero() || im.QueuedAt.Location() != time.UTC {
				t.Fatalf("QueuedAt = %v, want a UTC time from the store clock", im.QueuedAt)
			}
			got, err := st.GetImportByPath(t.Context(), p.ID, im.Path)
			noErr(t, "GetImportByPath", err)
			sameValue(t, "import", got, im)
		},
	},
	{
		Name:   "get-returns-a-zero-processed-time",
		Covers: []string{"CreateImport", "GetImportByPath"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			im := newImport(t, st, p.ID)
			got, err := st.GetImportByPath(t.Context(), p.ID, im.Path)
			noErr(t, "GetImportByPath", err)
			if !got.ProcessedAt.IsZero() {
				t.Fatalf("ProcessedAt = %v, want the zero time", got.ProcessedAt)
			}
			sameValue(t, "import", got, im)
		},
	},
	{
		Name:   "create-rejects-an-invalid-import-and-writes-nothing",
		Covers: []string{"CreateImport", "ListImports"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			for name, mutate := range map[string]func(*domain.Import){
				"path":   func(im *domain.Import) { im.Path = "../a.md" },
				"status": func(im *domain.Import) { im.Status = "queued" },
				"empty":  func(im *domain.Import) { im.Status = "" },
			} {
				im := importValue(p.ID)
				mutate(&im)
				wantErr(t, "CreateImport "+name, st.CreateImport(t.Context(), &im), domain.ErrInvalid)
			}
			if n := len(listImports(t, st, p.ID)); n != 0 {
				t.Fatalf("%d imports after rejected creates, want 0", n)
			}
		},
	},
	{
		Name:   "create-needs-an-existing-project",
		Covers: []string{"CreateImport"},
		Run: func(t *testing.T, st store.Store) {
			missing := importValue(987654)
			wantErr(t, "CreateImport", st.CreateImport(t.Context(), &missing), store.ErrNotFound)
			none := importValue(0)
			wantErr(t, "CreateImport without a project", st.CreateImport(t.Context(), &none), store.ErrNotFound)
		},
	},
	{
		Name:   "a-path-is-unique-within-a-project",
		Covers: []string{"CreateImport", "GetImportByPath"},
		Run: func(t *testing.T, st store.Store) {
			first, second := newProject(t, st), newProject(t, st)
			im := newImport(t, st, first.ID)
			dup := importValue(first.ID)
			dup.Path = im.Path
			wantErr(t, "CreateImport", st.CreateImport(t.Context(), &dup), store.ErrConflict)
			other := importValue(second.ID)
			other.Path = im.Path
			noErr(t, "CreateImport in another project", st.CreateImport(t.Context(), &other))
			if other.ID == im.ID {
				t.Fatalf("imports of two projects share ID %d", im.ID)
			}
			got, err := st.GetImportByPath(t.Context(), second.ID, im.Path)
			noErr(t, "GetImportByPath", err)
			if got.ID != other.ID {
				t.Fatalf("GetImportByPath found import %d, want %d", got.ID, other.ID)
			}
		},
	},
	{
		Name:   "get-a-missing-path-gives-not-found",
		Covers: []string{"GetImportByPath"},
		Run: func(t *testing.T, st store.Store) {
			p, other := newProject(t, st), newProject(t, st)
			im := newImport(t, st, other.ID)
			_, err := st.GetImportByPath(t.Context(), p.ID, im.Path)
			wantErr(t, "GetImportByPath in another project", err, store.ErrNotFound)
			_, err = st.GetImportByPath(t.Context(), p.ID, "absent.md")
			wantErr(t, "GetImportByPath", err, store.ErrNotFound)
		},
	},
	{
		Name:   "update-writes-every-column-but-the-identity",
		Covers: []string{"CreateImport", "UpdateImport", "GetImportByPath"},
		Run: func(t *testing.T, st store.Store) {
			p, other := newProject(t, st), newProject(t, st)
			im := newImport(t, st, p.ID)
			want := im
			want.Status = domain.ImportDone
			want.Content = "new content"
			want.ContentHash = "new-hash"
			want.Size = 4242
			want.LastDoneHash = "new-hash"
			want.Note = "processed"
			want.QueuedAt = importTime.Add(time.Minute)
			want.ProcessedAt = importTime.Add(2 * time.Minute)

			change := want
			change.ProjectID, change.Path = other.ID, "elsewhere.md"
			noErr(t, "UpdateImport", st.UpdateImport(t.Context(), &change))

			got, err := st.GetImportByPath(t.Context(), p.ID, im.Path)
			noErr(t, "GetImportByPath", err)
			sameValue(t, "import", got, want)
			if n := len(listImports(t, st, other.ID)); n != 0 {
				t.Fatalf("%d imports in the other project, want 0", n)
			}

			want.ProcessedAt = time.Time{}
			noErr(t, "UpdateImport clearing the time", st.UpdateImport(t.Context(), &want))
			got, err = st.GetImportByPath(t.Context(), p.ID, im.Path)
			noErr(t, "GetImportByPath", err)
			sameValue(t, "import", got, want)
		},
	},
	{
		Name:   "update-rejects-an-unknown-status",
		Covers: []string{"CreateImport", "UpdateImport", "GetImportByPath"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			im := newImport(t, st, p.ID)
			bad := im
			bad.Status = "queued"
			wantErr(t, "UpdateImport", st.UpdateImport(t.Context(), &bad), domain.ErrInvalid)
			got, err := st.GetImportByPath(t.Context(), p.ID, im.Path)
			noErr(t, "GetImportByPath", err)
			sameValue(t, "import", got, im)
		},
	},
	{
		Name:   "update-a-missing-import-gives-not-found",
		Covers: []string{"UpdateImport"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			im := importValue(p.ID)
			im.ID = 987654
			wantErr(t, "UpdateImport", st.UpdateImport(t.Context(), &im), store.ErrNotFound)
		},
	},
	{
		Name:   "list-needs-a-project",
		Covers: []string{"ListImports"},
		Run: func(t *testing.T, st store.Store) {
			_, err := st.ListImports(t.Context(), 0, nil)
			wantErr(t, "ListImports", err, domain.ErrInvalid)
		},
	},
	{
		Name:   "list-is-project-scoped-and-ordered-by-path",
		Covers: []string{"CreateImport", "ListImports"},
		Run: func(t *testing.T, st store.Store) {
			p, other := newProject(t, st), newProject(t, st)
			for _, path := range []string{"b.md", "docs/a.md", "a.md", "a b.md"} {
				newImportAt(t, st, p.ID, path, domain.ImportPending)
			}
			newImportAt(t, st, other.ID, "aa.md", domain.ImportPending)
			got := importPaths(listImports(t, st, p.ID))
			want := []string{"a b.md", "a.md", "b.md", "docs/a.md"}
			if !slices.Equal(got, want) {
				t.Fatalf("paths = %q, want %q", got, want)
			}
			if got := importPaths(listImports(t, st, other.ID)); !slices.Equal(got, []string{"aa.md"}) {
				t.Fatalf("other project paths = %q, want [aa.md]", got)
			}
		},
	},
	{
		Name:   "list-filters-by-status",
		Covers: []string{"CreateImport", "ListImports"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			newImportAt(t, st, p.ID, "a.md", domain.ImportPending)
			newImportAt(t, st, p.ID, "b.md", domain.ImportDone)
			newImportAt(t, st, p.ID, "c.md", domain.ImportSkipped)
			newImportAt(t, st, p.ID, "d.md", domain.ImportDone)
			for name, c := range map[string]struct {
				statuses []domain.ImportStatus
				want     []string
			}{
				"none":     {nil, []string{"a.md", "b.md", "c.md", "d.md"}},
				"one":      {[]domain.ImportStatus{domain.ImportDone}, []string{"b.md", "d.md"}},
				"several":  {[]domain.ImportStatus{domain.ImportSkipped, domain.ImportPending}, []string{"a.md", "c.md"}},
				"no match": {[]domain.ImportStatus{domain.ImportDeferred}, []string{}},
			} {
				got := importPaths(listImports(t, st, p.ID, c.statuses...))
				if !slices.Equal(got, c.want) {
					t.Errorf("%s: paths = %q, want %q", name, got, c.want)
				}
			}
		},
	},
	{
		Name:   "adding-a-link-twice-keeps-one",
		Covers: []string{"CreateImport", "CreateDocument", "AddImportLink", "ListImportLinks"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			im := newImport(t, st, p.ID)
			doc := newDocument(t, st, p.ID, nil)
			noErr(t, "AddImportLink", st.AddImportLink(t.Context(), im.ID, doc.ID, domain.ImportCreated))
			first := importLinks(t, st, im.ID)
			noErr(t, "AddImportLink again", st.AddImportLink(t.Context(), im.ID, doc.ID, domain.ImportCreated))
			second := importLinks(t, st, im.ID)
			if len(second) != 1 || second[0].DocumentID != doc.ID || second[0].Relation != domain.ImportCreated {
				t.Fatalf("links = %+v, want one created link to document %d", second, doc.ID)
			}
			sameValue(t, "link", second[0], first[0])
			if second[0].CreatedAt.IsZero() || second[0].CreatedAt.Location() != time.UTC {
				t.Fatalf("link CreatedAt = %v, want a UTC time", second[0].CreatedAt)
			}
		},
	},
	{
		Name:   "a-link-needs-a-document-of-the-same-project",
		Covers: []string{"CreateImport", "CreateDocument", "AddImportLink", "ListImportLinks"},
		Run: func(t *testing.T, st store.Store) {
			p, other := newProject(t, st), newProject(t, st)
			im := newImport(t, st, p.ID)
			foreign := newDocument(t, st, other.ID, nil)
			wantErr(t, "AddImportLink", st.AddImportLink(t.Context(), im.ID, foreign.ID, domain.ImportCreated), domain.ErrInvalid)
			if n := len(importLinks(t, st, im.ID)); n != 0 {
				t.Fatalf("%d links after a rejected link, want 0", n)
			}
		},
	},
	{
		Name:   "a-link-needs-an-existing-import-and-document",
		Covers: []string{"CreateImport", "CreateDocument", "AddImportLink"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			im := newImport(t, st, p.ID)
			doc := newDocument(t, st, p.ID, nil)
			wantErr(t, "unknown import", st.AddImportLink(t.Context(), 987654, doc.ID, domain.ImportCreated), store.ErrNotFound)
			wantErr(t, "unknown document", st.AddImportLink(t.Context(), im.ID, 987654, domain.ImportCreated), store.ErrNotFound)
		},
	},
	{
		Name:   "a-link-needs-a-known-relation",
		Covers: []string{"CreateImport", "CreateDocument", "AddImportLink", "ListImportLinks"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			im := newImport(t, st, p.ID)
			doc := newDocument(t, st, p.ID, nil)
			wantErr(t, "AddImportLink", st.AddImportLink(t.Context(), im.ID, doc.ID, "mentioned"), domain.ErrInvalid)
			if n := len(importLinks(t, st, im.ID)); n != 0 {
				t.Fatalf("%d links after a rejected link, want 0", n)
			}
		},
	},
	{
		Name:   "links-list-in-a-stable-order-and-relations-coexist",
		Covers: []string{"CreateImport", "CreateDocument", "AddImportLink", "ListImportLinks"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			im := newImport(t, st, p.ID)
			other := newImport(t, st, p.ID)
			a, b := newDocument(t, st, p.ID, nil), newDocument(t, st, p.ID, nil)
			for _, l := range []struct {
				doc int64
				rel domain.ImportRelation
			}{
				{b.ID, domain.ImportDecision}, {a.ID, domain.ImportUpdated}, {a.ID, domain.ImportCreated},
				{a.ID, domain.ImportDecision}, {b.ID, domain.ImportCreated},
			} {
				noErr(t, "AddImportLink", st.AddImportLink(t.Context(), im.ID, l.doc, l.rel))
			}
			noErr(t, "AddImportLink", st.AddImportLink(t.Context(), other.ID, a.ID, domain.ImportCreated))

			got := importLinks(t, st, im.ID)
			if len(got) != 5 {
				t.Fatalf("%d links, want 5: %+v", len(got), got)
			}
			sorted := slices.IsSortedFunc(got, func(x, y domain.ImportLink) int {
				if c := x.CreatedAt.Compare(y.CreatedAt); c != 0 {
					return c
				}
				if x.DocumentID != y.DocumentID {
					return int(x.DocumentID - y.DocumentID)
				}
				switch {
				case x.Relation < y.Relation:
					return -1
				case x.Relation > y.Relation:
					return 1
				}
				return 0
			})
			if !sorted {
				t.Fatalf("links are not ordered by creation time, document ID, relation: %+v", got)
			}
			var relations []domain.ImportRelation
			for _, l := range got {
				if l.DocumentID == a.ID {
					relations = append(relations, l.Relation)
				}
			}
			slices.Sort(relations)
			want := []domain.ImportRelation{domain.ImportCreated, domain.ImportDecision, domain.ImportUpdated}
			if !slices.Equal(relations, want) {
				t.Fatalf("relations of one document = %v, want %v", relations, want)
			}
			if again := importLinks(t, st, im.ID); !slices.Equal(again, got) {
				t.Fatalf("second listing = %+v, want %+v", again, got)
			}
			if n := len(importLinks(t, st, other.ID)); n != 1 {
				t.Fatalf("%d links on the other import, want 1", n)
			}
		},
	},
	{
		Name:   "deleting-a-document-removes-its-links-but-not-the-import",
		Covers: []string{"CreateImport", "CreateDocument", "AddImportLink", "ListImportLinks", "DeleteDocument", "GetImportByPath"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			im := newImport(t, st, p.ID)
			gone, keep := newDocument(t, st, p.ID, nil), newDocument(t, st, p.ID, nil)
			noErr(t, "AddImportLink", st.AddImportLink(t.Context(), im.ID, gone.ID, domain.ImportCreated))
			noErr(t, "AddImportLink", st.AddImportLink(t.Context(), im.ID, gone.ID, domain.ImportDecision))
			noErr(t, "AddImportLink", st.AddImportLink(t.Context(), im.ID, keep.ID, domain.ImportUpdated))
			noErr(t, "DeleteDocument", st.DeleteDocument(t.Context(), gone.ID))
			links := importLinks(t, st, im.ID)
			if len(links) != 1 || links[0].DocumentID != keep.ID {
				t.Fatalf("links = %+v, want only the link to document %d", links, keep.ID)
			}
			_, err := st.GetImportByPath(t.Context(), p.ID, im.Path)
			noErr(t, "GetImportByPath", err)
		},
	},
	{
		Name:   "deleting-an-initiative-removes-links-to-its-documents",
		Covers: []string{"CreateImport", "CreateDocument", "AddImportLink", "ListImportLinks", "DeleteInitiative", "GetImportByPath"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			in := newInitiative(t, st, p.ID)
			im := newImport(t, st, p.ID)
			doc := newDocument(t, st, p.ID, &in.ID)
			noErr(t, "AddImportLink", st.AddImportLink(t.Context(), im.ID, doc.ID, domain.ImportCreated))
			noErr(t, "DeleteInitiative", st.DeleteInitiative(t.Context(), in.ID))
			if n := len(importLinks(t, st, im.ID)); n != 0 {
				t.Fatalf("%d links after the initiative delete, want 0", n)
			}
			_, err := st.GetImportByPath(t.Context(), p.ID, im.Path)
			noErr(t, "GetImportByPath", err)
		},
	},
	{
		Name:   "a-rolled-back-transaction-leaves-no-import-or-link",
		Covers: []string{"InTx", "CreateImport", "CreateDocument", "AddImportLink", "ListImports", "ListImportLinks"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			kept := newImport(t, st, p.ID)
			doc := newDocument(t, st, p.ID, nil)
			var created domain.Import
			err := st.InTx(t.Context(), func(tx store.Store) error {
				created = importValue(p.ID)
				if err := tx.CreateImport(t.Context(), &created); err != nil {
					return err
				}
				if err := tx.AddImportLink(t.Context(), created.ID, doc.ID, domain.ImportCreated); err != nil {
					return err
				}
				if err := tx.AddImportLink(t.Context(), kept.ID, doc.ID, domain.ImportUpdated); err != nil {
					return err
				}
				return errSentinel
			})
			wantErr(t, "InTx", err, errSentinel)
			if got := importPaths(listImports(t, st, p.ID)); !slices.Equal(got, []string{kept.Path}) {
				t.Fatalf("paths after the rollback = %q, want [%s]", got, kept.Path)
			}
			if n := len(importLinks(t, st, created.ID)); n != 0 {
				t.Fatalf("%d links of the rolled back import, want 0", n)
			}
			if n := len(importLinks(t, st, kept.ID)); n != 0 {
				t.Fatalf("%d links of the kept import, want 0", n)
			}
		},
	},
}
