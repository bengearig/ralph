package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/webhook"
)

func databaseTime(n int) time.Time {
	return time.Date(2025, 6, 7, 8, 9, 10, 111111111+n, time.UTC)
}

// Populate fills an empty store, which must be a store.IdentityStore, with two
// projects whose rows set every column a database copy carries, rows of every
// left-behind table, and deleted rows, so that counters are past the largest
// IDs.
func Populate(t *testing.T, st store.Store) {
	t.Helper()
	ctx := t.Context()
	ids := identityOf(t, st)
	must := func(what string, err error) {
		t.Helper()
		noErr(t, "Populate: "+what, err)
	}

	first, second, gone := newProject(t, st), newProject(t, st), newProject(t, st)
	must("archive project", st.SetProjectArchived(ctx, second.ID, databaseTime(1)))

	newRepository(t, st, first.ID)
	repo := newRepository(t, st, first.ID)
	must("delete repository", st.DeleteRepository(ctx, newRepository(t, st, first.ID).ID))

	initiative := domain.Initiative{ProjectID: first.ID, Slug: "first", Title: "First", Brief: "brief",
		ParentCard: "RAL-0", Sprint: "sprint 1", CreatedAt: databaseTime(2)}
	must("CreateInitiative", st.CreateInitiative(ctx, &initiative))
	must("SetInitiativeGit", st.SetInitiativeGit(ctx, initiative.ID,
		domain.InitiativeGit{Branch: "ralph/initiative/first", BaseCommit: strings.Repeat("d", 40)}))
	oneOff := newInitiative(t, st, first.ID)
	must("SetInitiativeImplicit", st.SetInitiativeImplicit(ctx, oneOff.ID))
	must("SetInitiativeArchived", st.SetInitiativeArchived(ctx, oneOff.ID, databaseTime(3)))
	other := newInitiative(t, st, second.ID)
	must("delete initiative", st.DeleteInitiative(ctx, newInitiative(t, st, first.ID).ID))

	milestone := milestoneValue(initiative.ID, 1)
	milestone.RepositoryID = ptr(repo.ID)
	must("CreateMilestone", st.CreateMilestone(ctx, &milestone))
	must("SetMilestoneGit", st.SetMilestoneGit(ctx, milestone.ID, domain.MilestoneGit{
		Branch: "ralph/a", BaseCommit: strings.Repeat("a", 40), HeadCommit: strings.Repeat("b", 40)}))
	must("SetMilestonePullRequest", st.SetMilestonePullRequest(ctx, milestone.ID,
		domain.PullRequestRecord{Provider: "github", Namespace: "acme", Repository: "ralph", Number: 12}))
	must("SetMilestoneMerged", st.SetMilestoneMerged(ctx, milestone.ID, databaseTime(4)))
	dependent := newMilestone(t, st, initiative.ID, 2)
	setDependencies(t, st, dependent.ID, milestone.ID)
	otherMilestone := newMilestone(t, st, other.ID, 1)
	must("delete milestone", st.DeleteMilestone(ctx, newMilestone(t, st, initiative.ID, 3).ID))

	task := taskValue(milestone.ID, 1)
	task.Status, task.FailureCount, task.BlockedReason = domain.StatusBlocked, 2, "waiting"
	must("CreateTask", st.CreateTask(ctx, &task))
	must("SetTaskCommit", st.SetTaskCommit(ctx, task.ID, strings.Repeat("c", 40)))
	newTask(t, st, milestone.ID, 2)
	newTask(t, st, otherMilestone.ID, 1)
	deletedTask := newTask(t, st, milestone.ID, 3)
	must("DeleteTask", st.DeleteTask(ctx, deletedTask.ID))

	for _, kind := range []domain.NoteKind{domain.NoteSuggestion, domain.NoteKickback} {
		note := domain.TaskNote{TaskID: task.ID, Kind: kind, Body: "note"}
		must("AddTaskNote", st.AddTaskNote(ctx, &note))
	}
	must("DeleteTaskNote", st.DeleteTaskNote(ctx, newNote(t, st, task.ID).ID))

	document := newDocument(t, st, first.ID, &initiative.ID)
	promoted := newDocument(t, st, first.ID, &initiative.ID)
	must("SetDocumentScope", st.SetDocumentScope(ctx, promoted.ID, nil, &initiative.ID, ""))
	must("SetDocumentArchived", st.SetDocumentArchived(ctx, promoted.ID, databaseTime(5)))
	newDocument(t, st, second.ID, nil)
	must("DeleteDocument", st.DeleteDocument(ctx, newDocument(t, st, first.ID, nil).ID))

	done := domain.Import{ProjectID: first.ID, Path: "a.md", Status: domain.ImportDone, Content: "x", ContentHash: "h1",
		Size: 1, LastDoneHash: "h1", Note: "n", QueuedAt: databaseTime(6), ProcessedAt: databaseTime(7)}
	must("CreateImport", st.CreateImport(ctx, &done))
	for project, path := range map[int64]string{first.ID: "b.md", second.ID: "c.md"} {
		pending := domain.Import{ProjectID: project, Path: path, Status: domain.ImportPending, Content: "y", ContentHash: "h2", Size: 1}
		must("CreateImport", st.CreateImport(ctx, &pending))
	}
	must("AddImportLink", st.AddImportLink(ctx, done.ID, document.ID, domain.ImportCreated))
	must("AddImportLink", st.AddImportLink(ctx, done.ID, promoted.ID, domain.ImportDecision))

	source := domain.InitiativeSource{InitiativeID: initiative.ID, Provider: "github", Namespace: "acme", Repository: "ralph",
		IssueNumber: 42, URL: "https://example.test/issues/42", SnapshotHash: "hash", Revision: "rev",
		CheckedAt: databaseTime(8), DriftFlaggedAt: databaseTime(9)}
	must("CreateInitiativeSource", st.CreateInitiativeSource(ctx, &source))

	hook := newWebhook(t, st, first.ID)
	inactive := webhookValue(second.ID)
	inactive.Active, inactive.EventTypes = false, nil
	must("CreateWebhook", st.CreateWebhook(ctx, &inactive))
	must("DeleteWebhook", st.DeleteWebhook(ctx, newWebhook(t, st, first.ID).ID))

	_, err := st.DeleteProject(ctx, gone.ID)
	must("DeleteProject", err)

	// After the deletions, which remove the records of deleted resources.
	for _, card := range []taskmanager.Record{
		{Kind: domain.KindInitiative, EntityID: initiative.ID, Provider: "jira", Key: "RAL-1", URL: "https://example.test/RAL-1",
			ParentKey: "RAL-0", ContentHash: "content", LastError: "boom", AttemptedAt: databaseTime(10), SyncedAt: databaseTime(11)},
		{Kind: domain.KindTask, EntityID: task.ID, Provider: "jira"},
		{Kind: domain.KindTask, EntityID: deletedTask.ID, Provider: "jira", Key: "RAL-2"},
	} {
		must("SaveCard", st.SaveCard(ctx, card))
	}
	must("SaveOriginIDs", st.SaveOriginIDs(ctx, []store.OriginID{
		originID(domain.KindInitiative, initiative.ID, "abc", 4),
		originID(domain.KindTask, deletedTask.ID, "abc", 9),
	}))

	admin, user := newPrincipal(t, ids, true), newPrincipal(t, ids, false)
	disabled := databaseTime(12)
	must("SetPrincipalDisabled", ids.SetPrincipalDisabled(ctx, user.ID, &disabled))
	expires := databaseTime(13)
	own := keyValue(admin.ID)
	own.ExpiresAt = &expires
	must("CreateAPIKey", ids.CreateAPIKey(ctx, &own))
	must("TouchAPIKey", ids.TouchAPIKey(ctx, own.ID, databaseTime(14)))
	issued := keyValue(user.ID)
	issued.CreatedBy = &admin.ID
	must("CreateAPIKey", ids.CreateAPIKey(ctx, &issued))
	must("RevokeAPIKey", ids.RevokeAPIKey(ctx, issued.ID, databaseTime(15), &admin.ID))
	for _, grant := range []domain.Grant{
		{PrincipalID: admin.ID, ProjectID: second.ID, Role: domain.RoleRead},
		{PrincipalID: user.ID, ProjectID: first.ID, Role: domain.RoleWrite, CreatedBy: &admin.ID},
	} {
		must("SetGrant", ids.SetGrant(ctx, &grant))
	}

	// One claim is live at a time, so each job is finished before the next.
	job := func(state taskmanager.JobState) {
		t.Helper()
		j := taskmanager.Job{ProjectID: first.ID, Kind: taskmanager.JobReconcile, RequestedBy: admin.ID,
			Params: taskmanager.JobParams{InitiativeID: initiative.ID, IncludeArchived: true, CreatedAfter: "2025-01-02", Apply: true}}
		must("CreateCardJob", st.CreateCardJob(ctx, &j))
		if state == taskmanager.JobQueued {
			return
		}
		claimed, ok, err := st.ClaimCardJob(ctx, first.ID, databaseTime(16), time.Hour)
		must("ClaimCardJob", err)
		if !ok || claimed.ID != j.ID {
			t.Fatalf("Populate: claimed job %d (%v), want %d", claimed.ID, ok, j.ID)
		}
		if state == taskmanager.JobRunning {
			return
		}
		claimed.State, claimed.FinishedAt = state, databaseTime(17)
		claimed.Report, claimed.Error = json.RawMessage(`{"synced":1}`), "partly failed"
		must("FinishCardJob", st.FinishCardJob(ctx, claimed))
	}
	for _, state := range []taskmanager.JobState{taskmanager.JobDone, taskmanager.JobFailed, taskmanager.JobRunning, taskmanager.JobQueued} {
		job(state)
	}

	for key, value := range map[string]string{store.StoreIDMetaKey: "abc", "note": "café"} {
		_, err := st.SetMetaIfAbsent(ctx, key, value)
		must("SetMetaIfAbsent", err)
	}

	sent := databaseEvent(first.ID, task.ID)
	sent.ActorID = admin.ID
	must("AppendEvent", st.InTx(ctx, func(tx store.Store) error { return tx.AppendEvent(ctx, &sent) }))
	must("CreateDeliveries", st.CreateDeliveries(ctx, []event.Delivery{{EventID: sent.ID, Consumer: "hook"}}))
	must("SetConsumerMark", st.SetConsumerMark(ctx, first.ID, "hook", sent.ID))
	ledger := webhook.Delivery{EventID: sent.ID, SubscriptionID: hook.ID, Attempts: 1}
	must("SaveWebhookDelivery", st.SaveWebhookDelivery(ctx, &ledger))
	must("SaveSyncBase", st.SaveSyncBase(ctx, first.ID, []store.SyncBaseRow{
		{Kind: "task", Key: task.StableID, Content: "c", SyncedAt: databaseTime(18)}}))
	must("EnqueueIndex", st.EnqueueIndex(ctx, first.ID, store.Owner{Kind: domain.KindTask, ID: task.ID}, databaseTime(19)))
	must("ReplaceChunks", st.ReplaceChunks(ctx, store.Owner{Kind: domain.KindTask, ID: task.ID},
		[]store.Chunk{{Text: "text", ContentHash: "h"}}))
	_, err = st.ClaimMilestone(ctx, claimValue(task.MilestoneID, "clone"))
	must("ClaimMilestone", err)
}

func databaseEvent(projectID, taskID int64) event.Event {
	return event.Event{Type: event.TaskUpdated, Version: 1, ProjectID: projectID, Kind: domain.KindTask,
		ResourceID: taskID, Payload: json.RawMessage(`{}`)}
}

// CheckContinuesIDs creates a row in each of store.CounterTables of a store
// restored from d, and requires its ID to follow the highest d records.
func CheckContinuesIDs(t *testing.T, st store.Store, d store.DatabaseSnapshot) {
	t.Helper()
	ctx := t.Context()
	ids := identityOf(t, st)

	p := newProject(t, st)
	repo := newRepository(t, st, p.ID)
	i := newInitiative(t, st, p.ID)
	m := newMilestone(t, st, i.ID, 1)
	task := newTask(t, st, m.ID, 1)
	note := newNote(t, st, task.ID)
	doc := newDocument(t, st, p.ID, nil)
	im := domain.Import{ProjectID: p.ID, Path: "new.md", Status: domain.ImportPending, Content: "c", ContentHash: "h", Size: 1}
	noErr(t, "CreateImport", st.CreateImport(ctx, &im))
	hook := newWebhook(t, st, p.ID)
	principal := newPrincipal(t, ids, false)
	key := keyValue(principal.ID)
	// Unlike any prefix the restored keys can hold.
	key.Prefix = "zzzzzzzz"
	noErr(t, "CreateAPIKey", ids.CreateAPIKey(ctx, &key))
	job := taskmanager.Job{ProjectID: p.ID, Kind: taskmanager.JobSync}
	noErr(t, "CreateCardJob", st.CreateCardJob(ctx, &job))
	e := databaseEvent(p.ID, task.ID)
	noErr(t, "AppendEvent", st.InTx(ctx, func(tx store.Store) error { return tx.AppendEvent(ctx, &e) }))

	got := map[string]int64{
		"projects": p.ID, "principals": principal.ID, "api_keys": key.ID, "repositories": repo.ID, "initiatives": i.ID,
		"milestones": m.ID, "tasks": task.ID, "task_notes": note.ID, "documents": doc.ID, "imports": im.ID,
		"webhook_subscriptions": hook.ID, "card_jobs": job.ID, "events": e.ID,
	}
	for _, table := range store.CounterTables {
		if got[table] != d.Sequences[table]+1 {
			t.Errorf("%s: next ID %d, want %d", table, got[table], d.Sequences[table]+1)
		}
	}
}

// databaseCopy populates one store and returns it with what it holds, and an
// empty one.
func databaseCopy(t *testing.T, f restoreFactory) (source, target restoreWorld, d store.DatabaseSnapshot) {
	t.Helper()
	world := func() restoreWorld {
		target := f(t)
		st, ok := target.Store.(restorable)
		if !ok {
			t.Fatalf("%T is not a store.Restorer", target.Store)
		}
		return restoreWorld{restorable: st, target: target}
	}
	source, target = world(), world()
	Populate(t, source.target.Store)
	d, err := store.ReadDatabase(t.Context(), source)
	noErr(t, "ReadDatabase", err)
	return source, target, d
}

// SameDatabase compares two snapshots field by field.
func SameDatabase(t *testing.T, got, want store.DatabaseSnapshot) {
	t.Helper()
	g, w := reflect.ValueOf(got), reflect.ValueOf(want)
	for i := range w.NumField() {
		if !reflect.DeepEqual(g.Field(i).Interface(), w.Field(i).Interface()) {
			t.Errorf("%s:\n got %+v\nwant %+v", w.Type().Field(i).Name, g.Field(i), w.Field(i))
		}
	}
}

func restoreDatabaseRoundTrip(t *testing.T, f restoreFactory) {
	_, target, d := databaseCopy(t, f)
	v := reflect.ValueOf(d)
	for i := range v.NumField() {
		if v.Field(i).Len() == 0 {
			t.Errorf("the populated store has no %s", v.Type().Field(i).Name)
		}
	}
	before := target.state(t)
	noErr(t, "CheckDatabaseRestore", target.CheckDatabaseRestore(t.Context(), d))
	assertUnchanged(t, target, before)
	noErr(t, "RestoreDatabase", target.RestoreDatabase(t.Context(), d))
	got, err := store.ReadDatabase(t.Context(), target)
	noErr(t, "ReadDatabase", err)
	SameDatabase(t, got, d)
	if diffs := store.DiffDatabases(d, got); len(diffs) != 0 {
		t.Errorf("differences = %v, want none", diffs)
	}
}

func restoreDatabaseContinuesIDs(t *testing.T, f restoreFactory) {
	_, target, d := databaseCopy(t, f)
	noErr(t, "RestoreDatabase", target.RestoreDatabase(t.Context(), d))
	CheckContinuesIDs(t, target.target.Store, d)
}

func restoreDatabaseLeavesTablesEmpty(t *testing.T, f restoreFactory) {
	source, target, d := databaseCopy(t, f)
	noErr(t, "RestoreDatabase", target.RestoreDatabase(t.Context(), d))
	held, copied := source.target.Rows(t), target.target.Rows(t)
	for _, table := range store.LeftBehindTables {
		if held[table] == 0 {
			t.Errorf("the populated store has no row of %s", table)
		}
		if n, ok := copied[table]; !ok || n != 0 {
			t.Errorf("%s holds %d rows after a restore, want none", table, n)
		}
	}
}

func restoreDatabaseReplacesMeta(t *testing.T, f restoreFactory) {
	_, target, d := databaseCopy(t, f)
	ctx := t.Context()
	for _, key := range []string{store.StoreIDMetaKey, "stale"} {
		_, err := target.SetMetaIfAbsent(ctx, key, "old")
		noErr(t, "SetMetaIfAbsent", err)
	}
	noErr(t, "RestoreDatabase", target.RestoreDatabase(ctx, d))
	got, err := target.ListMeta(ctx)
	noErr(t, "ListMeta", err)
	if !reflect.DeepEqual(got, d.Meta) {
		t.Errorf("metadata = %v, want %v", got, d.Meta)
	}
}

func restoreDatabaseRequiresEmptyStore(t *testing.T, f restoreFactory) {
	_, _, d := databaseCopy(t, f)
	seeds := map[string]func(ctx context.Context, t *testing.T, s restoreWorld) error{
		"projects": func(ctx context.Context, _ *testing.T, s restoreWorld) error {
			p := projectValue()
			return s.CreateProject(ctx, &p)
		},
		"principals": func(ctx context.Context, t *testing.T, s restoreWorld) error {
			p := principalValue()
			return identityOf(t, s.target.Store).CreatePrincipal(ctx, &p)
		},
		"cards": func(ctx context.Context, _ *testing.T, s restoreWorld) error {
			return s.SaveCard(ctx, cardValue(missingID))
		},
		"origin_ids": func(ctx context.Context, _ *testing.T, s restoreWorld) error {
			return s.SaveOriginIDs(ctx, []store.OriginID{originID(domain.KindTask, missingID, "abc", 1)})
		},
	}
	for table, seed := range seeds {
		t.Run(table, func(t *testing.T) {
			t.Parallel()
			target := f(t)
			st, ok := target.Store.(restorable)
			if !ok {
				t.Fatalf("%T is not a store.Restorer", target.Store)
			}
			s := restoreWorld{restorable: st, target: target}
			noErr(t, "seed", seed(t.Context(), t, s))
			before := s.state(t)
			want := "target already holds 1 row of " + table
			for _, restore := range []func(context.Context, store.DatabaseSnapshot) error{s.CheckDatabaseRestore, s.RestoreDatabase} {
				err := restore(t.Context(), d)
				if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), want) {
					t.Fatalf("error = %v, want ErrConflict containing %q", err, want)
				}
				assertUnchanged(t, s, before)
			}
		})
	}
}

func restoreDatabaseAtomic(t *testing.T, f restoreFactory) {
	_, target, d := databaseCopy(t, f)
	before := target.state(t)
	broken := d
	broken.CardJobs = append(append([]taskmanager.Job{}, d.CardJobs...), d.CardJobs[0])
	if err := target.RestoreDatabase(t.Context(), broken); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("error = %v, want %v", err, store.ErrConflict)
	}
	assertUnchanged(t, target, before)

	boom := errors.New("boom")
	err := target.InTx(t.Context(), func(tx store.Store) error {
		r, ok := tx.(store.Restorer)
		if !ok {
			return errors.New("a store bound to a transaction is not a Restorer")
		}
		if err := r.RestoreDatabase(t.Context(), d); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("error = %v, want %v", err, boom)
	}
	rows := target.target.Rows(t)
	for _, table := range store.CopiedTables {
		if rows[table] != 0 {
			t.Errorf("%s holds %d rows after a rollback", table, rows[table])
		}
	}
}
