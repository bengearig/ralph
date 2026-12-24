package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/webhook"
)

func notImplemented(method string) error {
	return fmt.Errorf("the PostgreSQL store does not implement %s yet: %w", method, errors.ErrUnsupported)
}

func (*Store) CreateProject(context.Context, *domain.Project) error {
	return notImplemented("CreateProject")
}

func (*Store) GetProject(context.Context, int64) (domain.Project, error) {
	return domain.Project{}, notImplemented("GetProject")
}

func (*Store) GetProjectBySlug(context.Context, string) (domain.Project, error) {
	return domain.Project{}, notImplemented("GetProjectBySlug")
}

func (*Store) ListProjects(context.Context) ([]domain.Project, error) {
	return nil, notImplemented("ListProjects")
}

func (*Store) UpdateProject(context.Context, *domain.Project) error {
	return notImplemented("UpdateProject")
}

func (*Store) SetProjectArchived(context.Context, int64, time.Time) error {
	return notImplemented("SetProjectArchived")
}

func (*Store) DeleteProject(context.Context, int64) (store.ProjectContents, error) {
	return store.ProjectContents{}, notImplemented("DeleteProject")
}

func (*Store) CreateRepository(context.Context, *domain.Repository) error {
	return notImplemented("CreateRepository")
}

func (*Store) GetRepository(context.Context, int64) (domain.Repository, error) {
	return domain.Repository{}, notImplemented("GetRepository")
}

func (*Store) ListRepositories(context.Context, int64) ([]domain.Repository, error) {
	return nil, notImplemented("ListRepositories")
}

func (*Store) UpdateRepository(context.Context, *domain.Repository) error {
	return notImplemented("UpdateRepository")
}

func (*Store) SetPrimaryRepository(context.Context, int64) error {
	return notImplemented("SetPrimaryRepository")
}

func (*Store) DeleteRepository(context.Context, int64) error {
	return notImplemented("DeleteRepository")
}

func (*Store) CreateInitiative(context.Context, *domain.Initiative) error {
	return notImplemented("CreateInitiative")
}

func (*Store) GetInitiative(context.Context, int64) (domain.Initiative, error) {
	return domain.Initiative{}, notImplemented("GetInitiative")
}

func (*Store) ListInitiatives(context.Context, store.InitiativeFilter) ([]domain.Initiative, error) {
	return nil, notImplemented("ListInitiatives")
}

func (*Store) UpdateInitiative(context.Context, *domain.Initiative) error {
	return notImplemented("UpdateInitiative")
}

func (*Store) SetInitiativeGit(context.Context, int64, domain.InitiativeGit) error {
	return notImplemented("SetInitiativeGit")
}

func (*Store) SetInitiativeArchived(context.Context, int64, time.Time) error {
	return notImplemented("SetInitiativeArchived")
}

func (*Store) ClearInitiativeImplicit(context.Context, int64) error {
	return notImplemented("ClearInitiativeImplicit")
}

func (*Store) SetInitiativeImplicit(context.Context, int64) error {
	return notImplemented("SetInitiativeImplicit")
}

func (*Store) DeleteInitiative(context.Context, int64) error {
	return notImplemented("DeleteInitiative")
}

func (*Store) CreateMilestone(context.Context, *domain.Milestone) error {
	return notImplemented("CreateMilestone")
}

func (*Store) GetMilestone(context.Context, int64) (domain.Milestone, error) {
	return domain.Milestone{}, notImplemented("GetMilestone")
}

func (*Store) ListMilestones(context.Context, store.MilestoneFilter) ([]domain.Milestone, error) {
	return nil, notImplemented("ListMilestones")
}

func (*Store) UpdateMilestone(context.Context, *domain.Milestone) error {
	return notImplemented("UpdateMilestone")
}

func (*Store) SetMilestoneGit(context.Context, int64, domain.MilestoneGit) error {
	return notImplemented("SetMilestoneGit")
}

func (*Store) SetMilestonePullRequest(context.Context, int64, domain.PullRequestRecord) error {
	return notImplemented("SetMilestonePullRequest")
}

func (*Store) SetMilestoneMerged(context.Context, int64, time.Time) error {
	return notImplemented("SetMilestoneMerged")
}

func (*Store) ReplaceMilestoneMerged(context.Context, int64, time.Time) error {
	return notImplemented("ReplaceMilestoneMerged")
}

func (*Store) SetMilestoneInitiative(context.Context, int64, int64) error {
	return notImplemented("SetMilestoneInitiative")
}

func (*Store) DeleteMilestone(context.Context, int64) error {
	return notImplemented("DeleteMilestone")
}

func (*Store) SetMilestoneDependencies(context.Context, int64, []int64) error {
	return notImplemented("SetMilestoneDependencies")
}

func (*Store) ListMilestoneDependencies(context.Context, int64, int64) (map[int64][]int64, error) {
	return nil, notImplemented("ListMilestoneDependencies")
}

func (*Store) ListDependents(context.Context, int64) ([]int64, error) {
	return nil, notImplemented("ListDependents")
}

func (*Store) CreateTask(context.Context, *domain.Task) error {
	return notImplemented("CreateTask")
}

func (*Store) GetTask(context.Context, int64) (domain.Task, error) {
	return domain.Task{}, notImplemented("GetTask")
}

func (*Store) ListTasks(context.Context, store.TaskFilter) ([]domain.Task, error) {
	return nil, notImplemented("ListTasks")
}

func (*Store) UpdateTask(context.Context, *domain.Task) error {
	return notImplemented("UpdateTask")
}

func (*Store) SetTaskCommit(context.Context, int64, string) error {
	return notImplemented("SetTaskCommit")
}

func (*Store) SetTaskMilestone(context.Context, int64, int64) error {
	return notImplemented("SetTaskMilestone")
}

func (*Store) DeleteTask(context.Context, int64) error {
	return notImplemented("DeleteTask")
}

func (*Store) AddTaskNote(context.Context, *domain.TaskNote) error {
	return notImplemented("AddTaskNote")
}

func (*Store) GetTaskNote(context.Context, int64) (domain.TaskNote, error) {
	return domain.TaskNote{}, notImplemented("GetTaskNote")
}

func (*Store) ListTaskNotes(context.Context, int64) ([]domain.TaskNote, error) {
	return nil, notImplemented("ListTaskNotes")
}

func (*Store) UpdateTaskNote(context.Context, *domain.TaskNote) error {
	return notImplemented("UpdateTaskNote")
}

func (*Store) DeleteTaskNote(context.Context, int64) error {
	return notImplemented("DeleteTaskNote")
}

func (*Store) CreateDocument(context.Context, *domain.Document) error {
	return notImplemented("CreateDocument")
}

func (*Store) GetDocument(context.Context, int64) (domain.Document, error) {
	return domain.Document{}, notImplemented("GetDocument")
}

func (*Store) ListDocuments(context.Context, store.DocumentFilter) ([]domain.Document, error) {
	return nil, notImplemented("ListDocuments")
}

func (*Store) UpdateDocument(context.Context, *domain.Document) error {
	return notImplemented("UpdateDocument")
}

func (*Store) SetDocumentArchived(context.Context, int64, time.Time) error {
	return notImplemented("SetDocumentArchived")
}

func (*Store) SetDocumentScope(context.Context, int64, *int64, *int64, string) error {
	return notImplemented("SetDocumentScope")
}

func (*Store) DeleteDocument(context.Context, int64) error {
	return notImplemented("DeleteDocument")
}

func (*Store) SetCreatedAt(context.Context, domain.Kind, int64, time.Time) error {
	return notImplemented("SetCreatedAt")
}

func (*Store) ReplaceChunks(context.Context, store.Owner, []store.Chunk) error {
	return notImplemented("ReplaceChunks")
}

func (*Store) OwnerChunks(context.Context, store.Owner) ([]store.Chunk, error) {
	return nil, notImplemented("OwnerChunks")
}

func (*Store) SetEmbedding(context.Context, int64, string, []float32) error {
	return notImplemented("SetEmbedding")
}

func (*Store) StaleChunks(context.Context, int64, string, int) ([]store.Chunk, error) {
	return nil, notImplemented("StaleChunks")
}

func (*Store) CountStaleChunks(context.Context, int64, string) (int, error) {
	return 0, notImplemented("CountStaleChunks")
}

func (*Store) EmbeddedChunks(context.Context, string, store.ChunkFilter) ([]store.Chunk, error) {
	return nil, notImplemented("EmbeddedChunks")
}

func (*Store) KeywordSearch(context.Context, string, store.ChunkFilter, int) ([]store.KeywordHit, error) {
	return nil, notImplemented("KeywordSearch")
}

func (*Store) CreateImport(context.Context, *domain.Import) error {
	return notImplemented("CreateImport")
}

func (*Store) GetImportByPath(context.Context, int64, string) (domain.Import, error) {
	return domain.Import{}, notImplemented("GetImportByPath")
}

func (*Store) UpdateImport(context.Context, *domain.Import) error {
	return notImplemented("UpdateImport")
}

func (*Store) ListImports(context.Context, int64, []domain.ImportStatus) ([]domain.Import, error) {
	return nil, notImplemented("ListImports")
}

func (*Store) AddImportLink(context.Context, int64, int64, domain.ImportRelation) error {
	return notImplemented("AddImportLink")
}

func (*Store) ListImportLinks(context.Context, int64) ([]domain.ImportLink, error) {
	return nil, notImplemented("ListImportLinks")
}

func (*Store) AppendEvent(context.Context, *event.Event) error {
	return notImplemented("AppendEvent")
}

func (*Store) GetEvent(context.Context, int64, int64) (event.Event, error) {
	return event.Event{}, notImplemented("GetEvent")
}

func (*Store) ListEvents(context.Context, int64, event.Filter) ([]event.Event, error) {
	return nil, notImplemented("ListEvents")
}

func (*Store) MaxEventID(context.Context, int64) (int64, error) {
	return 0, notImplemented("MaxEventID")
}

func (*Store) ConsumerMark(context.Context, int64, string) (int64, bool, error) {
	return 0, false, notImplemented("ConsumerMark")
}

func (*Store) SetConsumerMark(context.Context, int64, string, int64) error {
	return notImplemented("SetConsumerMark")
}

func (*Store) CreateDeliveries(context.Context, []event.Delivery) error {
	return notImplemented("CreateDeliveries")
}

func (*Store) ClaimDeliveries(context.Context, event.ClaimOptions) ([]event.Delivery, error) {
	return nil, notImplemented("ClaimDeliveries")
}

func (*Store) CompleteDelivery(context.Context, int64, time.Time) error {
	return notImplemented("CompleteDelivery")
}

func (*Store) FailDelivery(context.Context, int64, string, time.Time) error {
	return notImplemented("FailDelivery")
}

func (*Store) ReleaseDelivery(context.Context, int64) error {
	return notImplemented("ReleaseDelivery")
}

func (*Store) UpdateDeliveryDue(context.Context, int64, int64, string, time.Time) error {
	return notImplemented("UpdateDeliveryDue")
}

func (*Store) ListDeliveries(context.Context, int64, event.DeliveryFilter) ([]event.Delivery, error) {
	return nil, notImplemented("ListDeliveries")
}

func (*Store) CountDeliveries(context.Context, int64) (event.DeliveryCounts, error) {
	return event.DeliveryCounts{}, notImplemented("CountDeliveries")
}

func (*Store) CreateWebhook(context.Context, *webhook.Subscription) error {
	return notImplemented("CreateWebhook")
}

func (*Store) GetWebhookByName(context.Context, int64, string) (webhook.Subscription, error) {
	return webhook.Subscription{}, notImplemented("GetWebhookByName")
}

func (*Store) ListWebhooks(context.Context, int64, bool) ([]webhook.Subscription, error) {
	return nil, notImplemented("ListWebhooks")
}

func (*Store) SetWebhookActive(context.Context, int64, bool) error {
	return notImplemented("SetWebhookActive")
}

func (*Store) DeleteWebhook(context.Context, int64) error {
	return notImplemented("DeleteWebhook")
}

func (*Store) GetWebhookDelivery(context.Context, int64, int64) (webhook.Delivery, bool, error) {
	return webhook.Delivery{}, false, notImplemented("GetWebhookDelivery")
}

func (*Store) SaveWebhookDelivery(context.Context, *webhook.Delivery) error {
	return notImplemented("SaveWebhookDelivery")
}

func (*Store) ListWebhookDeliveries(context.Context, int64, webhook.DeliveryFilter) ([]webhook.Delivery, error) {
	return nil, notImplemented("ListWebhookDeliveries")
}

func (*Store) GetInitiativeSource(context.Context, int64) (domain.InitiativeSource, error) {
	return domain.InitiativeSource{}, notImplemented("GetInitiativeSource")
}

func (*Store) CreateInitiativeSource(context.Context, *domain.InitiativeSource) error {
	return notImplemented("CreateInitiativeSource")
}

func (*Store) UpdateInitiativeSource(context.Context, *domain.InitiativeSource) error {
	return notImplemented("UpdateInitiativeSource")
}

func (*Store) SetInitiativeSourceCreatedAt(context.Context, int64, time.Time) error {
	return notImplemented("SetInitiativeSourceCreatedAt")
}

func (*Store) ListInitiativeSources(context.Context, int64) ([]domain.InitiativeSource, error) {
	return nil, notImplemented("ListInitiativeSources")
}

func (*Store) ListInitiativeSourcesByIssue(context.Context, int64, string, string, string, int) ([]domain.InitiativeSource, error) {
	return nil, notImplemented("ListInitiativeSourcesByIssue")
}

func (*Store) GetCard(context.Context, domain.Kind, int64, string) (taskmanager.Record, error) {
	return taskmanager.Record{}, notImplemented("GetCard")
}

func (*Store) SaveCard(context.Context, taskmanager.Record) error {
	return notImplemented("SaveCard")
}

func (*Store) ListCards(context.Context, string, domain.Kind) ([]taskmanager.Record, error) {
	return nil, notImplemented("ListCards")
}

func (*Store) ListProjectCards(context.Context, int64) ([]taskmanager.Record, error) {
	return nil, notImplemented("ListProjectCards")
}

func (*Store) DeleteCard(context.Context, domain.Kind, int64, string) error {
	return notImplemented("DeleteCard")
}

func (*Store) ClaimCard(context.Context, domain.Kind, int64, string, time.Time, time.Duration) (bool, error) {
	return false, notImplemented("ClaimCard")
}

func (*Store) CreateCardJob(context.Context, *taskmanager.Job) error {
	return notImplemented("CreateCardJob")
}

func (*Store) GetCardJob(context.Context, int64, int64) (taskmanager.Job, error) {
	return taskmanager.Job{}, notImplemented("GetCardJob")
}

func (*Store) ListCardJobs(context.Context, int64, taskmanager.JobFilter) ([]taskmanager.Job, error) {
	return nil, notImplemented("ListCardJobs")
}

func (*Store) ClaimCardJob(context.Context, int64, time.Time, time.Duration) (taskmanager.Job, bool, error) {
	return taskmanager.Job{}, false, notImplemented("ClaimCardJob")
}

func (*Store) RenewCardJob(context.Context, int64, int, time.Time) error {
	return notImplemented("RenewCardJob")
}

func (*Store) ReleaseCardJob(context.Context, int64, int) error {
	return notImplemented("ReleaseCardJob")
}

func (*Store) FinishCardJob(context.Context, taskmanager.Job) error {
	return notImplemented("FinishCardJob")
}

func (*Store) ListSyncBase(context.Context, int64) ([]store.SyncBaseRow, error) {
	return nil, notImplemented("ListSyncBase")
}

func (*Store) SaveSyncBase(context.Context, int64, []store.SyncBaseRow) error {
	return notImplemented("SaveSyncBase")
}

func (*Store) DeleteSyncBase(context.Context, int64, []store.SyncBaseKey) error {
	return notImplemented("DeleteSyncBase")
}

func (*Store) ListOriginIDs(context.Context, domain.Kind, int64) ([]store.OriginID, error) {
	return nil, notImplemented("ListOriginIDs")
}

func (*Store) ListOriginIDsByProject(context.Context, int64) ([]store.OriginID, error) {
	return nil, notImplemented("ListOriginIDsByProject")
}

func (*Store) SaveOriginIDs(context.Context, []store.OriginID) error {
	return notImplemented("SaveOriginIDs")
}

func (*Store) DeleteOriginIDs(context.Context, []store.OriginID) error {
	return notImplemented("DeleteOriginIDs")
}

func (*Store) EnqueueIndex(context.Context, int64, store.Owner, time.Time) error {
	return notImplemented("EnqueueIndex")
}

func (*Store) ClaimIndexItems(context.Context, store.ClaimIndexOptions) ([]store.IndexItem, error) {
	return nil, notImplemented("ClaimIndexItems")
}

func (*Store) CompleteIndexItem(context.Context, int64) error {
	return notImplemented("CompleteIndexItem")
}

func (*Store) FailIndexItem(context.Context, int64, string, time.Time) error {
	return notImplemented("FailIndexItem")
}

func (*Store) ReleaseIndexItem(context.Context, int64) error {
	return notImplemented("ReleaseIndexItem")
}

func (*Store) CompleteIndexOwner(context.Context, store.Owner) error {
	return notImplemented("CompleteIndexOwner")
}

func (*Store) FailIndexOwner(context.Context, store.Owner, string, time.Time) error {
	return notImplemented("FailIndexOwner")
}

func (*Store) ListIndexItems(context.Context, int64, bool, int) ([]store.IndexItem, error) {
	return nil, notImplemented("ListIndexItems")
}

func (*Store) CountIndexQueue(context.Context, int64) (int, error) {
	return 0, notImplemented("CountIndexQueue")
}
