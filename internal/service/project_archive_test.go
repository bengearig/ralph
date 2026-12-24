package service

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/issuetracker/fake"
	_ "github.com/bengearig/ralph/internal/pr/github"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/webhook"
)

// planWorld is a project with one of everything a service call can name.
type planWorld struct {
	svc                        *Service
	tracker                    *fake.Tracker
	issue                      issuetracker.Issue
	initiative, milestone      int64
	task, note, oneOff         int64
	initiativeDoc, projectDoc  int64
	promotedDoc, secondaryRepo int64
}

func newPlanWorld(t *testing.T, svc *Service) planWorld {
	t.Helper()
	ctx := t.Context()
	ref := issuetracker.Ref{Provider: "fake", Namespace: "acme", Repository: "widgets", Number: 7}
	w := planWorld{svc: svc, tracker: fake.New(), issue: issuetracker.Issue{Ref: ref, Title: "Issue", Body: "text", Revision: "r1"}}
	w.tracker.Set(ref, w.issue)

	sourced, err := svc.CreateInitiativeFromIssue(ctx, w.issue)
	mustCreate(t, err)
	w.initiative = idOf(t, domain.KindInitiative, sourced.ID)
	m, err := svc.CreateMilestone(ctx, MilestoneInput{InitiativeID: w.initiative, Title: "Milestone"})
	mustCreate(t, err)
	w.milestone = idOf(t, domain.KindMilestone, m.ID)
	task, err := svc.CreateTask(ctx, TaskInput{MilestoneID: w.milestone, Title: "Task", Description: "d", AcceptanceCriteria: "a"})
	mustCreate(t, err)
	w.task = idOf(t, domain.KindTask, task.ID)
	_, err = svc.AddTaskNote(ctx, w.task, domain.NoteGeneral, "note")
	mustCreate(t, err)
	notes, err := svc.store.ListTaskNotes(ctx, w.task)
	mustCreate(t, err)
	w.note = notes[0].ID
	oneOff, err := svc.CreateOneOff(ctx, OneOffInput{Title: "One-off"})
	mustCreate(t, err)
	w.oneOff = idOf(t, domain.KindTask, oneOff.ID)

	doc := func(initiative int64, slug string) int64 {
		v, err := svc.CreateDocument(ctx, DocumentInput{InitiativeID: initiative, Kind: domain.DocDesign, Title: slug, Slug: slug, Body: "widget body"})
		mustCreate(t, err)
		return idOf(t, domain.KindDocument, v.ID)
	}
	w.initiativeDoc, w.projectDoc, w.promotedDoc = doc(w.initiative, "scoped"), doc(0, "wide"), doc(w.initiative, "promoted")
	_, err = svc.PromoteDocument(ctx, w.promotedDoc, "")
	mustCreate(t, err)

	mustCreate(t, svc.RecordMilestoneGit(ctx, w.milestone, domain.MilestoneGit{Branch: "ralph/m"}))
	mustCreate(t, svc.RecordMilestonePullRequest(ctx, w.milestone,
		domain.PullRequestRecord{Provider: "github", Namespace: "acme", Repository: "widgets", Number: 3}))
	_, err = svc.QueueImports(ctx, []ImportFile{{Path: "notes.md", Content: "# Notes"}}, nil)
	mustCreate(t, err)
	_, err = svc.AddWebhook(ctx, AddWebhookInput{Name: "hook", URL: "https://example.com/hook", SecretEnv: "SECRET"})
	mustCreate(t, err)
	repo, err := svc.AddRepository(ctx, RepositoryInput{Name: "secondary"})
	mustCreate(t, err)
	w.secondaryRepo = idOf(t, domain.KindRepository, repo.ID)
	return w
}

func ignore[T any](_ T, err error) error { return err }

// projectWrites calls every method that an archived project refuses, with
// arguments that are otherwise acceptable.
var projectWrites = map[string]func(context.Context, planWorld) error{
	"InTx": func(ctx context.Context, w planWorld) error {
		return w.svc.InTx(ctx, func(*Service) error { return errors.New("the function ran") })
	},
	"CheckProjectWritable": func(ctx context.Context, w planWorld) error { return w.svc.CheckProjectWritable(ctx) },
	"CheckInitiativeWritable": func(ctx context.Context, w planWorld) error {
		return w.svc.CheckInitiativeWritable(ctx, w.initiative)
	},
	"CheckMilestoneWritable": func(ctx context.Context, w planWorld) error {
		return w.svc.CheckMilestoneWritable(ctx, w.milestone)
	},
	"ApplyPlan": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ApplyPlan(ctx, PlanApply{}))
	},
	"CreateInitiative": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.CreateInitiative(ctx, InitiativeInput{Title: "New"}))
	},
	"UpdateInitiative": func(ctx context.Context, w planWorld) error {
		title := "Renamed"
		return ignore(w.svc.UpdateInitiative(ctx, w.initiative, InitiativePatch{Title: &title}))
	},
	"ArchiveInitiative": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ArchiveInitiative(ctx, w.initiative, DocumentChoice{All: true}))
	},
	"UnarchiveInitiative": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.UnarchiveInitiative(ctx, w.initiative))
	},
	"CreateMilestone": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.CreateMilestone(ctx, MilestoneInput{InitiativeID: w.initiative, Title: "New"}))
	},
	"UpdateMilestone": func(ctx context.Context, w planWorld) error {
		title := "Renamed"
		return ignore(w.svc.UpdateMilestone(ctx, w.milestone, MilestonePatch{Title: &title}))
	},
	"CreateTask": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.CreateTask(ctx, TaskInput{MilestoneID: w.milestone, Title: "New"}))
	},
	"ImportTask": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ImportTask(ctx, ImportTaskInput{
			MilestoneID: w.milestone, Title: "New", Status: domain.StatusProposed, Reason: "moved",
		}))
	},
	"CreateOneOff": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.CreateOneOff(ctx, OneOffInput{Title: "New"}))
	},
	"ConvertOneOff": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ConvertOneOff(ctx, w.oneOff, ConvertInput{}))
	},
	"UpdateTask": func(ctx context.Context, w planWorld) error {
		title := "Renamed"
		return ignore(w.svc.UpdateTask(ctx, w.task, TaskPatch{Title: &title}))
	},
	"SetTaskStatus": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.SetTaskStatus(ctx, w.task, domain.StatusTodo, ""))
	},
	"AddTaskNote": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.AddTaskNote(ctx, w.task, domain.NoteGeneral, "more"))
	},
	"ReopenTask": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ReopenTask(ctx, w.task, "lost"))
	},
	"CreateDocument": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.CreateDocument(ctx, DocumentInput{Kind: domain.DocDesign, Title: "New"}))
	},
	"UpdateDocument": func(ctx context.Context, w planWorld) error {
		title := "Renamed"
		return ignore(w.svc.UpdateDocument(ctx, w.projectDoc, DocumentPatch{Title: &title}))
	},
	"ArchiveDocument": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ArchiveDocument(ctx, w.projectDoc))
	},
	"UnarchiveDocument": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.UnarchiveDocument(ctx, w.projectDoc))
	},
	"PromoteDocument": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.PromoteDocument(ctx, w.initiativeDoc, ""))
	},
	"ReturnDocument": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ReturnDocument(ctx, w.promotedDoc, ""))
	},
	"PreviewDelete": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.PreviewDelete(ctx, domain.KindTask, w.task, false))
	},
	"DeleteInitiative": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.DeleteInitiative(ctx, w.initiative, true))
	},
	"DeleteMilestone": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.DeleteMilestone(ctx, w.milestone, true))
	},
	"DeleteTask": func(ctx context.Context, w planWorld) error { return ignore(w.svc.DeleteTask(ctx, w.task, true)) },
	"DeleteDocument": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.DeleteDocument(ctx, w.projectDoc))
	},
	"DeleteNote": func(ctx context.Context, w planWorld) error { return ignore(w.svc.DeleteNote(ctx, w.note)) },
	"RecordMilestoneGit": func(ctx context.Context, w planWorld) error {
		return w.svc.RecordMilestoneGit(ctx, w.milestone, domain.MilestoneGit{Branch: "other"})
	},
	"RecordMilestoneHead": func(ctx context.Context, w planWorld) error {
		return w.svc.RecordMilestoneHead(ctx, w.milestone, strings.Repeat("a", 40))
	},
	"RecordInitiativeGit": func(ctx context.Context, w planWorld) error {
		return w.svc.RecordInitiativeGit(ctx, w.initiative,
			domain.InitiativeGit{Branch: "ralph/i", BaseCommit: strings.Repeat("a", 40)})
	},
	"ClearInitiativeGit": func(ctx context.Context, w planWorld) error {
		return w.svc.ClearInitiativeGit(ctx, w.initiative)
	},
	"RecordTaskCommit": func(ctx context.Context, w planWorld) error {
		return w.svc.RecordTaskCommit(ctx, w.task, strings.Repeat("a", 40))
	},
	"RecordMilestonePullRequest": func(ctx context.Context, w planWorld) error {
		return w.svc.RecordMilestonePullRequest(ctx, w.milestone,
			domain.PullRequestRecord{Provider: "github", Namespace: "acme", Repository: "widgets", Number: 4})
	},
	"ClearMilestonePullRequest": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ClearMilestonePullRequest(ctx, w.milestone))
	},
	"ApplyDriftResolution": func(ctx context.Context, w planWorld) error {
		return w.svc.ApplyDriftResolution(ctx, w.milestone, DriftResolution{
			Expected: domain.MilestoneGit{Branch: "ralph/m"},
			Record:   &domain.MilestoneGit{Branch: "other"},
		})
	},
	"RecordMilestoneMerged": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.RecordMilestoneMerged(ctx, w.milestone, time.Now()))
	},
	"ClaimMilestone": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ClaimMilestone(ctx, w.milestone, ClaimInput{Holder: "clone", Host: "laptop"}))
	},
	"ReleaseClaim": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ReleaseClaim(ctx, w.milestone, "clone"))
	},
	"ForceReleaseClaim": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ForceReleaseClaim(ctx, w.milestone))
	},
	"QueueImports": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.QueueImports(ctx, []ImportFile{{Path: "new.md", Content: "new"}}, nil))
	},
	"ResolveImport": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ResolveImport(ctx, "notes.md", domain.ImportDone, "", nil))
	},
	"ImportAsNew": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ImportAsNew(ctx, []ImportFile{{Path: "new.md", Content: "new"}}, AsNewOptions{Kind: domain.DocNote}))
	},
	"CreateInitiativeFromIssue": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.CreateInitiativeFromIssue(ctx, w.issue))
	},
	"CreateOneOffFromIssue": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.CreateOneOffFromIssue(ctx, w.issue))
	},
	"CheckSource": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.CheckSource(ctx, w.initiative, w.tracker, time.Now()))
	},
	"AcceptSource": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.AcceptSource(ctx, w.initiative, w.tracker, time.Now()))
	},
	"RefreshSource": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.RefreshSource(ctx, w.initiative, w.tracker, time.Now()))
	},
	"RefreshSourceKeepingBrief": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.RefreshSourceKeepingBrief(ctx, w.initiative, w.tracker, time.Now()))
	},
	"QueueCardSync": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.QueueCardSync(ctx, CardSyncInput{}))
	},
	"QueueCardReconcile": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.QueueCardReconcile(ctx, CardReconcileInput{}))
	},
	"AddWebhook": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.AddWebhook(ctx, AddWebhookInput{Name: "new", URL: "https://example.com", SecretEnv: "SECRET"}))
	},
	"RemoveWebhook": func(ctx context.Context, w planWorld) error { return w.svc.RemoveWebhook(ctx, "hook") },
	"SetWebhookActive": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.SetWebhookActive(ctx, "hook", false))
	},
	"RetryWebhookDelivery": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.RetryWebhookDelivery(ctx, "hook", 1))
	},
	"PingWebhook": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.PingWebhook(ctx, "hook", webhook.NewSender(),
			func(string) (string, bool) { return "secret", true }))
	},
}

// projectAllowed calls every other method: the reads, and the writes that an
// archived project still takes.
var projectAllowed = map[string]func(context.Context, planWorld) error{
	"Store":        func(_ context.Context, w planWorld) error { w.svc.Store(); return nil },
	"WithImplicit": func(_ context.Context, w planWorld) error { w.svc.WithImplicit(); return nil },
	"CheckReceive": func(_ context.Context, w planWorld) error { return w.svc.CheckReceive(false) },
	"GetProject":   func(ctx context.Context, w planWorld) error { return ignore(w.svc.GetProject(ctx)) },
	"ListEvents":   func(ctx context.Context, w planWorld) error { return ignore(w.svc.ListEvents(ctx, event.Filter{})) },
	"GetEvent": func(ctx context.Context, w planWorld) error {
		events, err := w.svc.store.ListEvents(ctx, w.svc.projectID, event.Filter{Limit: 1})
		if err != nil {
			return err
		}
		return ignore(w.svc.GetEvent(ctx, events[0].ID))
	},
	"IndexStatus": func(ctx context.Context, w planWorld) error { return ignore(w.svc.IndexStatus(ctx)) },
	"GetInitiative": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.GetInitiative(ctx, w.initiative))
	},
	"ListInitiatives": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ListInitiatives(ctx, ListOptions{}))
	},
	"GetMilestone": func(ctx context.Context, w planWorld) error { return ignore(w.svc.GetMilestone(ctx, w.milestone)) },
	"ListMilestones": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ListMilestones(ctx, w.initiative, ListOptions{}))
	},
	"GetTask":   func(ctx context.Context, w planWorld) error { return ignore(w.svc.GetTask(ctx, w.task)) },
	"ListTasks": func(ctx context.Context, w planWorld) error { return ignore(w.svc.ListTasks(ctx, TaskFilter{})) },
	"ListOneOffTasks": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ListOneOffTasks(ctx, ListOptions{}))
	},
	"NextTask": func(ctx context.Context, w planWorld) error { return ignore(w.svc.NextTask(ctx, w.milestone)) },
	"GetDocument": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.GetDocument(ctx, w.projectDoc))
	},
	"ListDocuments": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ListDocuments(ctx, DocumentFilter{}))
	},
	"Status": func(ctx context.Context, w planWorld) error { return ignore(w.svc.Status(ctx, 0, ListOptions{})) },
	"Search": func(ctx context.Context, w planWorld) error {
		v, err := w.svc.Search(ctx, SearchInput{Query: "widget"})
		if err == nil && len(v.Hits) == 0 {
			return errors.New("no result")
		}
		return err
	},
	"Reindex": func(ctx context.Context, w planWorld) error { return ignore(w.svc.Reindex(ctx, true, nil)) },
	"QueueReindex": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.QueueReindex(ctx))
	},
	"ListImports": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ListImports(ctx, nil))
	},
	"GetImport":    func(ctx context.Context, w planWorld) error { return ignore(w.svc.GetImport(ctx, "notes.md")) },
	"ListWebhooks": func(ctx context.Context, w planWorld) error { return ignore(w.svc.ListWebhooks(ctx)) },
	"ListWebhookDeliveries": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ListWebhookDeliveries(ctx, "hook", false, 0))
	},
	"ListWebhookDeliveriesFrom": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ListWebhookDeliveriesFrom(ctx, "hook", false, 1, 0))
	},
	"WebhookByName": func(ctx context.Context, w planWorld) error { return ignore(w.svc.WebhookByName(ctx, "hook")) },
	"GetSource": func(ctx context.Context, w planWorld) error {
		_, _, err := w.svc.GetSource(ctx, w.initiative)
		return err
	},
	"SourceInitiatives": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.SourceInitiatives(ctx, ListOptions{}))
	},
	"SourceOneOffs": func(ctx context.Context, w planWorld) error { return ignore(w.svc.SourceOneOffs(ctx)) },
	"ResolveSource": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ResolveSource(ctx, domain.FormatID(domain.KindInitiative, w.initiative)))
	},
	"ResolveWork": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ResolveWork(ctx, domain.FormatID(domain.KindMilestone, w.milestone)))
	},
	"WorkOf": func(ctx context.Context, w planWorld) error { return ignore(w.svc.WorkOf(ctx, w.milestone)) },
	"WorkMilestone": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.WorkMilestone(ctx, w.milestone))
	},
	"WorkMilestones": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.WorkMilestones(ctx, w.initiative, ListOptions{}))
	},
	"WorkTasks": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.WorkTasks(ctx, TaskFilter{MilestoneID: w.milestone}))
	},
	"MilestoneRepository": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.MilestoneRepository(ctx, w.milestone))
	},
	"InitiativeGit": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.InitiativeGit(ctx, w.initiative))
	},
	"MilestoneInitiativeGit": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.MilestoneInitiativeGit(ctx, w.milestone))
	},
	"InitiativeOf": func(ctx context.Context, w planWorld) error {
		events, err := w.svc.store.ListEvents(ctx, w.svc.projectID, event.Filter{Limit: 1})
		if err != nil {
			return err
		}
		_, _, err = w.svc.InitiativeOf(ctx, events[0])
		return err
	},
	"IssueFullyMerged": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.IssueFullyMerged(ctx, w.issue.Ref))
	},
	"StatusComment": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.StatusComment(ctx, w.initiative))
	},
	"PullRequestLink": func(ctx context.Context, w planWorld) error {
		_, _, err := w.svc.PullRequestLink(ctx, w.milestone)
		return err
	},
	"ListCardJobs": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ListCardJobs(ctx, 0, 0))
	},
	"GetCardJob": func(ctx context.Context, w planWorld) error {
		job := taskmanager.Job{ProjectID: w.svc.projectID, Kind: taskmanager.JobSync}
		if err := w.svc.store.CreateCardJob(ctx, &job); err != nil {
			return err
		}
		return ignore(w.svc.GetCardJob(ctx, job.ID))
	},
	"InAnotherProject": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.InAnotherProject(ctx, domain.KindTask, w.task))
	},
	"ListClaims": func(ctx context.Context, w planWorld) error { return ignore(w.svc.ListClaims(ctx)) },
	"ListCardRecords": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ListCardRecords(ctx, ""))
	},
	"ResourceCardRecords": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.ResourceCardRecords(ctx, domain.KindTask, w.task))
	},
	"CardKey": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.CardKey(ctx, domain.KindTask, w.task))
	},
	"CardRequest": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.CardRequest(ctx, domain.KindTask, w.task))
	},
	"StoreID": func(ctx context.Context, w planWorld) error {
		_, _, err := w.svc.StoreID(ctx, false)
		return err
	},
	"AddRepository": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.AddRepository(ctx, RepositoryInput{Name: "third"}))
	},
	"BindRepository": func(ctx context.Context, w planWorld) error {
		_, _, err := w.svc.BindRepository(ctx, BindInput{Name: "bound", RemoteURL: "https://example.com/o/r", MayChange: true})
		return err
	},
	"UpdateRepository": func(ctx context.Context, w planWorld) error {
		branch := "trunk"
		return ignore(w.svc.UpdateRepository(ctx, w.secondaryRepo, RepositoryPatch{BaseBranch: &branch}))
	},
	"SetPrimaryRepository": func(ctx context.Context, w planWorld) error {
		return ignore(w.svc.SetPrimaryRepository(ctx, w.secondaryRepo))
	},
	"RemoveRepository": func(ctx context.Context, w planWorld) error {
		v, err := w.svc.AddRepository(ctx, RepositoryInput{Name: "removed"})
		if err != nil {
			return err
		}
		id, err := domain.ParseID(domain.KindRepository, v.ID)
		if err != nil {
			return err
		}
		return w.svc.RemoveRepository(ctx, id)
	},
}

// projectRows is everything of a project's plan that a refused write must leave
// as it was.
func projectRows(t *testing.T, svc *Service) []any {
	t.Helper()
	ctx, st, pid := t.Context(), svc.store, svc.projectID
	initiatives, err := st.ListInitiatives(ctx, store.InitiativeFilter{ProjectID: pid})
	mustCreate(t, err)
	milestones, err := st.ListMilestones(ctx, store.MilestoneFilter{ProjectID: pid})
	mustCreate(t, err)
	tasks, err := st.ListTasks(ctx, store.TaskFilter{ProjectID: pid})
	mustCreate(t, err)
	var notes []domain.TaskNote
	for _, task := range tasks {
		ns, err := st.ListTaskNotes(ctx, task.ID)
		mustCreate(t, err)
		notes = append(notes, ns...)
	}
	documents, err := st.ListDocuments(ctx, store.DocumentFilter{ProjectID: pid})
	mustCreate(t, err)
	imports, err := st.ListImports(ctx, pid, nil)
	mustCreate(t, err)
	sources, err := st.ListInitiativeSources(ctx, pid)
	mustCreate(t, err)
	webhooks, err := st.ListWebhooks(ctx, pid, false)
	mustCreate(t, err)
	events, err := st.ListEvents(ctx, pid, event.Filter{})
	mustCreate(t, err)
	return []any{initiatives, milestones, tasks, notes, documents, imports, sources, webhooks, events}
}

func setProjectArchived(t *testing.T, svc *Service, at time.Time) {
	t.Helper()
	mustCreate(t, svc.store.SetProjectArchived(t.Context(), svc.projectID, at))
}

func TestEveryServiceMethodIsClassifiedForArchivedProjects(t *testing.T) {
	t.Parallel()
	typ := reflect.TypeOf((*Service)(nil))
	methods := map[string]bool{}
	for i := range typ.NumMethod() {
		name := typ.Method(i).Name
		methods[name] = true
		_, write := projectWrites[name]
		_, allowed := projectAllowed[name]
		if write == allowed {
			t.Errorf("Service.%s must be in exactly one of projectWrites, if an archived project refuses it, and projectAllowed", name)
		}
	}
	for _, calls := range []map[string]func(context.Context, planWorld) error{projectWrites, projectAllowed} {
		for name := range calls {
			if !methods[name] {
				t.Errorf("%s names no Service method", name)
			}
		}
	}
}

func TestArchivedProjectRefusesEveryWrite(t *testing.T) {
	t.Parallel()
	env := newIndexedService(t)
	w := newPlanWorld(t, env.svc)
	setProjectArchived(t, env.svc, time.Now())
	before := projectRows(t, env.svc)

	for name, call := range projectWrites {
		err := call(t.Context(), w)
		if !errors.Is(err, ErrArchived) {
			t.Errorf("%s on an archived project: %v, want ErrArchived", name, err)
			continue
		}
		if !strings.Contains(err.Error(), "an admin must unarchive it first") || !strings.Contains(err.Error(), `"project"`) {
			t.Errorf("%s message = %q", name, err)
		}
	}
	if after := projectRows(t, env.svc); !reflect.DeepEqual(after, before) {
		t.Errorf("refused writes changed the plan:\n%+v\n%+v", before, after)
	}
}

func TestArchivedProjectAllowsReadsAndBindings(t *testing.T) {
	t.Parallel()
	env := newIndexedService(t)
	w := newPlanWorld(t, env.svc)
	env.drain(t)
	setProjectArchived(t, env.svc, time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))

	for name, call := range projectAllowed {
		if err := call(t.Context(), w); err != nil {
			t.Errorf("%s on an archived project: %v", name, err)
		}
	}
	v, err := env.svc.GetProject(t.Context())
	mustCreate(t, err)
	if v.ArchivedAt != "2030-01-02T03:04:05Z" {
		t.Errorf("archived_at = %q", v.ArchivedAt)
	}
}

func TestUnarchivingRestoresWrites(t *testing.T) {
	t.Parallel()
	env := newIndexedService(t)
	w := newPlanWorld(t, env.svc)
	before := projectRows(t, env.svc)
	setProjectArchived(t, env.svc, time.Now())
	setProjectArchived(t, env.svc, time.Time{})

	if after := projectRows(t, env.svc); !reflect.DeepEqual(after, before) {
		t.Errorf("archiving and unarchiving changed the plan:\n%+v\n%+v", before, after)
	}
	v, err := env.svc.GetProject(t.Context())
	mustCreate(t, err)
	if v.ArchivedAt != "" {
		t.Errorf("archived_at = %q after unarchiving", v.ArchivedAt)
	}
	for _, name := range []string{"CreateInitiative", "CreateTask", "UpdateDocument", "AddWebhook", "CheckSource"} {
		if err := projectWrites[name](t.Context(), w); err != nil {
			t.Errorf("%s after unarchiving: %v", name, err)
		}
	}
}

func TestArchivingLeavesOtherProjectsWritable(t *testing.T) {
	t.Parallel()
	env := newIndexedService(t)
	other := domain.Project{Slug: "other", Name: "Other"}
	mustCreate(t, env.st.CreateProject(t.Context(), &other))
	setProjectArchived(t, env.svc, time.Now())

	svc, err := New(env.st, Options{ProjectID: other.ID, Index: env.index})
	mustCreate(t, err)
	newPlanWorld(t, svc)
	v, err := svc.GetProject(t.Context())
	mustCreate(t, err)
	if v.ArchivedAt != "" {
		t.Errorf("the other project is archived at %q", v.ArchivedAt)
	}
}
