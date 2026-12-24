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

func (*Store) GetEvent(context.Context, int64, int64) (event.Event, error) {
	return event.Event{}, notImplemented("GetEvent")
}

func (*Store) ListEvents(context.Context, int64, event.Filter) ([]event.Event, error) {
	return nil, notImplemented("ListEvents")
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

func (*Store) GetWebhookByName(context.Context, int64, string) (webhook.Subscription, error) {
	return webhook.Subscription{}, notImplemented("GetWebhookByName")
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
