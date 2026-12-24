package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/taskmanager"
)

func TestSentinelErrors(t *testing.T) {
	t.Parallel()

	if errors.Is(ErrNotFound, ErrConflict) || errors.Is(ErrConflict, ErrNotFound) {
		t.Fatal("ErrNotFound and ErrConflict must be different")
	}
	if got := ErrNotFound.Error(); got != "not found" {
		t.Errorf("ErrNotFound message = %q", got)
	}
	if got := ErrConflict.Error(); got != "conflict" {
		t.Errorf("ErrConflict message = %q", got)
	}
	for _, sentinel := range []error{ErrNotFound, ErrConflict} {
		wrapped := fmt.Errorf("outer: %w", fmt.Errorf("inner: %w", sentinel))
		if !errors.Is(wrapped, sentinel) {
			t.Errorf("errors.Is lost %v through wrapping", sentinel)
		}
	}
}

func TestStoreMethodSet(t *testing.T) {
	t.Parallel()

	want := []string{
		"AddImportLink", "AddTaskNote", "ClearInitiativeImplicit", "Close", "CountStaleChunks", "CreateDocument", "CreateImport", "CreateInitiative", "CreateMilestone",
		"CreateProject", "CreateRepository", "CreateTask", "DeleteDocument",
		"DeleteInitiative", "DeleteMilestone", "DeleteRepository", "DeleteTask", "DeleteProject",
		"DeleteTaskNote", "GetDocument", "GetImportByPath", "GetInitiative", "GetMeta", "GetMilestone",
		"GetProject", "GetProjectBySlug", "GetRepository", "GetTask", "GetTaskNote",
		"HasEmbeddedChunks", "InTx", "KeywordSearch", "ListDependents", "ListDocuments", "ListImportLinks", "ListImports", "ListInitiatives",
		"ListMilestoneDependencies", "ListMilestones", "ListProjects",
		"ListRepositories", "ListTaskNotes", "ListTasks", "OwnerChunks", "ReplaceChunks",
		"SetDocumentArchived",
		"SetDocumentScope", "SetEmbedding", "SetInitiativeArchived", "SetProjectArchived", "SetInitiativeGit", "SetMetaIfAbsent",
		"SetMilestoneDependencies", "SetMilestoneGit", "SetMilestoneMerged", "SetMilestonePullRequest",
		"SetPrimaryRepository", "SetTaskCommit", "SimilarChunks", "StaleChunks", "UpdateDocument", "UpdateImport", "UpdateInitiative",
		"UpdateMilestone", "UpdateProject", "UpdateRepository", "UpdateTask",
		"AppendEvent", "ClaimDeliveries", "CompleteDelivery", "ConsumerMark", "CreateDeliveries", "FailDelivery",
		"GetEvent", "ListDeliveries", "UpdateDeliveryDue", "ListEvents", "MaxEventID", "CountDeliveries", "SetConsumerMark",
		"ReleaseDelivery", "ReleaseIndexItem",
		"ClaimIndexItems", "ListIndexItems", "CompleteIndexItem", "CompleteIndexOwner", "CountIndexQueue", "EnqueueIndex", "FailIndexItem", "FailIndexOwner",
		"CreateWebhook", "GetWebhookByName", "ListWebhooks", "SetWebhookActive", "DeleteWebhook",
		"GetWebhookDelivery", "SaveWebhookDelivery", "ListWebhookDeliveries",
		"GetCard", "SaveCard", "ListCards", "ListProjectCards", "DeleteCard", "ClaimCard",
		"ClaimMilestone", "GetMilestoneClaim", "ListMilestoneClaims", "DeleteMilestoneClaim",
		"CreateCardJob", "GetCardJob", "ListCardJobs", "ClaimCardJob", "RenewCardJob", "ReleaseCardJob", "FinishCardJob",
		"ReplaceMilestoneMerged", "SetCreatedAt", "SetInitiativeImplicit", "SetInitiativeSourceCreatedAt",
		"SetMilestoneInitiative", "SetTaskMilestone", "UpdateTaskNote",
		"HighestIDs", "ListAllCards", "ListAllOriginIDs", "ListDependencyRows", "ListMeta",
		"ListSyncBase", "SaveSyncBase", "DeleteSyncBase", "ListOriginIDs", "ListOriginIDsByProject", "SaveOriginIDs", "DeleteOriginIDs", "GetInitiativeSource", "CreateInitiativeSource", "UpdateInitiativeSource", "ListInitiativeSources", "ListInitiativeSourcesByIssue",
	}
	sort.Strings(want)

	typ := reflect.TypeOf((*Store)(nil)).Elem()
	got := make([]string, 0, typ.NumMethod())
	ctxType := reflect.TypeOf((*context.Context)(nil)).Elem()
	for i := range typ.NumMethod() {
		m := typ.Method(i)
		got = append(got, m.Name)
		if m.Name == "Close" {
			if m.Type.NumIn() != 0 {
				t.Errorf("Close takes %d parameters, want none", m.Type.NumIn())
			}
			continue
		}
		if m.Type.NumIn() == 0 || m.Type.In(0) != ctxType {
			t.Errorf("%s does not take context.Context first", m.Name)
		}
	}
	sort.Strings(got)

	if !reflect.DeepEqual(got, want) {
		t.Errorf("method set mismatch\n got: %v\nwant: %v", got, want)
	}
}

func TestRestorerIsSeparateFromStore(t *testing.T) {
	t.Parallel()

	var _ Restorer = restorerStub{}
	_ = PlanSnapshot{
		ProjectID:    1,
		Initiatives:  []domain.Initiative{{ID: 1}},
		Milestones:   []domain.Milestone{{ID: 1}},
		Dependencies: []MilestoneDependency{{MilestoneID: 2, DependsOnID: 1, CreatedAt: time.Time{}}},
		Tasks:        []domain.Task{{ID: 1}},
		Notes:        []domain.TaskNote{{ID: 1}},
		Documents:    []domain.Document{{ID: 1}},
		Imports:      []domain.Import{{ID: 1}},
		ImportLinks:  []ImportLinkRow{{ImportID: 1, DocumentID: 1, Relation: domain.ImportCreated}},
		Meta:         map[string]string{"k": "v"},
		Sequences:    map[string]int64{"tasks": 1},
	}
	if _, ok := reflect.TypeOf((*Store)(nil)).Elem().MethodByName("RestorePlan"); ok {
		t.Error("Store must not include RestorePlan")
	}
}

type restorerStub struct{}

func (restorerStub) RestorePlan(context.Context, PlanSnapshot) error { return nil }

func (restorerStub) RestoreDatabase(context.Context, DatabaseSnapshot) error { return nil }

func (restorerStub) CheckDatabaseRestore(context.Context, DatabaseSnapshot) error { return nil }

func (restorerStub) ListOrphanCards(context.Context, int64) ([]taskmanager.Record, error) {
	return nil, nil
}
