package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/webhook"
)

type lockClass int

const (
	// noLock methods write nothing.
	noLock lockClass = iota
	// lockedWrite methods run under the schema's write lock.
	lockedWrite
	// exemptWrite methods skip it outside a transaction. The design document
	// "Postgres schema mapping and search" gives each one's reason.
	exemptWrite
)

type lockCase struct {
	class lockClass
	// call is nil only for Close.
	call func(ctx context.Context, s *Store) error
}

type lockFixture struct {
	project    domain.Project
	repository domain.Repository
	initiative domain.Initiative
	milestone  domain.Milestone
	task       domain.Task
	note       domain.TaskNote
	document   domain.Document
	imported   domain.Import
	chunk      store.Chunk
	event      event.Event
	hook       webhook.Subscription
	job        taskmanager.Job
	principal  domain.Principal
	key        domain.APIKey
	grant      domain.Grant
	deliveries []event.Delivery
	// items are the inbox rows of the tasks 1 to 4, in that order.
	items []store.IndexItem
}

// lockCases classifies every method of the store. A new one belongs under
// lockedWrite unless it writes nothing or meets the rule for exemption.
func lockCases(f lockFixture) map[string]lockCase {
	read := func(call func(context.Context, *Store) error) lockCase { return lockCase{noLock, call} }
	locked := func(call func(context.Context, *Store) error) lockCase { return lockCase{lockedWrite, call} }
	exempt := func(call func(context.Context, *Store) error) lockCase { return lockCase{exemptWrite, call} }

	p, i, m, task := f.project.ID, f.initiative.ID, f.milestone.ID, f.task.ID
	owner := store.Owner{Kind: domain.KindInitiative, ID: i}
	chunks := store.ChunkFilter{ProjectID: p}
	source := func() *domain.InitiativeSource {
		return &domain.InitiativeSource{InitiativeID: i, Provider: "github", Namespace: "n", Repository: "r", IssueNumber: 1}
	}
	card := taskmanager.Record{Kind: domain.KindTask, EntityID: task, Provider: "jira"}
	origins := []store.OriginID{{Kind: domain.KindTask, EntityID: task, StoreID: "abc", Display: 1}}
	itemID := func(n int) int64 {
		if n < len(f.items) {
			return f.items[n].ID
		}
		return 0
	}
	var delivery int64
	if len(f.deliveries) > 0 {
		delivery = f.deliveries[0].ID
	}

	return map[string]lockCase{
		"Close": {class: noLock},
		"InTx": locked(func(ctx context.Context, s *Store) error {
			return s.InTx(ctx, func(store.Store) error { return nil })
		}),

		"CreateProject": locked(func(ctx context.Context, s *Store) error {
			return s.CreateProject(ctx, &domain.Project{Slug: "new", Name: "New"})
		}),
		"GetProject": read(func(ctx context.Context, s *Store) error {
			_, err := s.GetProject(ctx, p)
			return err
		}),
		"GetProjectBySlug": read(func(ctx context.Context, s *Store) error {
			_, err := s.GetProjectBySlug(ctx, f.project.Slug)
			return err
		}),
		"ListProjects": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListProjects(ctx)
			return err
		}),
		"UpdateProject": locked(func(ctx context.Context, s *Store) error {
			v := f.project
			return s.UpdateProject(ctx, &v)
		}),
		"SetProjectArchived": locked(func(ctx context.Context, s *Store) error {
			return s.SetProjectArchived(ctx, p, claimTime)
		}),
		"DeleteProject": locked(func(ctx context.Context, s *Store) error {
			_, err := s.DeleteProject(ctx, p)
			return err
		}),

		"CreateRepository": locked(func(ctx context.Context, s *Store) error {
			return s.CreateRepository(ctx, &domain.Repository{ProjectID: p, Name: "new", BaseBranch: "main"})
		}),
		"GetRepository": read(func(ctx context.Context, s *Store) error {
			_, err := s.GetRepository(ctx, f.repository.ID)
			return err
		}),
		"ListRepositories": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListRepositories(ctx, p)
			return err
		}),
		"UpdateRepository": locked(func(ctx context.Context, s *Store) error {
			v := f.repository
			return s.UpdateRepository(ctx, &v)
		}),
		"SetPrimaryRepository": locked(func(ctx context.Context, s *Store) error {
			return s.SetPrimaryRepository(ctx, f.repository.ID)
		}),
		"DeleteRepository": locked(func(ctx context.Context, s *Store) error {
			return s.DeleteRepository(ctx, f.repository.ID)
		}),

		"CreateInitiative": locked(func(ctx context.Context, s *Store) error {
			return s.CreateInitiative(ctx, &domain.Initiative{ProjectID: p, Slug: "new", Title: "New"})
		}),
		"GetInitiative": read(func(ctx context.Context, s *Store) error {
			_, err := s.GetInitiative(ctx, i)
			return err
		}),
		"ListInitiatives": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListInitiatives(ctx, store.InitiativeFilter{ProjectID: p})
			return err
		}),
		"UpdateInitiative": locked(func(ctx context.Context, s *Store) error {
			v := f.initiative
			return s.UpdateInitiative(ctx, &v)
		}),
		"SetInitiativeGit": locked(func(ctx context.Context, s *Store) error {
			return s.SetInitiativeGit(ctx, i, domain.InitiativeGit{Branch: "b"})
		}),
		"SetInitiativeArchived": locked(func(ctx context.Context, s *Store) error {
			return s.SetInitiativeArchived(ctx, i, claimTime)
		}),
		"ClearInitiativeImplicit": locked(func(ctx context.Context, s *Store) error {
			return s.ClearInitiativeImplicit(ctx, i)
		}),
		"SetInitiativeImplicit": locked(func(ctx context.Context, s *Store) error {
			return s.SetInitiativeImplicit(ctx, i)
		}),
		"DeleteInitiative": locked(func(ctx context.Context, s *Store) error {
			return s.DeleteInitiative(ctx, i)
		}),

		"CreateMilestone": locked(func(ctx context.Context, s *Store) error {
			return s.CreateMilestone(ctx, &domain.Milestone{InitiativeID: i, Slug: "new", Title: "New", Position: 2})
		}),
		"GetMilestone": read(func(ctx context.Context, s *Store) error {
			_, err := s.GetMilestone(ctx, m)
			return err
		}),
		"ListMilestones": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListMilestones(ctx, store.MilestoneFilter{ProjectID: p})
			return err
		}),
		"UpdateMilestone": locked(func(ctx context.Context, s *Store) error {
			v := f.milestone
			return s.UpdateMilestone(ctx, &v)
		}),
		"SetMilestoneGit": locked(func(ctx context.Context, s *Store) error {
			return s.SetMilestoneGit(ctx, m, domain.MilestoneGit{Branch: "b"})
		}),
		"SetMilestonePullRequest": locked(func(ctx context.Context, s *Store) error {
			return s.SetMilestonePullRequest(ctx, m, domain.PullRequestRecord{})
		}),
		"SetMilestoneMerged": locked(func(ctx context.Context, s *Store) error {
			return s.SetMilestoneMerged(ctx, m, claimTime)
		}),
		"ReplaceMilestoneMerged": locked(func(ctx context.Context, s *Store) error {
			return s.ReplaceMilestoneMerged(ctx, m, claimTime)
		}),
		"SetMilestoneInitiative": locked(func(ctx context.Context, s *Store) error {
			return s.SetMilestoneInitiative(ctx, m, i)
		}),
		"DeleteMilestone": locked(func(ctx context.Context, s *Store) error {
			return s.DeleteMilestone(ctx, m)
		}),
		"SetMilestoneDependencies": locked(func(ctx context.Context, s *Store) error {
			return s.SetMilestoneDependencies(ctx, m, nil)
		}),
		"ListMilestoneDependencies": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListMilestoneDependencies(ctx, p, 0)
			return err
		}),
		"ListDependents": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListDependents(ctx, m)
			return err
		}),

		"CreateTask": locked(func(ctx context.Context, s *Store) error {
			return s.CreateTask(ctx, &domain.Task{MilestoneID: m, Title: "new", Status: domain.StatusTodo, Position: 2})
		}),
		"GetTask": read(func(ctx context.Context, s *Store) error {
			_, err := s.GetTask(ctx, task)
			return err
		}),
		"ListTasks": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListTasks(ctx, store.TaskFilter{ProjectID: p})
			return err
		}),
		"UpdateTask": locked(func(ctx context.Context, s *Store) error {
			v := f.task
			return s.UpdateTask(ctx, &v)
		}),
		"SetTaskCommit": locked(func(ctx context.Context, s *Store) error {
			return s.SetTaskCommit(ctx, task, "")
		}),
		"SetTaskMilestone": locked(func(ctx context.Context, s *Store) error {
			return s.SetTaskMilestone(ctx, task, m)
		}),
		"DeleteTask": locked(func(ctx context.Context, s *Store) error {
			return s.DeleteTask(ctx, task)
		}),
		"AddTaskNote": locked(func(ctx context.Context, s *Store) error {
			return s.AddTaskNote(ctx, &domain.TaskNote{TaskID: task, Kind: domain.NoteGeneral, Body: "new"})
		}),
		"GetTaskNote": read(func(ctx context.Context, s *Store) error {
			_, err := s.GetTaskNote(ctx, f.note.ID)
			return err
		}),
		"ListTaskNotes": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListTaskNotes(ctx, task)
			return err
		}),
		"UpdateTaskNote": locked(func(ctx context.Context, s *Store) error {
			v := f.note
			return s.UpdateTaskNote(ctx, &v)
		}),
		"DeleteTaskNote": locked(func(ctx context.Context, s *Store) error {
			return s.DeleteTaskNote(ctx, f.note.ID)
		}),

		"CreateDocument": locked(func(ctx context.Context, s *Store) error {
			v := testDocument(p, "new")
			return s.CreateDocument(ctx, &v)
		}),
		"GetDocument": read(func(ctx context.Context, s *Store) error {
			_, err := s.GetDocument(ctx, f.document.ID)
			return err
		}),
		"ListDocuments": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListDocuments(ctx, store.DocumentFilter{ProjectID: p})
			return err
		}),
		"UpdateDocument": locked(func(ctx context.Context, s *Store) error {
			v := f.document
			return s.UpdateDocument(ctx, &v)
		}),
		"SetDocumentArchived": locked(func(ctx context.Context, s *Store) error {
			return s.SetDocumentArchived(ctx, f.document.ID, claimTime)
		}),
		"SetDocumentScope": locked(func(ctx context.Context, s *Store) error {
			return s.SetDocumentScope(ctx, f.document.ID, nil, nil, "")
		}),
		"DeleteDocument": locked(func(ctx context.Context, s *Store) error {
			return s.DeleteDocument(ctx, f.document.ID)
		}),
		"SetCreatedAt": locked(func(ctx context.Context, s *Store) error {
			return s.SetCreatedAt(ctx, domain.KindTask, task, claimTime)
		}),

		"ReplaceChunks": locked(func(ctx context.Context, s *Store) error {
			return s.ReplaceChunks(ctx, owner, nil)
		}),
		"OwnerChunks": read(func(ctx context.Context, s *Store) error {
			_, err := s.OwnerChunks(ctx, owner)
			return err
		}),
		"SetEmbedding": locked(func(ctx context.Context, s *Store) error {
			return s.SetEmbedding(ctx, f.chunk.ID, "model", []float32{1, 0})
		}),
		"StaleChunks": read(func(ctx context.Context, s *Store) error {
			_, err := s.StaleChunks(ctx, p, "model", 0)
			return err
		}),
		"CountStaleChunks": read(func(ctx context.Context, s *Store) error {
			_, err := s.CountStaleChunks(ctx, p, "model")
			return err
		}),
		"SimilarChunks": read(func(ctx context.Context, s *Store) error {
			_, err := s.SimilarChunks(ctx, "model", []float32{1, 0}, chunks, 1)
			return err
		}),
		"HasEmbeddedChunks": read(func(ctx context.Context, s *Store) error {
			_, err := s.HasEmbeddedChunks(ctx, "model", chunks)
			return err
		}),
		"KeywordSearch": read(func(ctx context.Context, s *Store) error {
			_, err := s.KeywordSearch(ctx, "text", chunks, 0)
			return err
		}),

		"CreateImport": locked(func(ctx context.Context, s *Store) error {
			return s.CreateImport(ctx, &domain.Import{ProjectID: p, Path: "new.md", Status: domain.ImportPending, ContentHash: "h"})
		}),
		"GetImportByPath": read(func(ctx context.Context, s *Store) error {
			_, err := s.GetImportByPath(ctx, p, f.imported.Path)
			return err
		}),
		"UpdateImport": locked(func(ctx context.Context, s *Store) error {
			v := f.imported
			return s.UpdateImport(ctx, &v)
		}),
		"ListImports": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListImports(ctx, p, nil)
			return err
		}),
		"AddImportLink": locked(func(ctx context.Context, s *Store) error {
			return s.AddImportLink(ctx, f.imported.ID, f.document.ID, domain.ImportCreated)
		}),
		"ListImportLinks": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListImportLinks(ctx, f.imported.ID)
			return err
		}),

		"AppendEvent": locked(func(ctx context.Context, s *Store) error {
			return s.AppendEvent(ctx, &event.Event{
				ProjectID: p, Type: event.TaskCreated, Version: 1, Kind: domain.KindTask, ResourceID: task,
				Payload: json.RawMessage(`{}`),
			})
		}),
		"GetEvent": read(func(ctx context.Context, s *Store) error {
			_, err := s.GetEvent(ctx, p, f.event.ID)
			return err
		}),
		"ListEvents": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListEvents(ctx, p, event.Filter{})
			return err
		}),
		"MaxEventID": read(func(ctx context.Context, s *Store) error {
			_, err := s.MaxEventID(ctx, p)
			return err
		}),
		"ConsumerMark": read(func(ctx context.Context, s *Store) error {
			_, _, err := s.ConsumerMark(ctx, p, "hook")
			return err
		}),
		"SetConsumerMark": locked(func(ctx context.Context, s *Store) error {
			return s.SetConsumerMark(ctx, p, "hook", f.event.ID)
		}),
		"CreateDeliveries": locked(func(ctx context.Context, s *Store) error {
			return s.CreateDeliveries(ctx, []event.Delivery{{EventID: f.event.ID, Consumer: "new"}})
		}),
		"ClaimDeliveries": exempt(func(ctx context.Context, s *Store) error {
			ds, err := s.ClaimDeliveries(ctx, event.ClaimOptions{
				ProjectID: p, Consumers: []string{"hook"}, Now: claimTime, Lease: time.Hour,
			})
			if err == nil && len(ds) == 0 {
				return errors.New("claimed nothing")
			}
			return err
		}),
		"CompleteDelivery": exempt(func(ctx context.Context, s *Store) error {
			return s.CompleteDelivery(ctx, delivery, claimTime)
		}),
		"FailDelivery": locked(func(ctx context.Context, s *Store) error {
			return s.FailDelivery(ctx, delivery, "boom", claimTime)
		}),
		"ReleaseDelivery": locked(func(ctx context.Context, s *Store) error {
			return s.ReleaseDelivery(ctx, delivery)
		}),
		"UpdateDeliveryDue": locked(func(ctx context.Context, s *Store) error {
			return s.UpdateDeliveryDue(ctx, p, f.event.ID, "hook", claimTime)
		}),
		"ListDeliveries": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListDeliveries(ctx, p, event.DeliveryFilter{})
			return err
		}),
		"CountDeliveries": read(func(ctx context.Context, s *Store) error {
			_, err := s.CountDeliveries(ctx, p)
			return err
		}),

		"CreateWebhook": locked(func(ctx context.Context, s *Store) error {
			return s.CreateWebhook(ctx, &webhook.Subscription{ProjectID: p, Name: "new", URL: "https://example.test", SecretEnv: "SECRET"})
		}),
		"GetWebhookByName": read(func(ctx context.Context, s *Store) error {
			_, err := s.GetWebhookByName(ctx, p, f.hook.Name)
			return err
		}),
		"ListWebhooks": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListWebhooks(ctx, p, false)
			return err
		}),
		"SetWebhookActive": locked(func(ctx context.Context, s *Store) error {
			return s.SetWebhookActive(ctx, f.hook.ID, false)
		}),
		"DeleteWebhook": locked(func(ctx context.Context, s *Store) error {
			return s.DeleteWebhook(ctx, f.hook.ID)
		}),
		"GetWebhookDelivery": read(func(ctx context.Context, s *Store) error {
			_, _, err := s.GetWebhookDelivery(ctx, f.event.ID, f.hook.ID)
			return err
		}),
		"SaveWebhookDelivery": exempt(func(ctx context.Context, s *Store) error {
			return s.SaveWebhookDelivery(ctx, &webhook.Delivery{EventID: f.event.ID, SubscriptionID: f.hook.ID})
		}),
		"ListWebhookDeliveries": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListWebhookDeliveries(ctx, p, webhook.DeliveryFilter{})
			return err
		}),

		"GetInitiativeSource": read(func(ctx context.Context, s *Store) error {
			_, err := s.GetInitiativeSource(ctx, i)
			return err
		}),
		"CreateInitiativeSource": locked(func(ctx context.Context, s *Store) error {
			return s.CreateInitiativeSource(ctx, source())
		}),
		"UpdateInitiativeSource": locked(func(ctx context.Context, s *Store) error {
			return s.UpdateInitiativeSource(ctx, source())
		}),
		"SetInitiativeSourceCreatedAt": locked(func(ctx context.Context, s *Store) error {
			return s.SetInitiativeSourceCreatedAt(ctx, i, claimTime)
		}),
		"ListInitiativeSources": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListInitiativeSources(ctx, p)
			return err
		}),
		"ListInitiativeSourcesByIssue": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListInitiativeSourcesByIssue(ctx, p, "github", "n", "r", 1)
			return err
		}),

		"GetCard": read(func(ctx context.Context, s *Store) error {
			_, err := s.GetCard(ctx, card.Kind, card.EntityID, card.Provider)
			return err
		}),
		"SaveCard": locked(func(ctx context.Context, s *Store) error {
			return s.SaveCard(ctx, card)
		}),
		"ListCards": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListCards(ctx, card.Provider, card.Kind)
			return err
		}),
		"ListProjectCards": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListProjectCards(ctx, p)
			return err
		}),
		"DeleteCard": locked(func(ctx context.Context, s *Store) error {
			return s.DeleteCard(ctx, card.Kind, card.EntityID, card.Provider)
		}),
		"ClaimCard": exempt(func(ctx context.Context, s *Store) error {
			claimed, err := s.ClaimCard(ctx, domain.KindMilestone, m, card.Provider, claimTime, time.Hour)
			if err == nil && !claimed {
				return errors.New("did not claim")
			}
			return err
		}),

		"ClaimMilestone": locked(func(ctx context.Context, s *Store) error {
			_, err := s.ClaimMilestone(ctx, domain.MilestoneClaim{MilestoneID: m, Holder: "a", Host: "h", Work: "M-1"})
			return err
		}),
		"GetMilestoneClaim": read(func(ctx context.Context, s *Store) error {
			_, err := s.GetMilestoneClaim(ctx, m)
			return err
		}),
		"ListMilestoneClaims": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListMilestoneClaims(ctx, p)
			return err
		}),
		"DeleteMilestoneClaim": locked(func(ctx context.Context, s *Store) error {
			return s.DeleteMilestoneClaim(ctx, m)
		}),

		"CreateCardJob": locked(func(ctx context.Context, s *Store) error {
			return s.CreateCardJob(ctx, &taskmanager.Job{ProjectID: p, Kind: taskmanager.JobSync})
		}),
		"GetCardJob": read(func(ctx context.Context, s *Store) error {
			_, err := s.GetCardJob(ctx, p, f.job.ID)
			return err
		}),
		"ListCardJobs": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListCardJobs(ctx, p, taskmanager.JobFilter{})
			return err
		}),
		"ClaimCardJob": locked(func(ctx context.Context, s *Store) error {
			_, _, err := s.ClaimCardJob(ctx, p, claimTime, time.Hour)
			return err
		}),
		"RenewCardJob": locked(func(ctx context.Context, s *Store) error {
			return s.RenewCardJob(ctx, f.job.ID, 1, claimTime)
		}),
		"ReleaseCardJob": locked(func(ctx context.Context, s *Store) error {
			return s.ReleaseCardJob(ctx, f.job.ID, 1)
		}),
		"FinishCardJob": locked(func(ctx context.Context, s *Store) error {
			return s.FinishCardJob(ctx, taskmanager.Job{ID: f.job.ID, Attempts: 1, State: taskmanager.JobDone})
		}),

		"ListSyncBase": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListSyncBase(ctx, p)
			return err
		}),
		"SaveSyncBase": locked(func(ctx context.Context, s *Store) error {
			return s.SaveSyncBase(ctx, p, []store.SyncBaseRow{{Kind: "task", Key: "k", SyncedAt: claimTime}})
		}),
		"DeleteSyncBase": locked(func(ctx context.Context, s *Store) error {
			return s.DeleteSyncBase(ctx, p, []store.SyncBaseKey{{Kind: "task", Key: "k"}})
		}),
		"ListOriginIDs": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListOriginIDs(ctx, domain.KindTask, task)
			return err
		}),
		"ListOriginIDsByProject": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListOriginIDsByProject(ctx, p)
			return err
		}),
		"SaveOriginIDs": locked(func(ctx context.Context, s *Store) error {
			return s.SaveOriginIDs(ctx, origins)
		}),
		"DeleteOriginIDs": locked(func(ctx context.Context, s *Store) error {
			return s.DeleteOriginIDs(ctx, origins)
		}),

		"EnqueueIndex": locked(func(ctx context.Context, s *Store) error {
			return s.EnqueueIndex(ctx, p, taskOwner(5), claimTime)
		}),
		"ClaimIndexItems": exempt(func(ctx context.Context, s *Store) error {
			items, err := s.ClaimIndexItems(ctx, store.ClaimIndexOptions{ProjectID: p, Now: claimTime, Lease: time.Hour})
			if err == nil && len(items) == 0 {
				return errors.New("claimed nothing")
			}
			return err
		}),
		"CompleteIndexItem": exempt(func(ctx context.Context, s *Store) error {
			return s.CompleteIndexItem(ctx, itemID(0))
		}),
		"CompleteIndexOwner": exempt(func(ctx context.Context, s *Store) error {
			return s.CompleteIndexOwner(ctx, taskOwner(2))
		}),
		"FailIndexItem": exempt(func(ctx context.Context, s *Store) error {
			return s.FailIndexItem(ctx, itemID(2), "boom", claimTime)
		}),
		"FailIndexOwner": exempt(func(ctx context.Context, s *Store) error {
			return s.FailIndexOwner(ctx, taskOwner(4), "boom", claimTime)
		}),
		"ReleaseIndexItem": locked(func(ctx context.Context, s *Store) error {
			return s.ReleaseIndexItem(ctx, itemID(2))
		}),
		"ListIndexItems": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListIndexItems(ctx, p, false, 0)
			return err
		}),
		"CountIndexQueue": read(func(ctx context.Context, s *Store) error {
			_, err := s.CountIndexQueue(ctx, p)
			return err
		}),

		"GetMeta": read(func(ctx context.Context, s *Store) error {
			_, err := s.GetMeta(ctx, "key")
			return err
		}),
		"SetMetaIfAbsent": locked(func(ctx context.Context, s *Store) error {
			_, err := s.SetMetaIfAbsent(ctx, "new", "v")
			return err
		}),

		"CreatePrincipal": locked(func(ctx context.Context, s *Store) error {
			return s.CreatePrincipal(ctx, &domain.Principal{Name: "new", Kind: domain.PrincipalAPIKey})
		}),
		"GetPrincipal": read(func(ctx context.Context, s *Store) error {
			_, err := s.GetPrincipal(ctx, f.principal.ID)
			return err
		}),
		"GetPrincipalByName": read(func(ctx context.Context, s *Store) error {
			_, err := s.GetPrincipalByName(ctx, f.principal.Name)
			return err
		}),
		"ListPrincipals": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListPrincipals(ctx)
			return err
		}),
		"SetPrincipalAdmin": locked(func(ctx context.Context, s *Store) error {
			return s.SetPrincipalAdmin(ctx, f.principal.ID, false)
		}),
		"SetPrincipalDisabled": locked(func(ctx context.Context, s *Store) error {
			return s.SetPrincipalDisabled(ctx, f.principal.ID, nil)
		}),
		"CreateAPIKey": locked(func(ctx context.Context, s *Store) error {
			k := testAPIKey(f.principal.ID, "bbbbbbbb")
			return s.CreateAPIKey(ctx, &k)
		}),
		"GetAPIKeyByPrefix": read(func(ctx context.Context, s *Store) error {
			_, err := s.GetAPIKeyByPrefix(ctx, f.key.Prefix)
			return err
		}),
		"ListAPIKeys": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListAPIKeys(ctx, 0)
			return err
		}),
		"RevokeAPIKey": locked(func(ctx context.Context, s *Store) error {
			return s.RevokeAPIKey(ctx, f.key.ID, claimTime, nil)
		}),
		"TouchAPIKey": exempt(func(ctx context.Context, s *Store) error {
			return s.TouchAPIKey(ctx, f.key.ID, claimTime)
		}),
		"SetGrant": locked(func(ctx context.Context, s *Store) error {
			g := f.grant
			return s.SetGrant(ctx, &g)
		}),
		"DeleteGrant": locked(func(ctx context.Context, s *Store) error {
			return s.DeleteGrant(ctx, f.principal.ID, p)
		}),
		"GetGrant": read(func(ctx context.Context, s *Store) error {
			_, err := s.GetGrant(ctx, f.principal.ID, p)
			return err
		}),
		"ListGrants": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListGrants(ctx, store.GrantFilter{})
			return err
		}),
		"CountUsableAdmins": read(func(ctx context.Context, s *Store) error {
			_, err := s.CountUsableAdmins(ctx, claimTime)
			return err
		}),

		"RestorePlan": locked(func(ctx context.Context, s *Store) error {
			return s.RestorePlan(ctx, store.PlanSnapshot{ProjectID: p})
		}),
		"ListOrphanCards": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListOrphanCards(ctx, p)
			return err
		}),
		"RestoreDatabase": locked(func(ctx context.Context, s *Store) error {
			return s.RestoreDatabase(ctx, store.DatabaseSnapshot{})
		}),
		"CheckDatabaseRestore": read(func(ctx context.Context, s *Store) error {
			// The store holds rows, so the conflict shows the check ran.
			err := s.CheckDatabaseRestore(ctx, store.DatabaseSnapshot{})
			if errors.Is(err, store.ErrConflict) {
				return nil
			}
			return err
		}),
		"ListDependencyRows": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListDependencyRows(ctx)
			return err
		}),
		"ListAllCards": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListAllCards(ctx)
			return err
		}),
		"ListAllOriginIDs": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListAllOriginIDs(ctx)
			return err
		}),
		"ListMeta": read(func(ctx context.Context, s *Store) error {
			_, err := s.ListMeta(ctx)
			return err
		}),
		"HighestIDs": read(func(ctx context.Context, s *Store) error {
			_, err := s.HighestIDs(ctx)
			return err
		}),
	}
}

func newLockFixture(t *testing.T, s *Store) lockFixture {
	t.Helper()
	ctx := t.Context()
	must := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	f := lockFixture{project: testProject(t, s, "p")}
	p := f.project.ID
	f.repository = testRepository(t, s, p, "repo")
	f.initiative = testInitiative(t, s, p, "i")
	f.milestone = testMilestone(t, s, f.initiative.ID, nil, "m")
	f.task = testTask(t, s, f.milestone.ID)
	f.note = testNote(t, s, f.task.ID)
	f.document = testDocument(p, "d")
	must("CreateDocument", s.CreateDocument(ctx, &f.document))
	f.imported = domain.Import{ProjectID: p, Path: "a.md", Status: domain.ImportPending, ContentHash: "h"}
	must("CreateImport", s.CreateImport(ctx, &f.imported))

	chunks := []store.Chunk{{Text: "text", ContentHash: "h"}}
	must("ReplaceChunks", s.ReplaceChunks(ctx, store.Owner{Kind: domain.KindInitiative, ID: f.initiative.ID}, chunks))
	f.chunk = chunks[0]

	f.hook = webhook.Subscription{ProjectID: p, Name: "hook", URL: "https://example.test", SecretEnv: "SECRET"}
	must("CreateWebhook", s.CreateWebhook(ctx, &f.hook))
	f.event = testEvent(t, s, p)
	must("CreateDeliveries", s.CreateDeliveries(ctx, []event.Delivery{
		{EventID: f.event.ID, Consumer: "hook"}, {EventID: testEvent(t, s, p).ID, Consumer: "hook"},
	}))
	var err error
	f.deliveries, err = s.ListDeliveries(ctx, p, event.DeliveryFilter{})
	must("ListDeliveries", err)

	for n := 1; n <= 4; n++ {
		enqueueOwner(t, s, p, taskOwner(n))
	}
	f.items, err = s.ListIndexItems(ctx, p, false, 0)
	must("ListIndexItems", err)
	slices.Reverse(f.items)

	must("CreateInitiativeSource", s.CreateInitiativeSource(ctx, &domain.InitiativeSource{
		InitiativeID: f.initiative.ID, Provider: "github", Namespace: "n", Repository: "r", IssueNumber: 1,
	}))
	must("SaveCard", s.SaveCard(ctx, taskmanager.Record{Kind: domain.KindTask, EntityID: f.task.ID, Provider: "jira"}))
	f.job = queueCardJob(t, s, p)
	_, err = s.ClaimMilestone(ctx, domain.MilestoneClaim{MilestoneID: f.milestone.ID, Holder: "a", Host: "h", Work: "M-1"})
	must("ClaimMilestone", err)
	_, err = s.SetMetaIfAbsent(ctx, "key", "v")
	must("SetMetaIfAbsent", err)
	f.principal = domain.Principal{Name: "admin", Kind: domain.PrincipalAPIKey, Admin: true}
	must("CreatePrincipal", s.CreatePrincipal(ctx, &f.principal))
	f.key = testAPIKey(f.principal.ID, "aaaaaaaa")
	must("CreateAPIKey", s.CreateAPIKey(ctx, &f.key))
	f.grant = domain.Grant{PrincipalID: f.principal.ID, ProjectID: p, Role: domain.RoleWrite}
	must("SetGrant", s.SetGrant(ctx, &f.grant))
	return f
}

func TestEveryStoreMethodHasALockClass(t *testing.T) {
	t.Parallel()
	cases := lockCases(lockFixture{})
	typ := reflect.TypeOf((*Store)(nil))
	methods := map[string]bool{}
	for i := range typ.NumMethod() {
		name := typ.Method(i).Name
		methods[name] = true
		c, ok := cases[name]
		if !ok {
			t.Errorf("%s is not classified in lockCases", name)
		} else if c.call == nil && name != "Close" {
			t.Errorf("%s has no call to check its class with", name)
		}
	}
	for name := range cases {
		if !methods[name] {
			t.Errorf("lockCases classifies %s, which the store does not have", name)
		}
	}
}

func TestLockClassesHoldWhileAnotherWriterDoes(t *testing.T) {
	t.Parallel()
	const timeout = 50 * time.Millisecond
	a, b := twoStores(t, timeout)
	cases := lockCases(newLockFixture(t, a))
	ctx := t.Context()
	err := a.InTx(ctx, func(store.Store) error {
		for _, name := range slices.Sorted(maps.Keys(cases)) {
			c := cases[name]
			if c.call == nil {
				continue
			}
			start := time.Now()
			err := c.call(ctx, b)
			switch waited := time.Since(start); {
			case c.class != lockedWrite:
				if err != nil {
					t.Errorf("%s: %v, want it to run while another writer holds the lock", name, err)
				}
			case !errors.Is(err, store.ErrBusy):
				t.Errorf("%s: err = %v, want store.ErrBusy", name, err)
			case waited < timeout:
				t.Errorf("%s gave up after %s, want at least %s", name, waited, timeout)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("holding the write lock: %v", err)
	}
}
