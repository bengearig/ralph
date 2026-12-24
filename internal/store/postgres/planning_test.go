package postgres

import (
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func testProject(t *testing.T, st store.Store, slug string) domain.Project {
	t.Helper()
	p := domain.Project{Slug: slug, Name: slug}
	if err := st.CreateProject(t.Context(), &p); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	return p
}

func testRepository(t *testing.T, st store.Store, projectID int64, name string) domain.Repository {
	t.Helper()
	r := domain.Repository{ProjectID: projectID, Name: name, BaseBranch: "main"}
	if err := st.CreateRepository(t.Context(), &r); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}
	return r
}

func testInitiative(t *testing.T, st store.Store, projectID int64, slug string) domain.Initiative {
	t.Helper()
	i := domain.Initiative{ProjectID: projectID, Slug: slug, Title: slug}
	if err := st.CreateInitiative(t.Context(), &i); err != nil {
		t.Fatalf("CreateInitiative: %v", err)
	}
	return i
}

func testDocument(projectID int64, slug string) domain.Document {
	return domain.Document{ProjectID: projectID, Kind: domain.DocDesign, Slug: slug, Title: slug}
}

func insert(t *testing.T, s *Store, query string, args ...any) {
	t.Helper()
	if _, err := s.q.Exec(t.Context(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// The store cannot create milestones and tasks yet, so they are inserted.
func insertMilestone(t *testing.T, s *Store, initiativeID int64, repositoryID *int64, slug string) (milestone, task int64) {
	t.Helper()
	if err := s.q.QueryRow(t.Context(),
		`INSERT INTO milestones (stable_id, initiative_id, repository_id, slug, title, position, created_at, updated_at)
		 VALUES ($1, $2, $3, $1, $1, 1, '', '') RETURNING id`,
		slug, initiativeID, repositoryID).Scan(&milestone); err != nil {
		t.Fatal(err)
	}
	if err := s.q.QueryRow(t.Context(),
		`INSERT INTO tasks (stable_id, milestone_id, title, status, position, created_at, updated_at)
		 VALUES ($1, $2, $1, 'TODO', 1, '', '') RETURNING id`, slug, milestone).Scan(&task); err != nil {
		t.Fatal(err)
	}
	return milestone, task
}

func TestDeleteProjectRemovesMilestonesThatNameRepositories(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	ctx := t.Context()

	type filled struct {
		project    domain.Project
		repository domain.Repository
		task       int64
	}
	fill := func(name string) filled {
		p := testProject(t, s, name)
		testRepository(t, s, p.ID, "primary")
		r := testRepository(t, s, p.ID, "other")
		i := testInitiative(t, s, p.ID, "initiative")
		m, task := insertMilestone(t, s, i.ID, &r.ID, name)
		insert(t, s, `INSERT INTO cards (kind, entity_id, provider) VALUES ('milestone', $1, 'jira')`, m)
		insert(t, s, `INSERT INTO origin_ids (kind, entity_id, origin_store_id, origin_display) VALUES ('task', $1, 'abc', 1)`, task)
		return filled{project: p, repository: r, task: task}
	}
	gone, kept := fill("gone"), fill("kept")
	// The records of resources deleted earlier: one an event of the project
	// names and one that nothing does.
	insert(t, s, `INSERT INTO cards (kind, entity_id, provider) VALUES ('task', 900, 'jira'), ('task', 901, 'jira')`)
	insert(t, s, `INSERT INTO events (project_id, type, version, kind, resource_id, payload, created_at)
		VALUES ($1, 'task.deleted', 1, 'task', 900, '{}', '')`, gone.project.ID)

	if err := s.DeleteRepository(ctx, gone.repository.ID); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("deleting a referenced repository: err = %v, want %v", err, store.ErrConflict)
	}
	got, err := s.DeleteProject(ctx, gone.project.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := store.ProjectContents{Repositories: 2, Initiatives: 1, Milestones: 1, Tasks: 1, Cards: 2, Events: 1}
	if got != want {
		t.Errorf("removed %+v, want %+v", got, want)
	}
	for table, rows := range map[string]int{
		"projects": 1, "repositories": 2, "initiatives": 1, "milestones": 1, "tasks": 1,
		"cards": 2, "origin_ids": 1, "events": 0,
	} {
		if n := count(t, s, `SELECT COUNT(*) FROM `+table); n != rows {
			t.Errorf("%s holds %d rows, want %d", table, n, rows)
		}
	}
	if n := count(t, s, `SELECT COUNT(*) FROM tasks WHERE id = $1`, kept.task); n != 1 {
		t.Error("the other project lost its task")
	}
}

func TestDeletesRemoveOriginIDs(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	ctx := t.Context()
	p := testProject(t, s, "origins")
	i := testInitiative(t, s, p.ID, "initiative")
	_, task := insertMilestone(t, s, i.ID, nil, "milestone")
	inside := testDocument(p.ID, "inside")
	inside.InitiativeID = &i.ID
	wide := testDocument(p.ID, "wide")
	for _, d := range []*domain.Document{&inside, &wide} {
		if err := s.CreateDocument(ctx, d); err != nil {
			t.Fatal(err)
		}
		insert(t, s, `INSERT INTO origin_ids (kind, entity_id, origin_store_id, origin_display) VALUES ('document', $1, 'abc', 1)`, d.ID)
	}
	insert(t, s, `INSERT INTO origin_ids (kind, entity_id, origin_store_id, origin_display)
		VALUES ('initiative', $1, 'abc', 1), ('task', $2, 'abc', 1)`, i.ID, task)

	if err := s.DeleteInitiative(ctx, i.ID); err != nil {
		t.Fatal(err)
	}
	if n := count(t, s, `SELECT COUNT(*) FROM origin_ids`); n != 1 {
		t.Errorf("%d origin rows after deleting the initiative, want the project-wide document's", n)
	}
	if err := s.DeleteDocument(ctx, wide.ID); err != nil {
		t.Fatal(err)
	}
	if n := count(t, s, `SELECT COUNT(*) FROM origin_ids`); n != 0 {
		t.Errorf("%d origin rows after deleting the document", n)
	}
}

func TestFailedWritesLeaveTheTransactionUsable(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	ctx := t.Context()
	p := testProject(t, s, "taken")
	first := testRepository(t, s, p.ID, "taken")
	doc := testDocument(p.ID, "taken")
	if err := s.CreateDocument(ctx, &doc); err != nil {
		t.Fatal(err)
	}
	testInitiative(t, s, p.ID, "taken")

	err := s.InTx(ctx, func(tx store.Store) error {
		conflicts := map[string]func() error{
			"project": func() error {
				return tx.CreateProject(ctx, &domain.Project{Slug: "taken", Name: "n"})
			},
			// A primary one clears the previous flag before the insert fails.
			"repository": func() error {
				return tx.CreateRepository(ctx, &domain.Repository{ProjectID: p.ID, Name: "taken", BaseBranch: "main", Primary: true})
			},
			"initiative": func() error {
				return tx.CreateInitiative(ctx, &domain.Initiative{ProjectID: p.ID, Slug: "taken", Title: "t"})
			},
			"document": func() error {
				d := testDocument(p.ID, "taken")
				return tx.CreateDocument(ctx, &d)
			},
		}
		for name, create := range conflicts {
			if err := create(); !errors.Is(err, store.ErrConflict) {
				t.Errorf("%s: err = %v, want %v", name, err, store.ErrConflict)
			}
		}
		retried := testDocument(p.ID, "taken-2")
		return tx.CreateDocument(ctx, &retried)
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetRepository(ctx, first.ID)
	if err != nil || !got.Primary {
		t.Errorf("repository = %+v, %v; want it still primary", got, err)
	}
	docs, err := s.ListDocuments(ctx, store.DocumentFilter{ProjectID: p.ID})
	if err != nil || len(docs) != 2 {
		t.Errorf("documents = %d, %v; want the first and the retried one", len(docs), err)
	}
}

func TestTextPostgresCannotHold(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	ctx := t.Context()
	p := testProject(t, s, "text")
	r := testRepository(t, s, p.ID, "repo")
	d := testDocument(p.ID, "doc")
	if err := s.CreateDocument(ctx, &d); err != nil {
		t.Fatal(err)
	}

	for name, bad := range map[string]string{"nul": "secret\x00value", "encoding": "secret\xffvalue"} {
		err := s.InTx(ctx, func(tx store.Store) error {
			editedProject, editedRepository, editedDocument := p, r, d
			editedProject.Name, editedRepository.RemoteURL, editedDocument.Body = bad, bad, bad
			newDocument := testDocument(p.ID, "new")
			newDocument.Title = bad
			_, metaErr := tx.SetMetaIfAbsent(ctx, "key", bad)
			_, keyErr := tx.SetMetaIfAbsent(ctx, bad, "value")
			writes := map[string]error{
				"CreateProject":    tx.CreateProject(ctx, &domain.Project{Slug: "new", Name: bad}),
				"UpdateProject":    tx.UpdateProject(ctx, &editedProject),
				"CreateRepository": tx.CreateRepository(ctx, &domain.Repository{ProjectID: p.ID, Name: bad, BaseBranch: "main"}),
				"UpdateRepository": tx.UpdateRepository(ctx, &editedRepository),
				"CreateInitiative": tx.CreateInitiative(ctx, &domain.Initiative{ProjectID: p.ID, Slug: "new", Title: "t", Brief: bad}),
				"CreateDocument":   tx.CreateDocument(ctx, &newDocument),
				"UpdateDocument":   tx.UpdateDocument(ctx, &editedDocument),
				"meta value":       metaErr,
				"meta key":         keyErr,
			}
			for write, err := range writes {
				if !errors.Is(err, domain.ErrInvalid) {
					t.Errorf("%s, %s: err = %v, want %v", name, write, err, domain.ErrInvalid)
				} else if strings.Contains(err.Error(), "secret") {
					t.Errorf("%s, %s: err %q quotes the value", name, write, err)
				}
			}

			_, err := tx.GetProjectBySlug(ctx, bad)
			if !errors.Is(err, store.ErrNotFound) {
				t.Errorf("%s, GetProjectBySlug: err = %v", name, err)
			}
			if _, err := tx.GetMeta(ctx, bad); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("%s, GetMeta: err = %v", name, err)
			}
			docs, err := tx.ListDocuments(ctx, store.DocumentFilter{ProjectID: p.ID, Kind: domain.DocKind(bad)})
			if err != nil || len(docs) != 0 {
				t.Errorf("%s, ListDocuments = %v, %v", name, docs, err)
			}
			// The transaction was not aborted.
			_, err = tx.GetProject(ctx, p.ID)
			return err
		})
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
