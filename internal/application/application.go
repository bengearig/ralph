// Package application defines what the CLI and the MCP server ask of ralph.
// Views and inputs are those of internal/service.
package application

import (
	"context"
	"time"

	"github.com/bengearig/ralph/internal/cards"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/webhook"
)

// Application is the use cases of one project.
type Application interface {
	Planning
	Knowledge
	GitRecords
	Sources
	Imports
	Webhooks
	Project
	Search
	Cards
	ClaimRecords
}

var _ Application = (*service.Service)(nil)

// Planning is initiatives, milestones, tasks and their notes.
type Planning interface {
	CreateInitiative(ctx context.Context, in service.InitiativeInput) (service.InitiativeView, error)
	GetInitiative(ctx context.Context, id int64) (service.InitiativeView, error)
	ListInitiatives(ctx context.Context, opts service.ListOptions) ([]service.InitiativeView, error)
	UpdateInitiative(ctx context.Context, id int64, p service.InitiativePatch) (service.InitiativeView, error)
	ArchiveInitiative(ctx context.Context, id int64, choice service.DocumentChoice) (service.InitiativeView, error)
	UnarchiveInitiative(ctx context.Context, id int64) (service.InitiativeView, error)
	DeleteInitiative(ctx context.Context, id int64, force bool) (service.DeleteView, error)

	CreateMilestone(ctx context.Context, in service.MilestoneInput) (service.MilestoneView, error)
	GetMilestone(ctx context.Context, id int64) (service.MilestoneView, error)
	ListMilestones(ctx context.Context, initiativeID int64, opts service.ListOptions) ([]service.MilestoneView, error)
	UpdateMilestone(ctx context.Context, id int64, p service.MilestonePatch) (service.MilestoneView, error)
	DeleteMilestone(ctx context.Context, id int64, force bool) (service.DeleteView, error)

	CreateTask(ctx context.Context, in service.TaskInput) (service.TaskView, error)
	CreateOneOff(ctx context.Context, in service.OneOffInput) (service.TaskView, error)
	ConvertOneOff(ctx context.Context, taskID int64, in service.ConvertInput) (service.ConvertedOneOff, error)
	GetTask(ctx context.Context, id int64) (service.TaskView, error)
	ListTasks(ctx context.Context, f service.TaskFilter) ([]service.TaskView, error)
	NextTask(ctx context.Context, milestoneID int64) (*service.TaskView, error)
	UpdateTask(ctx context.Context, id int64, p service.TaskPatch) (service.TaskView, error)
	SetTaskStatus(ctx context.Context, id int64, to domain.Status, reason string) (service.TaskView, error)
	AddTaskNote(ctx context.Context, id int64, kind domain.NoteKind, body string) (service.TaskView, error)
	DeleteTask(ctx context.Context, id int64, force bool) (service.DeleteView, error)
	DeleteNote(ctx context.Context, id int64) (service.DeleteView, error)

	WorkMilestone(ctx context.Context, id int64) (service.MilestoneView, error)
	WorkMilestones(ctx context.Context, initiativeID int64, opts service.ListOptions) ([]service.MilestoneView, error)
	WorkTasks(ctx context.Context, f service.TaskFilter) ([]service.TaskView, error)

	ResolveWork(ctx context.Context, id string) (service.Work, error)
	WorkOf(ctx context.Context, milestoneID int64) (service.Work, error)
	Status(ctx context.Context, initiativeID int64, opts service.ListOptions) (service.StatusView, error)
	PreviewDelete(ctx context.Context, kind domain.Kind, id int64, force bool) (service.DeleteView, error)

	CheckReceive(asTask bool) error
	CheckInitiativeWritable(ctx context.Context, id int64) error
	CheckMilestoneWritable(ctx context.Context, id int64) error
}

// Knowledge is documents.
type Knowledge interface {
	CreateDocument(ctx context.Context, in service.DocumentInput) (service.DocumentView, error)
	GetDocument(ctx context.Context, id int64) (service.DocumentView, error)
	ListDocuments(ctx context.Context, f service.DocumentFilter) ([]service.DocumentView, error)
	UpdateDocument(ctx context.Context, id int64, p service.DocumentPatch) (service.DocumentView, error)
	PromoteDocument(ctx context.Context, id int64, slug string) (service.DocumentView, error)
	ReturnDocument(ctx context.Context, id int64, slug string) (service.DocumentView, error)
	ArchiveDocument(ctx context.Context, id int64) (service.DocumentView, error)
	UnarchiveDocument(ctx context.Context, id int64) (service.DocumentView, error)
	DeleteDocument(ctx context.Context, id int64) (service.DeleteView, error)
}

// GitRecords is what work in a checkout reads and records about repositories,
// branches, commits and pull requests.
type GitRecords interface {
	MilestoneRepository(ctx context.Context, milestoneID int64) (service.RepositoryView, error)
	InitiativeGit(ctx context.Context, initiativeID int64) (domain.InitiativeGit, error)
	MilestoneInitiativeGit(ctx context.Context, milestoneID int64) (domain.InitiativeGit, error)
	RecordMilestoneGit(ctx context.Context, milestoneID int64, g domain.MilestoneGit) error
	RecordMilestoneHead(ctx context.Context, milestoneID int64, head string) error
	RecordInitiativeGit(ctx context.Context, initiativeID int64, g domain.InitiativeGit) error
	ClearInitiativeGit(ctx context.Context, initiativeID int64) error
	RecordTaskCommit(ctx context.Context, taskID int64, hash string) error
	ReopenTask(ctx context.Context, id int64, reason string) (service.TaskView, error)
	ApplyDriftResolution(ctx context.Context, milestoneID int64, r service.DriftResolution) error
	RecordMilestonePullRequest(ctx context.Context, milestoneID int64, rec domain.PullRequestRecord) error
	ClearMilestonePullRequest(ctx context.Context, milestoneID int64) (domain.PullRequestRecord, error)
	RecordMilestoneMerged(ctx context.Context, milestoneID int64, at time.Time) (bool, error)
	PullRequestLink(ctx context.Context, milestoneID int64) (taskmanager.PullRequestLink, bool, error)
}

// Sources is the issues work was written from.
type Sources interface {
	CreateInitiativeFromIssue(ctx context.Context, issue issuetracker.Issue) (service.InitiativeView, error)
	CreateOneOffFromIssue(ctx context.Context, issue issuetracker.Issue) (service.TaskView, error)
	GetSource(ctx context.Context, initiativeID int64) (service.SourceView, bool, error)
	ResolveSource(ctx context.Context, id string) (service.SourceTarget, error)
	SourceInitiatives(ctx context.Context, opts service.ListOptions) ([]int64, error)
	SourceOneOffs(ctx context.Context) ([]service.SourceTarget, error)
	CheckSource(ctx context.Context, initiativeID int64, tracker issuetracker.Tracker, now time.Time) (service.CheckResult, error)
	AcceptSource(ctx context.Context, initiativeID int64, tracker issuetracker.Tracker, now time.Time) (service.SourceView, error)
	RefreshSourceKeepingBrief(ctx context.Context, initiativeID int64, tracker issuetracker.Tracker, now time.Time) (service.RefreshResult, error)
	IssueFullyMerged(ctx context.Context, ref issuetracker.Ref) (bool, error)
	StatusComment(ctx context.Context, initiativeID int64) (service.StatusComment, error)
	InitiativeOf(ctx context.Context, e event.Event) (int64, bool, error)
}

// Imports is files and tasks brought in from outside.
type Imports interface {
	QueueImports(ctx context.Context, files []service.ImportFile, progress service.ImportProgress) ([]service.ImportOutcome, error)
	ImportAsNew(ctx context.Context, files []service.ImportFile, opts service.AsNewOptions) ([]service.AsNewOutcome, error)
	ListImports(ctx context.Context, statuses []domain.ImportStatus) ([]service.ImportView, error)
	GetImport(ctx context.Context, path string) (service.ImportView, error)
	ResolveImport(ctx context.Context, path string, status domain.ImportStatus, note string, links []service.ImportLinkInput) (service.ImportView, error)
	ImportTask(ctx context.Context, in service.ImportTaskInput) (service.TaskView, error)
}

// Webhooks is the project's webhook subscriptions and their deliveries.
type Webhooks interface {
	AddWebhook(ctx context.Context, in service.AddWebhookInput) (service.WebhookView, error)
	ListWebhooks(ctx context.Context) ([]service.WebhookView, error)
	RemoveWebhook(ctx context.Context, name string) error
	SetWebhookActive(ctx context.Context, name string, active bool) (service.WebhookView, error)
	ListWebhookDeliveries(ctx context.Context, name string, onlyFailed bool, limit int) ([]service.WebhookDeliveryView, error)
	PingWebhook(ctx context.Context, name string, sender *webhook.Sender, env func(string) (string, bool)) (webhook.Result, error)
}

// Project is the project and its repositories.
type Project interface {
	GetProject(ctx context.Context) (service.ProjectView, error)
	AddRepository(ctx context.Context, in service.RepositoryInput) (service.RepositoryView, error)
	UpdateRepository(ctx context.Context, id int64, p service.RepositoryPatch) (service.RepositoryView, error)
	SetPrimaryRepository(ctx context.Context, id int64) (service.RepositoryView, error)
	RemoveRepository(ctx context.Context, id int64) error
	CheckProjectWritable(ctx context.Context) error
}

// ClaimRecords is the claims recorded on the project's milestones.
type ClaimRecords interface {
	ListClaims(ctx context.Context) ([]service.ClaimView, error)
	ForceReleaseClaim(ctx context.Context, milestoneID int64) (*service.ClaimView, error)
}

// Search finds work and documents.
type Search interface {
	Search(ctx context.Context, in service.SearchInput) (service.SearchView, error)
}

// CardOperations brings the task manager's cards and the plan into line, and
// lists the card records.
type CardOperations interface {
	SyncCards(ctx context.Context, o cards.SyncOptions) (cards.SyncReport, error)
	ReconcileCards(ctx context.Context, o cards.ReconcileOptions) (cards.ReconcileReport, error)
	ListCardRecords(ctx context.Context, kind domain.Kind) ([]service.CardRecordView, error)
}

// PlanExport produces the files of the plan, for the clone to write. When an
// identifier has to be made for its ID file, it is not one in taken.
type PlanExport interface {
	PlanFiles(ctx context.Context, taken map[string]bool) (planfile.Plan, error)
}

// Cards is what task manager cards and card keys are built from.
type Cards interface {
	CardKey(ctx context.Context, kind domain.Kind, id int64) (string, error)
	CardRequest(ctx context.Context, kind domain.Kind, id int64) (service.CardSource, error)
	StoreID(ctx context.Context, create bool) (id, source string, err error)
	InAnotherProject(ctx context.Context, kind domain.Kind, id int64) (bool, error)
}
