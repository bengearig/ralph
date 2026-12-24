package application_test

import (
	"context"
	"time"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/cards"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/webhook"
)

// The wrappers below record each call made through them. They embed the
// interface, so a method without a wrapper still works but is never recorded,
// which the guard reports.

type recordedApplication struct {
	application.Application
	rec *recorder
}

type recordedCards struct {
	application.CardOperations
	rec *recorder
}

type recordedPlan struct {
	application.PlanExport
	rec *recorder
}

func (w recordedApplication) CreateInitiative(ctx context.Context, in service.InitiativeInput) (r0 service.InitiativeView, err error) {
	r0, err = w.Application.CreateInitiative(ctx, in)
	w.rec.add("CreateInitiative", err, r0)
	return r0, err
}

func (w recordedApplication) GetInitiative(ctx context.Context, id int64) (r0 service.InitiativeView, err error) {
	r0, err = w.Application.GetInitiative(ctx, id)
	w.rec.add("GetInitiative", err, r0)
	return r0, err
}

func (w recordedApplication) ListInitiatives(ctx context.Context, opts service.ListOptions) (r0 []service.InitiativeView, err error) {
	r0, err = w.Application.ListInitiatives(ctx, opts)
	w.rec.add("ListInitiatives", err, r0)
	return r0, err
}

func (w recordedApplication) UpdateInitiative(ctx context.Context, id int64, p service.InitiativePatch) (r0 service.InitiativeView, err error) {
	r0, err = w.Application.UpdateInitiative(ctx, id, p)
	w.rec.add("UpdateInitiative", err, r0)
	return r0, err
}

func (w recordedApplication) ArchiveInitiative(ctx context.Context, id int64, choice service.DocumentChoice) (r0 service.InitiativeView, err error) {
	r0, err = w.Application.ArchiveInitiative(ctx, id, choice)
	w.rec.add("ArchiveInitiative", err, r0)
	return r0, err
}

func (w recordedApplication) UnarchiveInitiative(ctx context.Context, id int64) (r0 service.InitiativeView, err error) {
	r0, err = w.Application.UnarchiveInitiative(ctx, id)
	w.rec.add("UnarchiveInitiative", err, r0)
	return r0, err
}

func (w recordedApplication) DeleteInitiative(ctx context.Context, id int64, force bool) (r0 service.DeleteView, err error) {
	r0, err = w.Application.DeleteInitiative(ctx, id, force)
	w.rec.add("DeleteInitiative", err, r0)
	return r0, err
}

func (w recordedApplication) CreateMilestone(ctx context.Context, in service.MilestoneInput) (r0 service.MilestoneView, err error) {
	r0, err = w.Application.CreateMilestone(ctx, in)
	w.rec.add("CreateMilestone", err, r0)
	return r0, err
}

func (w recordedApplication) GetMilestone(ctx context.Context, id int64) (r0 service.MilestoneView, err error) {
	r0, err = w.Application.GetMilestone(ctx, id)
	w.rec.add("GetMilestone", err, r0)
	return r0, err
}

func (w recordedApplication) ListMilestones(ctx context.Context, initiativeID int64, opts service.ListOptions) (r0 []service.MilestoneView, err error) {
	r0, err = w.Application.ListMilestones(ctx, initiativeID, opts)
	w.rec.add("ListMilestones", err, r0)
	return r0, err
}

func (w recordedApplication) UpdateMilestone(ctx context.Context, id int64, p service.MilestonePatch) (r0 service.MilestoneView, err error) {
	r0, err = w.Application.UpdateMilestone(ctx, id, p)
	w.rec.add("UpdateMilestone", err, r0)
	return r0, err
}

func (w recordedApplication) DeleteMilestone(ctx context.Context, id int64, force bool) (r0 service.DeleteView, err error) {
	r0, err = w.Application.DeleteMilestone(ctx, id, force)
	w.rec.add("DeleteMilestone", err, r0)
	return r0, err
}

func (w recordedApplication) CreateTask(ctx context.Context, in service.TaskInput) (r0 service.TaskView, err error) {
	r0, err = w.Application.CreateTask(ctx, in)
	w.rec.add("CreateTask", err, r0)
	return r0, err
}

func (w recordedApplication) CreateOneOff(ctx context.Context, in service.OneOffInput) (r0 service.TaskView, err error) {
	r0, err = w.Application.CreateOneOff(ctx, in)
	w.rec.add("CreateOneOff", err, r0)
	return r0, err
}

func (w recordedApplication) ConvertOneOff(ctx context.Context, taskID int64, in service.ConvertInput) (r0 service.ConvertedOneOff, err error) {
	r0, err = w.Application.ConvertOneOff(ctx, taskID, in)
	w.rec.add("ConvertOneOff", err, r0)
	return r0, err
}

func (w recordedApplication) GetTask(ctx context.Context, id int64) (r0 service.TaskView, err error) {
	r0, err = w.Application.GetTask(ctx, id)
	w.rec.add("GetTask", err, r0)
	return r0, err
}

func (w recordedApplication) ListTasks(ctx context.Context, f service.TaskFilter) (r0 []service.TaskView, err error) {
	r0, err = w.Application.ListTasks(ctx, f)
	w.rec.add("ListTasks", err, r0)
	return r0, err
}

func (w recordedApplication) NextTask(ctx context.Context, milestoneID int64) (r0 *service.TaskView, err error) {
	r0, err = w.Application.NextTask(ctx, milestoneID)
	w.rec.add("NextTask", err, r0)
	return r0, err
}

func (w recordedApplication) UpdateTask(ctx context.Context, id int64, p service.TaskPatch) (r0 service.TaskView, err error) {
	r0, err = w.Application.UpdateTask(ctx, id, p)
	w.rec.add("UpdateTask", err, r0)
	return r0, err
}

func (w recordedApplication) SetTaskStatus(ctx context.Context, id int64, to domain.Status, reason string) (r0 service.TaskView, err error) {
	r0, err = w.Application.SetTaskStatus(ctx, id, to, reason)
	w.rec.add("SetTaskStatus", err, r0)
	return r0, err
}

func (w recordedApplication) AddTaskNote(ctx context.Context, id int64, kind domain.NoteKind, body string) (r0 service.TaskView, err error) {
	r0, err = w.Application.AddTaskNote(ctx, id, kind, body)
	w.rec.add("AddTaskNote", err, r0)
	return r0, err
}

func (w recordedApplication) DeleteTask(ctx context.Context, id int64, force bool) (r0 service.DeleteView, err error) {
	r0, err = w.Application.DeleteTask(ctx, id, force)
	w.rec.add("DeleteTask", err, r0)
	return r0, err
}

func (w recordedApplication) DeleteNote(ctx context.Context, id int64) (r0 service.DeleteView, err error) {
	r0, err = w.Application.DeleteNote(ctx, id)
	w.rec.add("DeleteNote", err, r0)
	return r0, err
}

func (w recordedApplication) WorkMilestone(ctx context.Context, id int64) (r0 service.MilestoneView, err error) {
	r0, err = w.Application.WorkMilestone(ctx, id)
	w.rec.add("WorkMilestone", err, r0)
	return r0, err
}

func (w recordedApplication) WorkMilestones(ctx context.Context, initiativeID int64, opts service.ListOptions) (r0 []service.MilestoneView, err error) {
	r0, err = w.Application.WorkMilestones(ctx, initiativeID, opts)
	w.rec.add("WorkMilestones", err, r0)
	return r0, err
}

func (w recordedApplication) WorkTasks(ctx context.Context, f service.TaskFilter) (r0 []service.TaskView, err error) {
	r0, err = w.Application.WorkTasks(ctx, f)
	w.rec.add("WorkTasks", err, r0)
	return r0, err
}

func (w recordedApplication) ResolveWork(ctx context.Context, id string) (r0 service.Work, err error) {
	r0, err = w.Application.ResolveWork(ctx, id)
	w.rec.add("ResolveWork", err, r0)
	return r0, err
}

func (w recordedApplication) WorkOf(ctx context.Context, milestoneID int64) (r0 service.Work, err error) {
	r0, err = w.Application.WorkOf(ctx, milestoneID)
	w.rec.add("WorkOf", err, r0)
	return r0, err
}

func (w recordedApplication) Status(ctx context.Context, initiativeID int64, opts service.ListOptions) (r0 service.StatusView, err error) {
	r0, err = w.Application.Status(ctx, initiativeID, opts)
	w.rec.add("Status", err, r0)
	return r0, err
}

func (w recordedApplication) PreviewDelete(ctx context.Context, kind domain.Kind, id int64, force bool) (r0 service.DeleteView, err error) {
	r0, err = w.Application.PreviewDelete(ctx, kind, id, force)
	w.rec.add("PreviewDelete", err, r0)
	return r0, err
}

func (w recordedApplication) CheckReceive(asTask bool) (err error) {
	err = w.Application.CheckReceive(asTask)
	w.rec.add("CheckReceive", err)
	return err
}

func (w recordedApplication) CheckInitiativeWritable(ctx context.Context, id int64) (err error) {
	err = w.Application.CheckInitiativeWritable(ctx, id)
	w.rec.add("CheckInitiativeWritable", err)
	return err
}

func (w recordedApplication) CheckMilestoneWritable(ctx context.Context, id int64) (err error) {
	err = w.Application.CheckMilestoneWritable(ctx, id)
	w.rec.add("CheckMilestoneWritable", err)
	return err
}

func (w recordedApplication) CreateDocument(ctx context.Context, in service.DocumentInput) (r0 service.DocumentView, err error) {
	r0, err = w.Application.CreateDocument(ctx, in)
	w.rec.add("CreateDocument", err, r0)
	return r0, err
}

func (w recordedApplication) GetDocument(ctx context.Context, id int64) (r0 service.DocumentView, err error) {
	r0, err = w.Application.GetDocument(ctx, id)
	w.rec.add("GetDocument", err, r0)
	return r0, err
}

func (w recordedApplication) ListDocuments(ctx context.Context, f service.DocumentFilter) (r0 []service.DocumentView, err error) {
	r0, err = w.Application.ListDocuments(ctx, f)
	w.rec.add("ListDocuments", err, r0)
	return r0, err
}

func (w recordedApplication) UpdateDocument(ctx context.Context, id int64, p service.DocumentPatch) (r0 service.DocumentView, err error) {
	r0, err = w.Application.UpdateDocument(ctx, id, p)
	w.rec.add("UpdateDocument", err, r0)
	return r0, err
}

func (w recordedApplication) PromoteDocument(ctx context.Context, id int64, slug string) (r0 service.DocumentView, err error) {
	r0, err = w.Application.PromoteDocument(ctx, id, slug)
	w.rec.add("PromoteDocument", err, r0)
	return r0, err
}

func (w recordedApplication) ReturnDocument(ctx context.Context, id int64, slug string) (r0 service.DocumentView, err error) {
	r0, err = w.Application.ReturnDocument(ctx, id, slug)
	w.rec.add("ReturnDocument", err, r0)
	return r0, err
}

func (w recordedApplication) ArchiveDocument(ctx context.Context, id int64) (r0 service.DocumentView, err error) {
	r0, err = w.Application.ArchiveDocument(ctx, id)
	w.rec.add("ArchiveDocument", err, r0)
	return r0, err
}

func (w recordedApplication) UnarchiveDocument(ctx context.Context, id int64) (r0 service.DocumentView, err error) {
	r0, err = w.Application.UnarchiveDocument(ctx, id)
	w.rec.add("UnarchiveDocument", err, r0)
	return r0, err
}

func (w recordedApplication) DeleteDocument(ctx context.Context, id int64) (r0 service.DeleteView, err error) {
	r0, err = w.Application.DeleteDocument(ctx, id)
	w.rec.add("DeleteDocument", err, r0)
	return r0, err
}

func (w recordedApplication) MilestoneRepository(ctx context.Context, milestoneID int64) (r0 service.RepositoryView, err error) {
	r0, err = w.Application.MilestoneRepository(ctx, milestoneID)
	w.rec.add("MilestoneRepository", err, r0)
	return r0, err
}

func (w recordedApplication) InitiativeGit(ctx context.Context, initiativeID int64) (r0 domain.InitiativeGit, err error) {
	r0, err = w.Application.InitiativeGit(ctx, initiativeID)
	w.rec.add("InitiativeGit", err, r0)
	return r0, err
}

func (w recordedApplication) MilestoneInitiativeGit(ctx context.Context, milestoneID int64) (r0 domain.InitiativeGit, err error) {
	r0, err = w.Application.MilestoneInitiativeGit(ctx, milestoneID)
	w.rec.add("MilestoneInitiativeGit", err, r0)
	return r0, err
}

func (w recordedApplication) RecordMilestoneGit(ctx context.Context, milestoneID int64, g domain.MilestoneGit) (err error) {
	err = w.Application.RecordMilestoneGit(ctx, milestoneID, g)
	w.rec.add("RecordMilestoneGit", err)
	return err
}

func (w recordedApplication) RecordMilestoneHead(ctx context.Context, milestoneID int64, head string) (err error) {
	err = w.Application.RecordMilestoneHead(ctx, milestoneID, head)
	w.rec.add("RecordMilestoneHead", err)
	return err
}

func (w recordedApplication) RecordInitiativeGit(ctx context.Context, initiativeID int64, g domain.InitiativeGit) (err error) {
	err = w.Application.RecordInitiativeGit(ctx, initiativeID, g)
	w.rec.add("RecordInitiativeGit", err)
	return err
}

func (w recordedApplication) ClearInitiativeGit(ctx context.Context, initiativeID int64) (err error) {
	err = w.Application.ClearInitiativeGit(ctx, initiativeID)
	w.rec.add("ClearInitiativeGit", err)
	return err
}

func (w recordedApplication) RecordTaskCommit(ctx context.Context, taskID int64, hash string) (err error) {
	err = w.Application.RecordTaskCommit(ctx, taskID, hash)
	w.rec.add("RecordTaskCommit", err)
	return err
}

func (w recordedApplication) ReopenTask(ctx context.Context, id int64, reason string) (r0 service.TaskView, err error) {
	r0, err = w.Application.ReopenTask(ctx, id, reason)
	w.rec.add("ReopenTask", err, r0)
	return r0, err
}

func (w recordedApplication) ApplyDriftResolution(ctx context.Context, milestoneID int64, r service.DriftResolution) (err error) {
	err = w.Application.ApplyDriftResolution(ctx, milestoneID, r)
	w.rec.add("ApplyDriftResolution", err)
	return err
}

func (w recordedApplication) RecordMilestonePullRequest(ctx context.Context, milestoneID int64, rec domain.PullRequestRecord) (err error) {
	err = w.Application.RecordMilestonePullRequest(ctx, milestoneID, rec)
	w.rec.add("RecordMilestonePullRequest", err)
	return err
}

func (w recordedApplication) ClearMilestonePullRequest(ctx context.Context, milestoneID int64) (r0 domain.PullRequestRecord, err error) {
	r0, err = w.Application.ClearMilestonePullRequest(ctx, milestoneID)
	w.rec.add("ClearMilestonePullRequest", err, r0)
	return r0, err
}

func (w recordedApplication) RecordMilestoneMerged(ctx context.Context, milestoneID int64, at time.Time) (r0 bool, err error) {
	r0, err = w.Application.RecordMilestoneMerged(ctx, milestoneID, at)
	w.rec.add("RecordMilestoneMerged", err, r0)
	return r0, err
}

func (w recordedApplication) PullRequestLink(ctx context.Context, milestoneID int64) (r0 taskmanager.PullRequestLink, r1 bool, err error) {
	r0, r1, err = w.Application.PullRequestLink(ctx, milestoneID)
	w.rec.add("PullRequestLink", err, r0, r1)
	return r0, r1, err
}

func (w recordedApplication) CreateInitiativeFromIssue(ctx context.Context, issue issuetracker.Issue) (r0 service.InitiativeView, err error) {
	r0, err = w.Application.CreateInitiativeFromIssue(ctx, issue)
	w.rec.add("CreateInitiativeFromIssue", err, r0)
	return r0, err
}

func (w recordedApplication) CreateOneOffFromIssue(ctx context.Context, issue issuetracker.Issue) (r0 service.TaskView, err error) {
	r0, err = w.Application.CreateOneOffFromIssue(ctx, issue)
	w.rec.add("CreateOneOffFromIssue", err, r0)
	return r0, err
}

func (w recordedApplication) GetSource(ctx context.Context, initiativeID int64) (r0 service.SourceView, r1 bool, err error) {
	r0, r1, err = w.Application.GetSource(ctx, initiativeID)
	w.rec.add("GetSource", err, r0, r1)
	return r0, r1, err
}

func (w recordedApplication) ResolveSource(ctx context.Context, id string) (r0 service.SourceTarget, err error) {
	r0, err = w.Application.ResolveSource(ctx, id)
	w.rec.add("ResolveSource", err, r0)
	return r0, err
}

func (w recordedApplication) SourceInitiatives(ctx context.Context, opts service.ListOptions) (r0 []int64, err error) {
	r0, err = w.Application.SourceInitiatives(ctx, opts)
	w.rec.add("SourceInitiatives", err, r0)
	return r0, err
}

func (w recordedApplication) SourceOneOffs(ctx context.Context) (r0 []service.SourceTarget, err error) {
	r0, err = w.Application.SourceOneOffs(ctx)
	w.rec.add("SourceOneOffs", err, r0)
	return r0, err
}

func (w recordedApplication) CheckSource(ctx context.Context, initiativeID int64, tracker issuetracker.Tracker, now time.Time) (r0 service.CheckResult, err error) {
	r0, err = w.Application.CheckSource(ctx, initiativeID, tracker, now)
	w.rec.add("CheckSource", err, r0)
	return r0, err
}

func (w recordedApplication) AcceptSource(ctx context.Context, initiativeID int64, tracker issuetracker.Tracker, now time.Time) (r0 service.SourceView, err error) {
	r0, err = w.Application.AcceptSource(ctx, initiativeID, tracker, now)
	w.rec.add("AcceptSource", err, r0)
	return r0, err
}

func (w recordedApplication) RefreshSourceKeepingBrief(ctx context.Context, initiativeID int64, tracker issuetracker.Tracker, now time.Time) (r0 service.RefreshResult, err error) {
	r0, err = w.Application.RefreshSourceKeepingBrief(ctx, initiativeID, tracker, now)
	w.rec.add("RefreshSourceKeepingBrief", err, r0)
	return r0, err
}

func (w recordedApplication) IssueFullyMerged(ctx context.Context, ref issuetracker.Ref) (r0 bool, err error) {
	r0, err = w.Application.IssueFullyMerged(ctx, ref)
	w.rec.add("IssueFullyMerged", err, r0)
	return r0, err
}

func (w recordedApplication) StatusComment(ctx context.Context, initiativeID int64) (r0 service.StatusComment, err error) {
	r0, err = w.Application.StatusComment(ctx, initiativeID)
	w.rec.add("StatusComment", err, r0)
	return r0, err
}

func (w recordedApplication) InitiativeOf(ctx context.Context, e event.Event) (r0 int64, r1 bool, err error) {
	r0, r1, err = w.Application.InitiativeOf(ctx, e)
	w.rec.add("InitiativeOf", err, r0, r1)
	return r0, r1, err
}

func (w recordedApplication) QueueImports(ctx context.Context, files []service.ImportFile, progress service.ImportProgress) (r0 []service.ImportOutcome, err error) {
	r0, err = w.Application.QueueImports(ctx, files, progress)
	w.rec.add("QueueImports", err, r0)
	return r0, err
}

func (w recordedApplication) ImportAsNew(ctx context.Context, files []service.ImportFile, opts service.AsNewOptions) (r0 []service.AsNewOutcome, err error) {
	r0, err = w.Application.ImportAsNew(ctx, files, opts)
	w.rec.add("ImportAsNew", err, r0)
	return r0, err
}

func (w recordedApplication) ListImports(ctx context.Context, statuses []domain.ImportStatus) (r0 []service.ImportView, err error) {
	r0, err = w.Application.ListImports(ctx, statuses)
	w.rec.add("ListImports", err, r0)
	return r0, err
}

func (w recordedApplication) GetImport(ctx context.Context, path string) (r0 service.ImportView, err error) {
	r0, err = w.Application.GetImport(ctx, path)
	w.rec.add("GetImport", err, r0)
	return r0, err
}

func (w recordedApplication) ResolveImport(ctx context.Context, path string, status domain.ImportStatus, note string, links []service.ImportLinkInput) (r0 service.ImportView, err error) {
	r0, err = w.Application.ResolveImport(ctx, path, status, note, links)
	w.rec.add("ResolveImport", err, r0)
	return r0, err
}

func (w recordedApplication) ImportTask(ctx context.Context, in service.ImportTaskInput) (r0 service.TaskView, err error) {
	r0, err = w.Application.ImportTask(ctx, in)
	w.rec.add("ImportTask", err, r0)
	return r0, err
}

func (w recordedApplication) AddWebhook(ctx context.Context, in service.AddWebhookInput) (r0 service.WebhookView, err error) {
	r0, err = w.Application.AddWebhook(ctx, in)
	w.rec.add("AddWebhook", err, r0)
	return r0, err
}

func (w recordedApplication) ListWebhooks(ctx context.Context) (r0 []service.WebhookView, err error) {
	r0, err = w.Application.ListWebhooks(ctx)
	w.rec.add("ListWebhooks", err, r0)
	return r0, err
}

func (w recordedApplication) RemoveWebhook(ctx context.Context, name string) (err error) {
	err = w.Application.RemoveWebhook(ctx, name)
	w.rec.add("RemoveWebhook", err)
	return err
}

func (w recordedApplication) SetWebhookActive(ctx context.Context, name string, active bool) (r0 service.WebhookView, err error) {
	r0, err = w.Application.SetWebhookActive(ctx, name, active)
	w.rec.add("SetWebhookActive", err, r0)
	return r0, err
}

func (w recordedApplication) ListWebhookDeliveries(ctx context.Context, name string, onlyFailed bool, limit int) (r0 []service.WebhookDeliveryView, err error) {
	r0, err = w.Application.ListWebhookDeliveries(ctx, name, onlyFailed, limit)
	w.rec.add("ListWebhookDeliveries", err, r0)
	return r0, err
}

func (w recordedApplication) PingWebhook(ctx context.Context, name string, sender *webhook.Sender, env func(string) (string, bool)) (r0 webhook.Result, err error) {
	r0, err = w.Application.PingWebhook(ctx, name, sender, env)
	w.rec.add("PingWebhook", err, r0)
	return r0, err
}

func (w recordedApplication) GetProject(ctx context.Context) (r0 service.ProjectView, err error) {
	r0, err = w.Application.GetProject(ctx)
	w.rec.add("GetProject", err, r0)
	return r0, err
}

func (w recordedApplication) AddRepository(ctx context.Context, in service.RepositoryInput) (r0 service.RepositoryView, err error) {
	r0, err = w.Application.AddRepository(ctx, in)
	w.rec.add("AddRepository", err, r0)
	return r0, err
}

func (w recordedApplication) UpdateRepository(ctx context.Context, id int64, p service.RepositoryPatch) (r0 service.RepositoryView, err error) {
	r0, err = w.Application.UpdateRepository(ctx, id, p)
	w.rec.add("UpdateRepository", err, r0)
	return r0, err
}

func (w recordedApplication) SetPrimaryRepository(ctx context.Context, id int64) (r0 service.RepositoryView, err error) {
	r0, err = w.Application.SetPrimaryRepository(ctx, id)
	w.rec.add("SetPrimaryRepository", err, r0)
	return r0, err
}

func (w recordedApplication) RemoveRepository(ctx context.Context, id int64) (err error) {
	err = w.Application.RemoveRepository(ctx, id)
	w.rec.add("RemoveRepository", err)
	return err
}

func (w recordedApplication) CheckProjectWritable(ctx context.Context) (err error) {
	err = w.Application.CheckProjectWritable(ctx)
	w.rec.add("CheckProjectWritable", err)
	return err
}

func (w recordedApplication) Search(ctx context.Context, in service.SearchInput) (r0 service.SearchView, err error) {
	r0, err = w.Application.Search(ctx, in)
	w.rec.add("Search", err, r0)
	return r0, err
}

func (w recordedApplication) CardKey(ctx context.Context, kind domain.Kind, id int64) (r0 string, err error) {
	r0, err = w.Application.CardKey(ctx, kind, id)
	w.rec.add("CardKey", err, r0)
	return r0, err
}

func (w recordedApplication) CardRequest(ctx context.Context, kind domain.Kind, id int64) (r0 service.CardSource, err error) {
	r0, err = w.Application.CardRequest(ctx, kind, id)
	w.rec.add("CardRequest", err, r0)
	return r0, err
}

func (w recordedApplication) StoreID(ctx context.Context, create bool) (r0 string, r1 string, err error) {
	r0, r1, err = w.Application.StoreID(ctx, create)
	w.rec.add("StoreID", err, r0, r1)
	return r0, r1, err
}

func (w recordedApplication) InAnotherProject(ctx context.Context, kind domain.Kind, id int64) (r0 bool, err error) {
	r0, err = w.Application.InAnotherProject(ctx, kind, id)
	w.rec.add("InAnotherProject", err, r0)
	return r0, err
}

func (w recordedCards) SyncCards(ctx context.Context, o cards.SyncOptions) (r0 cards.SyncReport, err error) {
	r0, err = w.CardOperations.SyncCards(ctx, o)
	w.rec.add("SyncCards", err, r0)
	return r0, err
}

func (w recordedCards) ReconcileCards(ctx context.Context, o cards.ReconcileOptions) (r0 cards.ReconcileReport, err error) {
	r0, err = w.CardOperations.ReconcileCards(ctx, o)
	w.rec.add("ReconcileCards", err, r0)
	return r0, err
}

func (w recordedCards) ListCardRecords(ctx context.Context, kind domain.Kind) (r0 []service.CardRecordView, err error) {
	r0, err = w.CardOperations.ListCardRecords(ctx, kind)
	w.rec.add("ListCardRecords", err, r0)
	return r0, err
}

func (w recordedPlan) PlanFiles(ctx context.Context, taken map[string]bool) (r0 planfile.Plan, err error) {
	r0, err = w.PlanExport.PlanFiles(ctx, taken)
	w.rec.add("PlanFiles", err, r0)
	return r0, err
}

func (w recordedApplication) ListClaims(ctx context.Context) (r0 []service.ClaimView, err error) {
	r0, err = w.Application.ListClaims(ctx)
	w.rec.add("ListClaims", err, r0)
	return r0, err
}

func (w recordedApplication) ForceReleaseClaim(ctx context.Context, milestoneID int64) (r0 *service.ClaimView, err error) {
	r0, err = w.Application.ForceReleaseClaim(ctx, milestoneID)
	w.rec.add("ForceReleaseClaim", err, r0)
	return r0, err
}
