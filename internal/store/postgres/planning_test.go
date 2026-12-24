package postgres

import (
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/webhook"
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

func testMilestone(t *testing.T, st store.Store, initiativeID int64, repositoryID *int64, slug string) domain.Milestone {
	t.Helper()
	m := domain.Milestone{InitiativeID: initiativeID, RepositoryID: repositoryID, Slug: slug, Title: slug, Position: 1}
	if err := st.CreateMilestone(t.Context(), &m); err != nil {
		t.Fatalf("CreateMilestone: %v", err)
	}
	return m
}

func testTask(t *testing.T, st store.Store, milestoneID int64) domain.Task {
	t.Helper()
	task := domain.Task{MilestoneID: milestoneID, Title: "task", Status: domain.StatusTodo, Position: 1}
	if err := st.CreateTask(t.Context(), &task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	return task
}

func testNote(t *testing.T, st store.Store, taskID int64) domain.TaskNote {
	t.Helper()
	n := domain.TaskNote{TaskID: taskID, Kind: domain.NoteGeneral, Body: "note"}
	if err := st.AddTaskNote(t.Context(), &n); err != nil {
		t.Fatalf("AddTaskNote: %v", err)
	}
	return n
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
		m := testMilestone(t, s, i.ID, &r.ID, name)
		task := testTask(t, s, m.ID).ID
		insert(t, s, `INSERT INTO cards (kind, entity_id, provider) VALUES ('milestone', $1, 'jira')`, m.ID)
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
	task := testTask(t, s, testMilestone(t, s, i.ID, nil, "milestone").ID).ID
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

func TestDeletesRemoveOriginIDsBelowAnInitiative(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	ctx := t.Context()
	p := testProject(t, s, "origins")
	i := testInitiative(t, s, p.ID, "initiative")
	origin := func(kind domain.Kind, id int64) {
		insert(t, s, `INSERT INTO origin_ids (kind, entity_id, origin_store_id, origin_display) VALUES ($1, $2, 'abc', 1)`,
			string(kind), id)
	}
	tree := func(slug string) (milestone, task, note int64) {
		m := testMilestone(t, s, i.ID, nil, slug)
		tk := testTask(t, s, m.ID)
		n := testNote(t, s, tk.ID)
		origin(domain.KindMilestone, m.ID)
		origin(domain.KindTask, tk.ID)
		origin(domain.KindNote, n.ID)
		return m.ID, tk.ID, n.ID
	}
	milestone, _, _ := tree("first")
	_, task, _ := tree("second")
	_, _, note := tree("third")

	steps := []struct {
		name   string
		delete func() error
		left   int
	}{
		{"milestone", func() error { return s.DeleteMilestone(ctx, milestone) }, 6},
		{"task", func() error { return s.DeleteTask(ctx, task) }, 4},
		{"note", func() error { return s.DeleteTaskNote(ctx, note) }, 3},
	}
	for _, step := range steps {
		if err := step.delete(); err != nil {
			t.Fatalf("deleting the %s: %v", step.name, err)
		}
		if n := count(t, s, `SELECT COUNT(*) FROM origin_ids`); n != step.left {
			t.Errorf("%d origin rows after deleting the %s, want %d", n, step.name, step.left)
		}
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
	i := testInitiative(t, s, p.ID, "taken")
	other := testInitiative(t, s, p.ID, "other")
	testMilestone(t, s, i.ID, nil, "taken")
	moved := testMilestone(t, s, other.ID, nil, "taken")
	task := testTask(t, s, moved.ID)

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
		conflicts["milestone"] = func() error {
			return tx.CreateMilestone(ctx, &domain.Milestone{InitiativeID: i.ID, Slug: "taken", Title: "t", Position: 1})
		}
		conflicts["moved milestone"] = func() error { return tx.SetMilestoneInitiative(ctx, moved.ID, i.ID) }
		conflicts["renamed initiative"] = func() error {
			renamed := other
			renamed.Slug = "taken"
			return tx.UpdateInitiative(ctx, &renamed)
		}
		for name, create := range conflicts {
			if err := create(); !errors.Is(err, store.ErrConflict) {
				t.Errorf("%s: err = %v, want %v", name, err, store.ErrConflict)
			}
		}
		missing := map[string]func() error{
			"task": func() error {
				return tx.CreateTask(ctx, &domain.Task{MilestoneID: 987654, Title: "t", Status: domain.StatusTodo, Position: 1})
			},
			"note": func() error {
				return tx.AddTaskNote(ctx, &domain.TaskNote{TaskID: 987654, Kind: domain.NoteGeneral, Body: "b"})
			},
			"moved note": func() error {
				n := testNote(t, tx, task.ID)
				n.TaskID = 987654
				return tx.UpdateTaskNote(ctx, &n)
			},
		}
		for name, write := range missing {
			if err := write(); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("%s: err = %v, want %v", name, err, store.ErrNotFound)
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

	i := testInitiative(t, s, p.ID, "initiative")
	m := testMilestone(t, s, i.ID, nil, "milestone")
	task := testTask(t, s, m.ID)
	note := testNote(t, s, task.ID)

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
			editedInitiative, editedMilestone, editedTask, editedNote := i, m, task, note
			editedInitiative.Brief, editedMilestone.Description, editedTask.Description, editedNote.Body = bad, bad, bad, bad
			newMilestone := domain.Milestone{InitiativeID: i.ID, Slug: "new", Title: bad, Position: 1}
			newTask := domain.Task{MilestoneID: m.ID, Title: bad, Status: domain.StatusTodo, Position: 1}
			maps.Copy(writes, map[string]error{
				"UpdateInitiative":        tx.UpdateInitiative(ctx, &editedInitiative),
				"SetInitiativeGit":        tx.SetInitiativeGit(ctx, i.ID, domain.InitiativeGit{Branch: bad}),
				"CreateMilestone":         tx.CreateMilestone(ctx, &newMilestone),
				"UpdateMilestone":         tx.UpdateMilestone(ctx, &editedMilestone),
				"SetMilestoneGit":         tx.SetMilestoneGit(ctx, m.ID, domain.MilestoneGit{Branch: bad}),
				"SetMilestonePullRequest": tx.SetMilestonePullRequest(ctx, m.ID, domain.PullRequestRecord{Provider: bad}),
				"CreateTask":              tx.CreateTask(ctx, &newTask),
				"UpdateTask":              tx.UpdateTask(ctx, &editedTask),
				"AddTaskNote":             tx.AddTaskNote(ctx, &domain.TaskNote{TaskID: task.ID, Kind: domain.NoteGeneral, Body: bad}),
				"UpdateTaskNote":          tx.UpdateTaskNote(ctx, &editedNote),
				"AppendEvent": tx.AppendEvent(ctx, &event.Event{
					ProjectID: p.ID, Type: event.Types()[0], Kind: domain.Kind(bad), Payload: []byte(`{}`),
				}),
				"CreateWebhook": tx.CreateWebhook(ctx, &webhook.Subscription{ProjectID: p.ID, Name: "hook", URL: bad, SecretEnv: "ENV"}),
			})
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
			tasks, err := tx.ListTasks(ctx, store.TaskFilter{ProjectID: p.ID, Statuses: []domain.Status{domain.Status(bad)}})
			if err != nil || len(tasks) != 0 {
				t.Errorf("%s, ListTasks = %v, %v", name, tasks, err)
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
