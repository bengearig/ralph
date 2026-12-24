// Package store defines the persistence port every store adapter implements.
package store

import (
	"context"
	"errors"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/webhook"
)

var (
	// ErrNotFound is returned when a row, or a parent a create refers to, does
	// not exist, and by GetMeta when the key is absent.
	ErrNotFound = errors.New("not found")

	// ErrConflict is returned when a write would break a uniqueness scope (a
	// slug, a repository name, a stable ID) or a deletion guard (a primary
	// repository, or one a milestone references).
	ErrConflict = errors.New("conflict")

	// ErrBusy is returned when a write gave up waiting for another process's
	// lock on the database.
	ErrBusy = errors.New("the database is busy: another process is writing to it; try again")
)

// ImplicitMode selects by the implicit flag of an initiative, which a
// milestone or task takes from its initiative.
type ImplicitMode int

const (
	// ImplicitAny selects implicit and normal rows alike.
	ImplicitAny ImplicitMode = iota
	// ImplicitExclude drops rows of implicit initiatives.
	ImplicitExclude
	// ImplicitOnly keeps only rows of implicit initiatives.
	ImplicitOnly
)

// InitiativeFilter selects initiatives. ProjectID is required and non-zero.
type InitiativeFilter struct {
	ProjectID int64
	// ExcludeArchived drops archived initiatives.
	ExcludeArchived bool
	// Implicit selects by the implicit flag.
	Implicit ImplicitMode
}

// MilestoneFilter selects milestones. ProjectID is required and non-zero.
type MilestoneFilter struct {
	ProjectID int64
	// InitiativeID zero means every initiative of the project.
	InitiativeID int64
	// ExcludeArchived drops milestones of archived initiatives.
	ExcludeArchived bool
	// Implicit selects by the implicit flag of the initiative.
	Implicit ImplicitMode
}

// TaskFilter selects tasks. ProjectID is required and non-zero.
type TaskFilter struct {
	ProjectID int64
	// InitiativeID zero means every initiative of the project.
	InitiativeID int64
	// MilestoneID zero means every milestone.
	MilestoneID int64
	// Statuses, when non-empty, keeps only tasks in one of these statuses.
	Statuses []domain.Status
	// ExcludeArchived drops tasks of archived initiatives.
	ExcludeArchived bool
	// Implicit selects by the implicit flag of the initiative.
	Implicit ImplicitMode
}

// DocumentFilter selects documents. ProjectID is required and non-zero.
type DocumentFilter struct {
	ProjectID int64
	// InitiativeID, when non-zero and ProjectOnly is false, selects that
	// initiative's documents.
	InitiativeID int64
	// ProjectOnly selects project-wide documents.
	ProjectOnly bool
	// Kind zero means any kind.
	Kind domain.DocKind
	// ExcludeArchived drops archived documents and documents of archived
	// initiatives.
	ExcludeArchived bool
}

// Owner identifies the entity whose text a chunk indexes. Kind is initiative,
// milestone, task or document.
type Owner struct {
	Kind domain.Kind
	ID   int64
}

// Chunk is one indexed piece of an owner's text, with its optional embedding.
type Chunk struct {
	ID    int64
	Owner Owner
	// InitiativeID is the owner's initiative, or the owner itself for an
	// initiative; zero for a project-wide document.
	InitiativeID int64
	// Seq is the chunk's zero-based position among its owner's chunks.
	Seq         int
	Text        string
	ContentHash string
	// Model names the model that made Embedding; empty without an embedding.
	Model string
	// Embedding is nil when the chunk is not embedded.
	Embedding []float32
}

// ChunkFilter selects chunks. ProjectID is required and non-zero.
type ChunkFilter struct {
	ProjectID int64
	// Kinds, when non-empty, keeps only chunks of owners of these kinds.
	Kinds []domain.Kind
	// InitiativeID zero means every initiative of the project and project-wide
	// documents.
	InitiativeID int64
	// ExcludeArchived drops chunks of archived initiatives and of their
	// milestones, tasks and documents, and of archived documents.
	ExcludeArchived bool
}

// IndexItem is one owner queued for embedding in the index inbox, with its
// retry state.
type IndexItem struct {
	ID            int64
	ProjectID     int64
	Owner         Owner
	QueuedAt      time.Time
	Attempts      int
	LastError     string
	NextAttemptAt time.Time
	ClaimedUntil  time.Time
}

// ClaimIndexOptions selects the index inbox rows to claim. A claim lasts Lease
// from Now. A Limit of 0 means no limit. IgnoreWait also claims rows whose next
// attempt is still in the future. Only rows with an ID above AfterID are
// claimed, 0 meaning every row.
type ClaimIndexOptions struct {
	ProjectID  int64
	Now        time.Time
	Lease      time.Duration
	Limit      int
	IgnoreWait bool
	AfterID    int64
}

// KeywordHit is a chunk found by keyword search. A higher Score is better.
type KeywordHit struct {
	Chunk Chunk
	Score float64
}

// SimilarHit is an owner's chunk nearest a query vector. Score is their cosine
// similarity; a higher one is better.
type SimilarHit struct {
	Chunk Chunk
	Score float64
}

// ProjectContents counts what DeleteProject removed, by resource. Initiatives
// and Milestones leave out the implicit ones, which only hold a one-off task.
type ProjectContents struct {
	Repositories, Initiatives, Milestones, Tasks, Notes, Documents int
	Imports, Sources, Cards, CardJobs, Events, Webhooks, Grants    int
}

// Store is the persistence port. Unless stated otherwise: a create validates
// the entity first (a failure wraps domain.ErrInvalid and writes nothing), sets
// ID, CreatedAt and UpdatedAt from the store clock in UTC, fills an empty
// StableID, updates the struct passed in (a create of an initiative,
// milestone, task, note, document or initiative source keeps a non-zero
// CreatedAt), returns ErrNotFound for a missing
// parent and ErrConflict for a duplicate within a uniqueness scope; an update or
// setter on a missing row returns ErrNotFound; every list filter needs a
// non-zero ProjectID, else the error wraps domain.ErrInvalid. Times read back
// are UTC with nanosecond precision. An adapter is safe for use from several
// processes on one database.
type Store interface {
	// CreateProject stores a project. The slug is unique in the database.
	CreateProject(ctx context.Context, p *domain.Project) error
	// GetProject returns the project with the ID.
	GetProject(ctx context.Context, id int64) (domain.Project, error)
	// GetProjectBySlug returns the project with the slug.
	GetProjectBySlug(ctx context.Context, slug string) (domain.Project, error)
	// ListProjects returns every project in ascending ID order.
	ListProjects(ctx context.Context) ([]domain.Project, error)
	// UpdateProject writes the name and sets UpdatedAt. It never changes the
	// ID, StableID, slug, CreatedAt or ArchivedAt.
	UpdateProject(ctx context.Context, p *domain.Project) error
	// SetProjectArchived sets the archive time; a zero time clears it.
	// UpdatedAt is unchanged. A create always stores an active project.
	SetProjectArchived(ctx context.Context, id int64, at time.Time) error
	// DeleteProject removes, in one transaction, the project and every row that
	// belongs to it, directly or through another row, its grants included.
	// Principals and keys stay. It records no event. Card records of resources
	// deleted earlier go too. Guards belong to the caller. A missing project
	// returns ErrNotFound.
	DeleteProject(ctx context.Context, id int64) (ProjectContents, error)

	// CreateRepository binds a repository to a project; the name is unique in
	// the project. The first repository of a project is stored as primary
	// whatever its flag says; creating a primary clears the previous one in the
	// same transaction.
	CreateRepository(ctx context.Context, r *domain.Repository) error
	// GetRepository returns the repository with the ID.
	GetRepository(ctx context.Context, id int64) (domain.Repository, error)
	// ListRepositories returns a project's repositories in ascending ID order.
	ListRepositories(ctx context.Context, projectID int64) ([]domain.Repository, error)
	// UpdateRepository writes the name, remote URL and base branch. It never
	// changes the ID, StableID, CreatedAt or project.
	UpdateRepository(ctx context.Context, r *domain.Repository) error
	// SetPrimaryRepository makes the repository its project's primary and
	// clears the previous primary in the same transaction.
	SetPrimaryRepository(ctx context.Context, id int64) error
	// DeleteRepository deletes a repository. It returns ErrConflict when a
	// milestone references the repository or it is the project's primary.
	DeleteRepository(ctx context.Context, id int64) error

	// ClaimMilestone stores the claim, replacing one of the same holder, unless
	// another holder has the milestone. Either way it returns the claim the
	// milestone then has, with the principal's name. A zero StartedAt is set
	// from the store clock. A missing milestone or principal returns
	// ErrNotFound.
	ClaimMilestone(ctx context.Context, c domain.MilestoneClaim) (domain.MilestoneClaim, error)
	// GetMilestoneClaim returns the milestone's claim, or ErrNotFound when it
	// has none.
	GetMilestoneClaim(ctx context.Context, milestoneID int64) (domain.MilestoneClaim, error)
	// ListMilestoneClaims returns the claims on the project's milestones in
	// ascending milestone ID order. The result is never nil.
	ListMilestoneClaims(ctx context.Context, projectID int64) ([]domain.MilestoneClaim, error)
	// DeleteMilestoneClaim removes the milestone's claim, or returns ErrNotFound
	// when it has none. Deleting the milestone removes it too.
	DeleteMilestoneClaim(ctx context.Context, milestoneID int64) error

	// CreateInitiative stores an initiative; the slug is unique in the project.
	CreateInitiative(ctx context.Context, i *domain.Initiative) error
	// GetInitiative returns the initiative with the ID.
	GetInitiative(ctx context.Context, id int64) (domain.Initiative, error)
	// ListInitiatives returns the filtered initiatives in ascending ID order.
	ListInitiatives(ctx context.Context, f InitiativeFilter) ([]domain.Initiative, error)
	// UpdateInitiative writes the slug, title, brief, parent card and sprint,
	// and sets UpdatedAt. It never changes the git record.
	UpdateInitiative(ctx context.Context, i *domain.Initiative) error
	// SetInitiativeGit records the initiative's git state; a zero record
	// clears it. UpdatedAt is unchanged.
	SetInitiativeGit(ctx context.Context, id int64, g domain.InitiativeGit) error
	// SetInitiativeArchived sets the archive time; a zero time clears it.
	// UpdatedAt is unchanged.
	SetInitiativeArchived(ctx context.Context, id int64, at time.Time) error
	// ClearInitiativeImplicit clears the implicit marker. UpdatedAt is
	// unchanged.
	ClearInitiativeImplicit(ctx context.Context, id int64) error
	// SetInitiativeImplicit sets the implicit marker. UpdatedAt is unchanged.
	SetInitiativeImplicit(ctx context.Context, id int64) error
	// DeleteInitiative deletes the initiative with its milestones, tasks, notes
	// and initiative documents. A project-wide document whose origin is this
	// initiative keeps existing with the origin cleared. Guards belong to the
	// service layer.
	DeleteInitiative(ctx context.Context, id int64) error

	// CreateMilestone stores a milestone; the slug is unique in the initiative.
	// A set RepositoryID must belong to the initiative's project, else the error
	// wraps domain.ErrInvalid.
	CreateMilestone(ctx context.Context, m *domain.Milestone) error
	// GetMilestone returns the milestone with the ID.
	GetMilestone(ctx context.Context, id int64) (domain.Milestone, error)
	// ListMilestones returns the filtered milestones ordered by initiative ID,
	// position, then ID.
	ListMilestones(ctx context.Context, f MilestoneFilter) ([]domain.Milestone, error)
	// UpdateMilestone writes the repository, slug, title, description and
	// position, and sets UpdatedAt. It never changes the git or pull request
	// record.
	UpdateMilestone(ctx context.Context, m *domain.Milestone) error
	// SetMilestoneGit records the milestone's git state. UpdatedAt is unchanged.
	SetMilestoneGit(ctx context.Context, id int64, g domain.MilestoneGit) error
	// SetMilestonePullRequest records the pull request; a zero record clears
	// it. UpdatedAt is unchanged.
	SetMilestonePullRequest(ctx context.Context, id int64, rec domain.PullRequestRecord) error
	// SetMilestoneMerged records when the milestone merged into the base
	// branch. A milestone already merged keeps its first time. UpdatedAt is
	// unchanged.
	SetMilestoneMerged(ctx context.Context, id int64, at time.Time) error
	// ReplaceMilestoneMerged writes the merge time whatever it was; a zero time
	// clears it. UpdatedAt is unchanged.
	ReplaceMilestoneMerged(ctx context.Context, id int64, at time.Time) error
	// SetMilestoneInitiative moves the milestone to another initiative of the
	// same project (another project's wraps domain.ErrInvalid). It returns
	// ErrConflict when the slug is taken there. UpdatedAt is unchanged.
	SetMilestoneInitiative(ctx context.Context, id, initiativeID int64) error
	// DeleteMilestone deletes the milestone with its tasks, notes and
	// dependency edges in both directions.
	DeleteMilestone(ctx context.Context, id int64) error
	// SetMilestoneDependencies replaces the whole set of milestones this one
	// depends on; an empty slice clears it and duplicates are stored once. A
	// self-dependency wraps domain.ErrInvalid; a missing milestone on either
	// side returns ErrNotFound. Cycles are the service's concern.
	SetMilestoneDependencies(ctx context.Context, milestoneID int64, dependsOn []int64) error
	// ListMilestoneDependencies maps each dependent milestone to the milestones
	// it depends on, ascending, for the milestones of one initiative, or of the
	// whole project when initiativeID is 0.
	ListMilestoneDependencies(ctx context.Context, projectID, initiativeID int64) (map[int64][]int64, error)
	// ListDependents returns the milestones that depend on the milestone, in
	// ascending order.
	ListDependents(ctx context.Context, milestoneID int64) ([]int64, error)
	// ListDependencyRows returns every dependency in the database, of every
	// project, ordered by milestone then dependency. The result is never nil.
	ListDependencyRows(ctx context.Context) ([]MilestoneDependency, error)

	// CreateTask stores a task under its milestone.
	CreateTask(ctx context.Context, t *domain.Task) error
	// GetTask returns the task with the ID.
	GetTask(ctx context.Context, id int64) (domain.Task, error)
	// ListTasks returns the filtered tasks ordered by initiative ID, milestone
	// position, task position, then ID.
	ListTasks(ctx context.Context, f TaskFilter) ([]domain.Task, error)
	// UpdateTask writes the title, description, acceptance criteria, status,
	// position, failure count and blocked reason, and sets UpdatedAt. It never
	// changes the commit.
	UpdateTask(ctx context.Context, t *domain.Task) error
	// SetTaskCommit records the task's commit hash. UpdatedAt is unchanged.
	SetTaskCommit(ctx context.Context, id int64, hash string) error
	// SetTaskMilestone moves the task to another milestone of the same project
	// (another project's wraps domain.ErrInvalid). UpdatedAt is unchanged.
	SetTaskMilestone(ctx context.Context, id, milestoneID int64) error
	// DeleteTask deletes the task with its notes.
	DeleteTask(ctx context.Context, id int64) error
	// AddTaskNote stores a note under its task.
	AddTaskNote(ctx context.Context, n *domain.TaskNote) error
	// GetTaskNote returns the note with the ID.
	GetTaskNote(ctx context.Context, id int64) (domain.TaskNote, error)
	// ListTaskNotes returns a task's notes in ascending ID order.
	ListTaskNotes(ctx context.Context, taskID int64) ([]domain.TaskNote, error)
	// UpdateTaskNote writes the task, kind and body.
	UpdateTaskNote(ctx context.Context, n *domain.TaskNote) error
	// DeleteTaskNote deletes the note.
	DeleteTaskNote(ctx context.Context, id int64) error

	// CreateDocument stores a document. The slug is unique within its scope: the
	// project for a project-wide document, the initiative for an initiative
	// document.
	CreateDocument(ctx context.Context, d *domain.Document) error
	// GetDocument returns the document with the ID.
	GetDocument(ctx context.Context, id int64) (domain.Document, error)
	// ListDocuments returns the filtered documents in ascending ID order.
	ListDocuments(ctx context.Context, f DocumentFilter) ([]domain.Document, error)
	// UpdateDocument writes the kind, slug, title and body, and sets UpdatedAt.
	UpdateDocument(ctx context.Context, d *domain.Document) error
	// SetDocumentArchived sets the archive time; a zero time clears it.
	// UpdatedAt is unchanged.
	SetDocumentArchived(ctx context.Context, id int64, at time.Time) error
	// SetDocumentScope moves the document to the initiative, or project-wide
	// when initiativeID is nil, with the given origin initiative, and sets the
	// slug when it is not empty. It bumps UpdatedAt and returns ErrConflict when
	// the slug is taken in the new scope.
	SetDocumentScope(ctx context.Context, id int64, initiativeID, originInitiativeID *int64, slug string) error
	// DeleteDocument deletes the document.
	DeleteDocument(ctx context.Context, id int64) error
	// SetCreatedAt rewrites the creation time of an initiative, milestone, task,
	// note or document. Another kind or a zero time wraps domain.ErrInvalid.
	// UpdatedAt is unchanged.
	SetCreatedAt(ctx context.Context, kind domain.Kind, id int64, at time.Time) error

	// ReplaceChunks stores the chunks as the owner's complete set, in the given
	// order. It sets each chunk's ID, Owner, Seq (its index) and InitiativeID. A
	// chunk without an embedding of its own takes the embedding and model of one
	// of the owner's previous embedded chunks with the same ContentHash, and the
	// slice reflects that. The owner kind must be initiative, milestone, task or
	// document, else the error wraps domain.ErrInvalid; a missing owner returns
	// ErrNotFound. An empty slice removes the owner's chunks.
	ReplaceChunks(ctx context.Context, owner Owner, chunks []Chunk) error
	// OwnerChunks returns the owner's chunks in ascending Seq order.
	OwnerChunks(ctx context.Context, owner Owner) ([]Chunk, error)
	// SetEmbedding stores the model and vector of a chunk. An empty vector wraps
	// domain.ErrInvalid; a missing chunk returns ErrNotFound.
	SetEmbedding(ctx context.Context, chunkID int64, model string, vec []float32) error
	// StaleChunks returns the project's chunks without an embedding or embedded
	// by another model, in ascending ID order. A limit of 0 means all.
	StaleChunks(ctx context.Context, projectID int64, model string, limit int) ([]Chunk, error)
	// CountStaleChunks counts the chunks StaleChunks would return without a limit.
	CountStaleChunks(ctx context.Context, projectID int64, model string) (int, error)
	// SimilarChunks returns, for each of up to limit owners, the filtered chunk
	// embedded by the model with the highest cosine similarity to query,
	// skipping vectors of another length. Hits are ordered by score descending,
	// then owner kind and ID; of one owner's equal chunks the lowest ID is kept.
	// A limit of 0 means every owner. A negative one, or a query that is empty or
	// holds NaN or infinity, wraps domain.ErrInvalid. Embeddings are not loaded.
	// The result is never nil. An adapter with an approximate index may miss a
	// hit, but returns as many owners as match, up to the limit.
	SimilarChunks(ctx context.Context, model string, query []float32, f ChunkFilter, limit int) ([]SimilarHit, error)
	// HasEmbeddedChunks reports whether any filtered chunk is embedded by the
	// model, whatever the length of its vector.
	HasEmbeddedChunks(ctx context.Context, model string, f ChunkFilter) (bool, error)
	// KeywordSearch matches any of the letter and digit words of the query,
	// stemmed, against the filtered chunks and returns the best hits first. A
	// query without words returns no hits. A limit of 0 means no limit. Embeddings
	// are not loaded. A hit's score depends only on the chunks of the filter's
	// project.
	KeywordSearch(ctx context.Context, query string, f ChunkFilter, limit int) ([]KeywordHit, error)

	// CreateImport stores an import record. ProjectID is required and must
	// exist (ErrNotFound otherwise); the path is unique in the project. A zero
	// QueuedAt is set from the store clock. It sets ID and QueuedAt.
	CreateImport(ctx context.Context, im *domain.Import) error
	// GetImportByPath returns the project's import with the path.
	GetImportByPath(ctx context.Context, projectID int64, path string) (domain.Import, error)
	// UpdateImport addresses the row by ID and writes every column except ID,
	// ProjectID and Path.
	UpdateImport(ctx context.Context, im *domain.Import) error
	// ListImports returns the project's imports ordered by path. Statuses, when
	// non-empty, keeps only imports in one of them. The result is never nil.
	ListImports(ctx context.Context, projectID int64, statuses []domain.ImportStatus) ([]domain.Import, error)
	// AddImportLink ties the import to a document of the same project, else the
	// error wraps domain.ErrInvalid; a missing import or document returns
	// ErrNotFound. Adding an existing link is a no-op.
	AddImportLink(ctx context.Context, importID, documentID int64, rel domain.ImportRelation) error
	// ListImportLinks returns an import's links ordered by creation time,
	// document ID, then relation. The result is never nil.
	ListImportLinks(ctx context.Context, importID int64) ([]domain.ImportLink, error)

	// AppendEvent stores the event in the project's outbox. It sets ID and, when
	// zero, CreatedAt. An unknown type or a payload that is not valid JSON returns
	// an error wrapping domain.ErrInvalid; a missing project, or an ActorID that
	// names no principal, returns ErrNotFound. Actor is ignored: reads return the
	// principal's current name.
	AppendEvent(ctx context.Context, e *event.Event) error
	// GetEvent returns the project's event with the ID; an unknown ID or another
	// project's event returns ErrNotFound.
	GetEvent(ctx context.Context, projectID, id int64) (event.Event, error)
	// ListEvents returns the project's events that pass the filter, oldest first.
	// A negative limit returns an error wrapping domain.ErrInvalid. The result
	// is never nil.
	ListEvents(ctx context.Context, projectID int64, f event.Filter) ([]event.Event, error)
	// MaxEventID returns the highest event ID of the project, or 0 when it has none.
	MaxEventID(ctx context.Context, projectID int64) (int64, error)
	// ConsumerMark returns the last event ID the named consumer has processed in
	// the project; found is false until a mark is set.
	ConsumerMark(ctx context.Context, projectID int64, name string) (id int64, found bool, err error)
	// SetConsumerMark records the last event ID the consumer has processed,
	// replacing an earlier mark. A missing project returns ErrNotFound.
	SetConsumerMark(ctx context.Context, projectID int64, name string, id int64) error
	// CreateDeliveries stores one delivery per (event, consumer) pair and skips a
	// pair that exists. A zero NextAttemptAt becomes the event's creation time. A
	// missing event returns ErrNotFound and an empty consumer an error wrapping
	// domain.ErrInvalid.
	CreateDeliveries(ctx context.Context, ds []event.Delivery) error
	// ClaimDeliveries atomically claims undelivered deliveries of the named
	// consumers in the project whose claim is empty or expired and, unless
	// IgnoreWait is set, whose next attempt is not after Now, and that come after
	// AfterEventID and AfterID in (event ID, delivery ID) order. It takes the
	// oldest events first up to Limit, sets the claim to Now plus Lease, adds 1 to
	// the attempts and returns them with their events. The result is never nil.
	ClaimDeliveries(ctx context.Context, o event.ClaimOptions) ([]event.Delivery, error)
	// CompleteDelivery marks the delivery delivered at the time and clears its
	// claim. An unknown ID returns ErrNotFound.
	CompleteDelivery(ctx context.Context, id int64, at time.Time) error
	// FailDelivery stores the message, sets the next attempt and clears the
	// claim. An unknown ID returns ErrNotFound.
	FailDelivery(ctx context.Context, id int64, message string, next time.Time) error
	// ReleaseDelivery undoes the claim of an undelivered delivery that was not
	// attempted to its end: it clears the claim and takes 1 from the attempts.
	// An unknown or delivered ID returns ErrNotFound.
	ReleaseDelivery(ctx context.Context, id int64) error
	// UpdateDeliveryDue sets the next attempt of the consumer's undelivered
	// delivery of one of the project's events, and changes nothing else. When
	// there is none, or the event is another project's, it returns ErrNotFound.
	UpdateDeliveryDue(ctx context.Context, projectID, eventID int64, consumer string, at time.Time) error
	// ListDeliveries returns the project's undelivered deliveries with their
	// events, newest event first, only the failed ones when OnlyFailed is set,
	// up to Limit. The result is never nil.
	ListDeliveries(ctx context.Context, projectID int64, f event.DeliveryFilter) ([]event.Delivery, error)
	// CountDeliveries counts the project's undelivered and failed deliveries.
	CountDeliveries(ctx context.Context, projectID int64) (event.DeliveryCounts, error)

	// CreateWebhook stores the subscription. It sets ID and, when zero,
	// CreatedAt. A name that is not webhook.ValidName, an empty URL or SecretEnv,
	// or an event type that is not valid returns an error wrapping
	// domain.ErrInvalid; a name already used in the project returns ErrConflict
	// and a missing project ErrNotFound.
	CreateWebhook(ctx context.Context, w *webhook.Subscription) error
	// GetWebhookByName returns the project's subscription with the name, or
	// ErrNotFound.
	GetWebhookByName(ctx context.Context, projectID int64, name string) (webhook.Subscription, error)
	// ListWebhooks returns the project's subscriptions ordered by name, only the
	// active ones when activeOnly is set. The result is never nil.
	ListWebhooks(ctx context.Context, projectID int64, activeOnly bool) ([]webhook.Subscription, error)
	// SetWebhookActive turns the subscription on or off and changes nothing
	// else. An unknown ID returns ErrNotFound.
	SetWebhookActive(ctx context.Context, id int64, active bool) error
	// DeleteWebhook removes the subscription and its deliveries. An unknown ID
	// returns ErrNotFound.
	DeleteWebhook(ctx context.Context, id int64) error
	// GetWebhookDelivery returns the ledger row of the event and subscription
	// with its subscription name and event type; found is false until one is
	// saved.
	GetWebhookDelivery(ctx context.Context, eventID, subscriptionID int64) (d webhook.Delivery, found bool, err error)
	// SaveWebhookDelivery inserts the ledger row of the event and subscription or
	// updates the one that exists. It sets ID and UpdatedAt, which when zero
	// becomes the store clock's time. SubscriptionName and EventType are
	// ignored. A missing event or subscription returns ErrNotFound.
	SaveWebhookDelivery(ctx context.Context, d *webhook.Delivery) error
	// ListWebhookDeliveries returns the ledger rows of the project's
	// subscriptions with their subscription names and event types, newest first,
	// narrowed by f. Failed means not delivered with attempts above 0. A non-zero
	// MaxID leaves out the rows with a higher ID. A Limit of 0 means 50. The
	// result is never nil.
	ListWebhookDeliveries(ctx context.Context, projectID int64, f webhook.DeliveryFilter) ([]webhook.Delivery, error)

	// GetInitiativeSource returns the initiative's source link, or an error
	// wrapping ErrNotFound when it has none.
	GetInitiativeSource(ctx context.Context, initiativeID int64) (domain.InitiativeSource, error)
	// CreateInitiativeSource links the initiative to its source issue and sets
	// CreatedAt, unless given, and UpdatedAt. It returns an error wrapping ErrConflict when
	// the initiative has a source and ErrNotFound when it does not exist.
	CreateInitiativeSource(ctx context.Context, src *domain.InitiativeSource) error
	// UpdateInitiativeSource writes every field but the initiative and creation
	// time and sets UpdatedAt. It returns an error wrapping ErrNotFound when
	// the initiative has no source.
	UpdateInitiativeSource(ctx context.Context, src *domain.InitiativeSource) error
	// SetInitiativeSourceCreatedAt rewrites the link's creation time; a zero
	// time wraps domain.ErrInvalid. UpdatedAt is unchanged.
	SetInitiativeSourceCreatedAt(ctx context.Context, initiativeID int64, at time.Time) error
	// ListInitiativeSources returns the links of the project's initiatives,
	// archived ones included, in ascending initiative ID order.
	ListInitiativeSources(ctx context.Context, projectID int64) ([]domain.InitiativeSource, error)
	// ListInitiativeSourcesByIssue returns the project's links to one issue in
	// ascending initiative ID order.
	ListInitiativeSourcesByIssue(ctx context.Context, projectID int64, provider, namespace, repository string, number int) ([]domain.InitiativeSource, error)

	// GetCard returns the record of the entity's card at the provider, or an
	// error wrapping ErrNotFound when there is none.
	GetCard(ctx context.Context, kind domain.Kind, entityID int64, provider string) (taskmanager.Record, error)
	// SaveCard inserts the record or overwrites every field of the existing one.
	SaveCard(ctx context.Context, r taskmanager.Record) error
	// ListCards returns the provider's records of the kind ordered by entity ID.
	// The result is never nil.
	ListCards(ctx context.Context, provider string, kind domain.Kind) ([]taskmanager.Record, error)
	// ListProjectCards returns the records of every provider whose entity is an
	// initiative, milestone or task of the project, ordered by kind, entity ID
	// then provider. The result is never nil.
	ListProjectCards(ctx context.Context, projectID int64) ([]taskmanager.Record, error)
	// ListAllCards returns every record in the database, those of deleted
	// resources included, ordered by kind, entity ID then provider. The result
	// is never nil.
	ListAllCards(ctx context.Context) ([]taskmanager.Record, error)
	// DeleteCard removes the record; it succeeds when there is none.
	DeleteCard(ctx context.Context, kind domain.Kind, entityID int64, provider string) error
	// ClaimCard atomically reserves the entity's card for creation. It inserts
	// a record with an empty key and AttemptedAt now when none exists, or takes
	// over a record with an empty key that has a LastError or whose AttemptedAt
	// is older than now minus stale, setting AttemptedAt to now and clearing
	// LastError, and returns true. It returns false for every other record,
	// including every record that has a key.
	ClaimCard(ctx context.Context, kind domain.Kind, entityID int64, provider string, now time.Time, stale time.Duration) (bool, error)

	// CreateCardJob stores a queued job from the project, kind, parameters and
	// requester. It sets ID, State and CreatedAt, keeping a non-zero CreatedAt.
	CreateCardJob(ctx context.Context, j *taskmanager.Job) error
	// GetCardJob returns one of the project's jobs.
	GetCardJob(ctx context.Context, projectID, id int64) (taskmanager.Job, error)
	// ListCardJobs returns the project's jobs, newest first. The result is
	// never nil.
	ListCardJobs(ctx context.Context, projectID int64, f taskmanager.JobFilter) ([]taskmanager.Job, error)
	// ClaimCardJob atomically takes the project's oldest job that is queued, or
	// running with an expired claim. It sets it running and started at now,
	// claimed until now plus lease, and adds 1 to its attempts. It takes none,
	// and returns false, while a job of the project has a live claim.
	ClaimCardJob(ctx context.Context, projectID int64, now time.Time, lease time.Duration) (taskmanager.Job, bool, error)
	// RenewCardJob extends the claim of a running job. Like ReleaseCardJob and
	// FinishCardJob it returns ErrNotFound unless the job is running and attempts
	// is that of its latest claim.
	RenewCardJob(ctx context.Context, id int64, attempts int, until time.Time) error
	// ReleaseCardJob queues a running job again, clearing its claim and start.
	ReleaseCardJob(ctx context.Context, id int64, attempts int) error
	// FinishCardJob writes the state, which is done or failed, the report, the
	// error and the finish time of the job with j's ID and attempts, and clears
	// its claim.
	FinishCardJob(ctx context.Context, j taskmanager.Job) error

	// ListSyncBase returns the project's plan sync base rows ordered by kind
	// then key. The result is never nil.
	ListSyncBase(ctx context.Context, projectID int64) ([]SyncBaseRow, error)
	// SaveSyncBase inserts the rows or overwrites the content and time of those
	// whose kind and key exist, in one transaction. No rows is a no-op. It
	// records no event.
	SaveSyncBase(ctx context.Context, projectID int64, rows []SyncBaseRow) error
	// DeleteSyncBase removes the rows with the keys; a missing key is not an
	// error.
	DeleteSyncBase(ctx context.Context, projectID int64, keys []SyncBaseKey) error

	// ListOriginIDs returns the origin IDs of a resource ordered by origin store
	// ID. Deleting a resource, or one that owns it, removes its rows. The result
	// is never nil.
	ListOriginIDs(ctx context.Context, kind domain.Kind, entityID int64) ([]OriginID, error)
	// ListOriginIDsByProject returns the origin IDs of the project's resources
	// ordered by kind, entity ID and origin store ID. The result is never nil.
	ListOriginIDsByProject(ctx context.Context, projectID int64) ([]OriginID, error)
	// ListAllOriginIDs returns every origin ID in the database ordered by kind,
	// entity ID and origin store ID. The result is never nil.
	ListAllOriginIDs(ctx context.Context) ([]OriginID, error)
	// SaveOriginIDs inserts the rows or overwrites the display number of those
	// whose kind, entity and origin store exist, in one transaction. No rows is
	// a no-op. It records no event.
	SaveOriginIDs(ctx context.Context, rows []OriginID) error
	// DeleteOriginIDs removes the rows with the kind, entity and origin store of
	// those given; a missing one is not an error.
	DeleteOriginIDs(ctx context.Context, rows []OriginID) error

	// EnqueueIndex queues the owner for embedding in the project's index inbox,
	// due at the given time. The row of an owner already queued, claimed or not,
	// is replaced in one transaction by an unclaimed one with a new ID that keeps
	// its queued time, attempts, error and next attempt. Completing, failing or
	// releasing the old ID then returns ErrNotFound and the owner stays queued.
	// A missing project returns ErrNotFound and an owner that is not an
	// initiative, milestone, task or document an error wrapping
	// domain.ErrInvalid.
	EnqueueIndex(ctx context.Context, projectID int64, owner Owner, at time.Time) error
	// ClaimIndexItems atomically claims inbox rows of the project whose claim is
	// empty or expired, whose ID is above AfterID and, unless IgnoreWait is set,
	// whose next attempt is not after Now. It takes the oldest rows first up to
	// Limit, sets the claim to Now plus Lease, adds 1 to the attempts and returns
	// them. The result is never nil.
	ClaimIndexItems(ctx context.Context, o ClaimIndexOptions) ([]IndexItem, error)
	// CompleteIndexItem deletes the inbox row. An unknown ID returns ErrNotFound.
	CompleteIndexItem(ctx context.Context, id int64) error
	// FailIndexItem stores the message, sets the next attempt and clears the
	// claim, leaving the attempts as they are. An unknown ID returns ErrNotFound.
	FailIndexItem(ctx context.Context, id int64, message string, next time.Time) error
	// ReleaseIndexItem is ReleaseDelivery for an inbox row.
	ReleaseIndexItem(ctx context.Context, id int64) error
	// CompleteIndexOwner deletes the owner's inbox row; it is a no-op when the
	// owner has none.
	CompleteIndexOwner(ctx context.Context, owner Owner) error
	// FailIndexOwner is FailIndexItem for the owner's row; it is a no-op when the
	// owner has none.
	FailIndexOwner(ctx context.Context, owner Owner, message string, next time.Time) error
	// ListIndexItems returns the project's inbox rows, newest first, only the
	// failed ones (attempts above 0 and a last error) when onlyFailed is set, up
	// to limit, where 0 means no limit. The result is never nil.
	ListIndexItems(ctx context.Context, projectID int64, onlyFailed bool, limit int) ([]IndexItem, error)
	// CountIndexQueue counts the project's inbox rows, claimed or not.
	CountIndexQueue(ctx context.Context, projectID int64) (int, error)

	// GetMeta returns the metadata value, or ErrNotFound when the key is absent.
	GetMeta(ctx context.Context, key string) (string, error)
	// SetMetaIfAbsent keeps the value only when the key has none and returns the
	// value now kept. It is safe when several processes race on one database.
	SetMetaIfAbsent(ctx context.Context, key, value string) (string, error)
	// ListMeta returns every metadata key and value. The result is never nil.
	ListMeta(ctx context.Context) (map[string]string, error)
	// HighestIDs maps each table of CounterTables that has issued an ID to the
	// highest, which a deletion does not lower.
	HighestIDs(ctx context.Context) (map[string]int64, error)

	// InTx runs fn atomically with a Store bound to the transaction: it commits
	// when fn returns nil and rolls back when fn returns an error, returning that
	// error. A nested InTx joins the outer transaction.
	InTx(ctx context.Context, fn func(Store) error) error
	// Close releases the store. Closing inside a transaction is an error.
	Close() error
}

// SyncBaseRow is one resource's plan file text as last exported or imported by
// this clone. Kind is initiative, milestone, task, task_note, document, card or
// source; Key is the stable ID, or the file key for a card or source.
type SyncBaseRow struct {
	Kind, Key, Content string
	SyncedAt           time.Time
}

// SyncBaseKey names a sync base row.
type SyncBaseKey struct{ Kind, Key string }

// OriginID is the display number a resource has in another clone. Kind is
// initiative, milestone, task, note or document.
type OriginID struct {
	Kind     domain.Kind
	EntityID int64
	StoreID  string
	Display  int64
}
