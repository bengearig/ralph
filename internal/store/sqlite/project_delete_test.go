package sqlite

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/webhook"
)

// sharedTables hold rows that belong to no project.
var sharedTables = []string{"api_keys", "principals", "schema_migrations", "store_meta"}

// uncomparedTables are SQLite's own: id counters, which only advance, and the
// internal segments of the full text index, which its integrity check covers.
var uncomparedTables = []string{"chunks_fts", "chunks_fts_config", "chunks_fts_data", "chunks_fts_idx", "sqlite_sequence"}

// dumpTables returns the sorted rows of every comparable table of the schema.
func dumpTables(t *testing.T, s *Store) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, table := range schemaObjects(t, s.db, "table") {
		if slices.Contains(uncomparedTables, table) {
			continue
		}
		rows, err := s.db.QueryContext(t.Context(), `SELECT * FROM "`+table+`"`)
		if err != nil {
			t.Fatal(err)
		}
		columns, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		dump := []string{}
		for rows.Next() {
			values := make([]any, len(columns))
			for i := range values {
				values[i] = new(any)
			}
			if err := rows.Scan(values...); err != nil {
				t.Fatal(err)
			}
			var row strings.Builder
			for i, v := range values {
				fmt.Fprintf(&row, "%s=%v ", columns[i], *v.(*any))
			}
			dump = append(dump, row.String())
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		_ = rows.Close()
		slices.Sort(dump)
		out[table] = dump
	}
	return out
}

// fillProject gives the project a row of every kind that can belong to one.
func fillProject(t *testing.T, s *Store, project domain.Project, principal domain.Principal) {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

	repo := domain.Repository{ProjectID: project.ID, Name: "main", BaseBranch: "main"}
	must(s.CreateRepository(ctx, &repo))

	initiative := domain.Initiative{ProjectID: project.ID, Slug: "plan", Title: "Plan"}
	must(s.CreateInitiative(ctx, &initiative))
	first := domain.Milestone{InitiativeID: initiative.ID, RepositoryID: &repo.ID, Slug: "one", Title: "One", Position: 1}
	must(s.CreateMilestone(ctx, &first))
	second := domain.Milestone{InitiativeID: initiative.ID, Slug: "two", Title: "Two", Position: 2}
	must(s.CreateMilestone(ctx, &second))
	must(s.SetMilestoneDependencies(ctx, second.ID, []int64{first.ID}))
	newTask := func(milestone int64, position int) domain.Task {
		task := domain.Task{MilestoneID: milestone, Title: "Task", Status: domain.StatusTodo, Position: position}
		must(s.CreateTask(ctx, &task))
		return task
	}
	task := newTask(first.ID, 1)
	gone := newTask(first.ID, 2)
	note := domain.TaskNote{TaskID: task.ID, Kind: domain.NoteGeneral, Body: "note"}
	must(s.AddTaskNote(ctx, &note))

	oneOff := domain.Initiative{ProjectID: project.ID, Slug: "one-off", Title: "One-off"}
	must(s.CreateInitiative(ctx, &oneOff))
	must(s.SetInitiativeImplicit(ctx, oneOff.ID))
	hidden := domain.Milestone{InitiativeID: oneOff.ID, Slug: "one-off", Title: "One-off", Position: 1}
	must(s.CreateMilestone(ctx, &hidden))
	oneOffTask := newTask(hidden.ID, 1)

	newDocument := func(initiativeID *int64, slug string) domain.Document {
		d := domain.Document{ProjectID: project.ID, InitiativeID: initiativeID, Kind: domain.DocDesign, Slug: slug, Title: slug}
		must(s.CreateDocument(ctx, &d))
		return d
	}
	wide := newDocument(nil, "wide")
	scoped := newDocument(&initiative.ID, "scoped")
	promoted := newDocument(&initiative.ID, "promoted")
	must(s.SetDocumentScope(ctx, promoted.ID, nil, &initiative.ID, ""))

	imported := domain.Import{
		ProjectID: project.ID, Path: "notes.md", Status: domain.ImportDone, Content: "x", ContentHash: "h", Size: 1,
	}
	must(s.CreateImport(ctx, &imported))
	must(s.AddImportLink(ctx, imported.ID, wide.ID, domain.ImportCreated))
	must(s.CreateInitiativeSource(ctx, &domain.InitiativeSource{
		InitiativeID: initiative.ID, Provider: "github", Namespace: "o", Repository: "r", IssueNumber: 1,
	}))

	owners := []store.Owner{
		{Kind: domain.KindInitiative, ID: initiative.ID},
		{Kind: domain.KindMilestone, ID: first.ID},
		{Kind: domain.KindTask, ID: task.ID},
		{Kind: domain.KindDocument, ID: scoped.ID},
		{Kind: domain.KindDocument, ID: wide.ID},
	}
	for _, owner := range owners {
		must(s.ReplaceChunks(ctx, owner, []store.Chunk{
			{Text: "quokka " + project.Slug, ContentHash: "h", Model: "m", Embedding: []float32{1}},
		}))
		must(s.EnqueueIndex(ctx, project.ID, owner, now))
	}

	hook := webhook.Subscription{ProjectID: project.ID, Name: "hook", URL: "https://example.test", SecretEnv: "S", Active: true}
	must(s.CreateWebhook(ctx, &hook))
	newEvent := func(typ event.Type, kind domain.Kind, id int64) event.Event {
		e := event.Event{
			ProjectID: project.ID, Type: typ, Version: event.Version(typ), Kind: kind, ResourceID: id,
			Payload: json.RawMessage(`{}`), ActorID: principal.ID,
		}
		must(s.AppendEvent(ctx, &e))
		return e
	}
	created := newEvent(event.TaskCreated, domain.KindTask, gone.ID)
	newEvent(event.TaskDeleted, domain.KindTask, gone.ID)
	must(s.SetConsumerMark(ctx, project.ID, "cards", created.ID))
	must(s.CreateDeliveries(ctx, []event.Delivery{{EventID: created.ID, Consumer: "cards"}}))
	must(s.SaveWebhookDelivery(ctx, &webhook.Delivery{EventID: created.ID, SubscriptionID: hook.ID, Attempts: 1}))

	// The card of a deleted task stays until its event is delivered.
	must(s.DeleteTask(ctx, gone.ID))
	cards := map[domain.Kind]int64{domain.KindInitiative: initiative.ID, domain.KindMilestone: first.ID, domain.KindTask: task.ID}
	for kind, id := range cards {
		must(s.SaveCard(ctx, taskmanager.Record{Kind: kind, EntityID: id, Provider: "jira", Key: "K-1"}))
	}
	must(s.SaveCard(ctx, taskmanager.Record{Kind: domain.KindTask, EntityID: gone.ID, Provider: "jira", Key: "K-2"}))

	must(s.SaveSyncBase(ctx, project.ID, []store.SyncBaseRow{{Kind: "task", Key: task.StableID, Content: "x", SyncedAt: now}}))
	resources := map[domain.Kind]int64{
		domain.KindInitiative: initiative.ID, domain.KindMilestone: first.ID, domain.KindTask: oneOffTask.ID,
		domain.KindNote: note.ID, domain.KindDocument: wide.ID,
	}
	for kind, id := range resources {
		must(s.SaveOriginIDs(ctx, []store.OriginID{{Kind: kind, EntityID: id, StoreID: "other", Display: 1}}))
	}
	must(s.CreateCardJob(ctx, &taskmanager.Job{ProjectID: project.ID, Kind: taskmanager.JobSync, RequestedBy: principal.ID}))
	must(s.SetGrant(ctx, &domain.Grant{PrincipalID: principal.ID, ProjectID: project.ID, Role: domain.RoleWrite}))
	_, err := s.ClaimMilestone(ctx, domain.MilestoneClaim{
		MilestoneID: first.ID, Holder: "clone", Host: "laptop", Work: "M-1", PrincipalID: principal.ID,
	})
	must(err)
}

func TestDeleteProjectLeavesNoRowBehind(t *testing.T) {
	t.Parallel()
	s := openStore(t, filepath.Join(t.TempDir(), "ralph.db"))
	ctx := t.Context()
	principal := domain.Principal{Name: "admin", Kind: domain.PrincipalAPIKey, Admin: true}
	if err := s.CreatePrincipal(ctx, &principal); err != nil {
		t.Fatal(err)
	}
	key := domain.APIKey{PrincipalID: principal.ID, Name: "k", Prefix: "aaaaaaaa", Hash: strings.Repeat("0", 64)}
	if err := s.CreateAPIKey(ctx, &key); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetMetaIfAbsent(ctx, store.StoreIDMetaKey, "abc"); err != nil {
		t.Fatal(err)
	}
	newProject := func(slug string) domain.Project {
		p := domain.Project{Slug: slug, Name: slug}
		if err := s.CreateProject(ctx, &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	kept, doomed := newProject("kept"), newProject("doomed")
	// The doomed project's row is left out of the snapshot of what must remain.
	fillProject(t, s, kept, principal)
	before := dumpTables(t, s)
	before["projects"] = slices.DeleteFunc(before["projects"], func(row string) bool {
		return strings.Contains(row, "slug=doomed ")
	})
	fillProject(t, s, doomed, principal)
	full := dumpTables(t, s)
	for _, table := range slices.Sorted(maps.Keys(full)) {
		if table != "projects" && !slices.Contains(sharedTables, table) && len(full[table]) <= len(before[table]) {
			t.Errorf("fillProject puts no row in %s: add one, and see that DeleteProject removes it", table)
		}
	}

	got, err := s.DeleteProject(ctx, doomed.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := store.ProjectContents{
		Repositories: 1, Initiatives: 1, Milestones: 2, Tasks: 2, Notes: 1, Documents: 3,
		Imports: 1, Sources: 1, Cards: 4, CardJobs: 1, Events: 2, Webhooks: 1, Grants: 1,
	}
	if got != want {
		t.Errorf("removed %+v, want %+v", got, want)
	}
	after := dumpTables(t, s)
	for _, table := range slices.Sorted(maps.Keys(after)) {
		if !slices.Equal(after[table], before[table]) {
			t.Errorf("%s after the delete:\n%s\nwant:\n%s", table,
				strings.Join(after[table], "\n"), strings.Join(before[table], "\n"))
		}
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO chunks_fts (chunks_fts, rank) VALUES ('integrity-check', 1)`); err != nil {
		t.Errorf("full text index: %v", err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM chunks_fts WHERE chunks_fts MATCH 'doomed'`); n != 0 {
		t.Errorf("the full text index still matches %d chunks of the deleted project", n)
	}
}
