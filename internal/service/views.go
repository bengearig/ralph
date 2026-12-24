package service

import (
	"encoding/json"
	"time"

	"github.com/bengearig/ralph/internal/domain"
)

// Views are the wire shapes shared by CLI JSON output and later MCP results.
// IDs use display form (T-12) so agents and humans quote the same strings.

// ListOptions are the options shared by list operations.
type ListOptions struct {
	IncludeArchived bool
}

// OriginIDView is the display ID a resource has in another clone, named by its
// store identifier.
type OriginIDView struct {
	Store string `json:"store"`
	ID    string `json:"id"`
}

// InitiativeView is an initiative as callers see it.
type InitiativeView struct {
	ID                string      `json:"id"`
	Slug              string      `json:"slug"`
	Title             string      `json:"title"`
	Brief             string      `json:"brief"`
	ParentCard        string      `json:"parent_card,omitempty"`
	Sprint            string      `json:"sprint,omitempty"`
	Branch            string      `json:"branch,omitempty"`
	CreatedAt         string      `json:"created_at"`
	UpdatedAt         string      `json:"updated_at"`
	ArchivedAt        string      `json:"archived_at,omitempty"`
	PromotedDocuments []string    `json:"promoted_documents,omitempty"`
	Card              *CardView   `json:"card,omitempty"`
	Source            *SourceView `json:"source,omitempty"`
	Implicit          bool        `json:"-"`
	// OriginIDs, here and on the other views, is filled only by the get of one
	// resource, and on tasks by a list that asks for it.
	OriginIDs []OriginIDView `json:"origin_ids,omitempty"`
}

// MilestoneView is a milestone as callers see it.
type MilestoneView struct {
	ID           string           `json:"id"`
	InitiativeID string           `json:"initiative_id"`
	Repository   string           `json:"repository,omitempty"`
	Slug         string           `json:"slug"`
	Title        string           `json:"title"`
	Description  string           `json:"description"`
	Position     int              `json:"position"`
	Status       string           `json:"status"`
	TaskCounts   map[string]int   `json:"task_counts"`
	DependsOn    []string         `json:"depends_on,omitempty"`
	Branch       string           `json:"branch,omitempty"`
	BaseCommit   string           `json:"base_commit,omitempty"`
	HeadCommit   string           `json:"head_commit,omitempty"`
	CreatedAt    string           `json:"created_at"`
	UpdatedAt    string           `json:"updated_at"`
	MergedAt     string           `json:"merged_at,omitempty"`
	Archived     bool             `json:"archived,omitempty"`
	PullRequest  *PullRequestView `json:"pull_request,omitempty"`
	Card         *CardView        `json:"card,omitempty"`
	Implicit     bool             `json:"-"`
	OriginIDs    []OriginIDView   `json:"origin_ids,omitempty"`
}

// PullRequestView is a milestone's recorded pull request; URL is empty when it
// is not known.
type PullRequestView struct {
	Provider   string `json:"provider"`
	Namespace  string `json:"namespace"`
	Repository string `json:"repository"`
	Number     int    `json:"number"`
	URL        string `json:"url,omitempty"`
}

// TaskView is a task as callers see it.
type TaskView struct {
	ID                 string      `json:"id"`
	MilestoneID        string      `json:"milestone_id,omitempty"`
	OneOff             bool        `json:"one_off,omitempty"`
	Repository         string      `json:"repository,omitempty"`
	Title              string      `json:"title"`
	Description        string      `json:"description"`
	AcceptanceCriteria string      `json:"acceptance_criteria"`
	Status             string      `json:"status"`
	AllowedNext        []string    `json:"allowed_next"`
	Position           int         `json:"position"`
	FailureCount       int         `json:"failure_count"`
	BlockedReason      string      `json:"blocked_reason,omitempty"`
	Commit             string      `json:"commit,omitempty"`
	Notes              []NoteView  `json:"notes,omitempty"`
	CreatedAt          string      `json:"created_at"`
	UpdatedAt          string      `json:"updated_at"`
	Archived           bool        `json:"archived,omitempty"`
	Card               *CardView   `json:"card,omitempty"`
	Source             *SourceView `json:"source,omitempty"`

	OriginIDs []OriginIDView `json:"origin_ids,omitempty"`
}

// NoteView is a task note as callers see it.
type NoteView struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Body      string `json:"body"`
	CreatedAt string `json:"created_at"`
}

// DocumentView is a document as callers see it; Body is set only when asked for.
type DocumentView struct {
	ID                 string `json:"id"`
	InitiativeID       string `json:"initiative_id,omitempty"`
	OriginInitiativeID string `json:"origin_initiative_id,omitempty"`
	Kind               string `json:"kind"`
	Slug               string `json:"slug"`
	Title              string `json:"title"`
	Body               string `json:"body,omitempty"`
	CreatedAt          string `json:"created_at"`
	UpdatedAt          string `json:"updated_at"`
	ArchivedAt         string `json:"archived_at,omitempty"`
	Archived           bool   `json:"archived,omitempty"`

	OriginIDs []OriginIDView `json:"origin_ids,omitempty"`
}

// StatusView is the project's progress across initiatives; OneOffTasks lists
// the one-off tasks, which belong to no listed initiative.
type StatusView struct {
	Initiatives []InitiativeStatus `json:"initiatives"`
	OneOffTasks []TaskView         `json:"one_off_tasks"`
}

// InitiativeStatus is one initiative's progress.
type InitiativeStatus struct {
	ID         string          `json:"id"`
	Title      string          `json:"title"`
	TaskCounts map[string]int  `json:"task_counts"`
	Milestones []MilestoneView `json:"milestones"`
	Documents  int             `json:"documents"`
}

// DeleteView reports a delete: the target and the rows removed per kind; zero
// counts are omitted.
type DeleteView struct {
	ID      string         `json:"id"`
	Kind    string         `json:"kind"`
	Deleted map[string]int `json:"deleted"`
	// Dependents lists milestones outside the deleted set that depend on one inside it ("M-5 depends on M-2").
	Dependents []string `json:"dependents,omitempty"`
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func tsIfSet(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return ts(t)
}

func initiativeView(i domain.Initiative) InitiativeView {
	return InitiativeView{
		ID:         domain.FormatID(domain.KindInitiative, i.ID),
		Slug:       i.Slug,
		Title:      i.Title,
		Brief:      i.Brief,
		ParentCard: i.ParentCard,
		Sprint:     i.Sprint,
		Branch:     i.Git.Branch,
		CreatedAt:  ts(i.CreatedAt),
		UpdatedAt:  ts(i.UpdatedAt),
		ArchivedAt: tsIfSet(i.ArchivedAt),
		Implicit:   i.Implicit,
	}
}

// milestoneView leaves DependsOn and Repository for the caller, which holds
// the dependencies and repositories.
func milestoneView(m domain.Milestone, tasks []domain.Task, archived, implicit bool) MilestoneView {
	counts := map[string]int{}
	for _, t := range tasks {
		counts[string(t.Status)]++
	}
	v := MilestoneView{
		ID:           domain.FormatID(domain.KindMilestone, m.ID),
		InitiativeID: domain.FormatID(domain.KindInitiative, m.InitiativeID),
		Slug:         m.Slug,
		Title:        m.Title,
		Description:  m.Description,
		Position:     m.Position,
		Status:       domain.MilestoneStatus(tasks),
		TaskCounts:   counts,
		Branch:       m.Git.Branch,
		BaseCommit:   m.Git.BaseCommit,
		HeadCommit:   m.Git.HeadCommit,
		CreatedAt:    ts(m.CreatedAt),
		UpdatedAt:    ts(m.UpdatedAt),
		MergedAt:     tsIfSet(m.MergedAt),
		Archived:     archived,
		Implicit:     implicit,
	}
	if r := m.PullRequest; !r.IsZero() {
		v.PullRequest = &PullRequestView{Provider: r.Provider, Namespace: r.Namespace, Repository: r.Repository, Number: r.Number}
	}
	return v
}

// taskView hides the milestone of a one-off task, whose parents are implicit.
func taskView(t domain.Task, notes []domain.TaskNote, archived, oneOff bool) TaskView {
	next := make([]string, 0, 4)
	for _, s := range t.Status.AllowedNext() {
		next = append(next, string(s))
	}
	v := TaskView{
		ID:                 domain.FormatID(domain.KindTask, t.ID),
		Title:              t.Title,
		Description:        t.Description,
		AcceptanceCriteria: t.AcceptanceCriteria,
		Status:             string(t.Status),
		AllowedNext:        next,
		Position:           t.Position,
		FailureCount:       t.FailureCount,
		BlockedReason:      t.BlockedReason,
		Commit:             t.Commit,
		CreatedAt:          ts(t.CreatedAt),
		UpdatedAt:          ts(t.UpdatedAt),
		Archived:           archived,
		OneOff:             oneOff,
	}
	if !oneOff {
		v.MilestoneID = domain.FormatID(domain.KindMilestone, t.MilestoneID)
	}
	for _, n := range notes {
		v.Notes = append(v.Notes, NoteView{ID: domain.FormatID(domain.KindNote, n.ID), Kind: string(n.Kind), Body: n.Body, CreatedAt: ts(n.CreatedAt)})
	}
	return v
}

// documentView reports a document archived when it is archived itself or
// initiativeArchived says its initiative is.
func documentView(d domain.Document, withBody, initiativeArchived bool) DocumentView {
	v := DocumentView{
		ID:         domain.FormatID(domain.KindDocument, d.ID),
		Kind:       string(d.Kind),
		Slug:       d.Slug,
		Title:      d.Title,
		CreatedAt:  ts(d.CreatedAt),
		UpdatedAt:  ts(d.UpdatedAt),
		ArchivedAt: tsIfSet(d.ArchivedAt),
		Archived:   !d.ArchivedAt.IsZero() || initiativeArchived,
	}
	if d.InitiativeID != nil {
		v.InitiativeID = domain.FormatID(domain.KindInitiative, *d.InitiativeID)
	}
	if d.OriginInitiativeID != nil {
		v.OriginInitiativeID = domain.FormatID(domain.KindInitiative, *d.OriginInitiativeID)
	}
	if withBody {
		v.Body = d.Body
	}
	return v
}

// RepositoryView is a repository as callers see it.
type RepositoryView struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	RemoteURL  string `json:"remote_url"`
	BaseBranch string `json:"base_branch"`
	Primary    bool   `json:"primary"`
}

// ProjectView is the service's project with its repositories, primary first.
type ProjectView struct {
	ID           string           `json:"id"`
	Slug         string           `json:"slug"`
	Name         string           `json:"name"`
	ArchivedAt   string           `json:"archived_at,omitempty"`
	Repositories []RepositoryView `json:"repositories"`
}

func repositoryView(r domain.Repository) RepositoryView {
	return RepositoryView{
		ID:         domain.FormatID(domain.KindRepository, r.ID),
		Name:       r.Name,
		RemoteURL:  r.RemoteURL,
		BaseBranch: r.BaseBranch,
		Primary:    r.Primary,
	}
}

// ImportLinkView is a document an import produced or touched.
type ImportLinkView struct {
	Document string `json:"document"`
	Relation string `json:"relation"`
}

// ImportView is an import record as callers see it; Content is set only when
// the caller asked for it.
type ImportView struct {
	Path        string           `json:"path"`
	Status      string           `json:"status"`
	ContentHash string           `json:"content_hash"`
	Size        int64            `json:"size"`
	Note        string           `json:"note,omitempty"`
	QueuedAt    string           `json:"queued_at"`
	ProcessedAt string           `json:"processed_at,omitempty"`
	Changed     bool             `json:"changed"`
	Links       []ImportLinkView `json:"links"`
	Content     string           `json:"content,omitempty"`
}

func importView(im domain.Import, links []ImportLinkView, withContent bool) ImportView {
	if links == nil {
		links = []ImportLinkView{}
	}
	v := ImportView{
		Path:        im.Path,
		Status:      string(im.Status),
		ContentHash: im.ContentHash,
		Size:        im.Size,
		Note:        im.Note,
		QueuedAt:    ts(im.QueuedAt),
		ProcessedAt: tsIfSet(im.ProcessedAt),
		Changed:     im.LastDoneHash != "" && im.LastDoneHash != im.ContentHash,
		Links:       links,
	}
	if withContent {
		v.Content = im.Content
	}
	return v
}

// EventView is one recorded change, its payload as recorded.
type EventView struct {
	ID         int64           `json:"id"`
	Type       string          `json:"type"`
	Version    int             `json:"version"`
	Kind       string          `json:"kind"`
	ResourceID string          `json:"resource_id"`
	Payload    json.RawMessage `json:"payload"`
	Actor      string          `json:"actor,omitempty"`
	CreatedAt  string          `json:"created_at"`
}

// SourceView is an initiative's link to its source issue; the times are
// omitted when unset and Drift is true while the issue is flagged as drifted.
type SourceView struct {
	Provider       string    `json:"provider"`
	Namespace      string    `json:"namespace"`
	Repository     string    `json:"repository"`
	Number         int       `json:"number"`
	URL            string    `json:"url,omitempty"`
	Revision       string    `json:"revision,omitempty"`
	CheckedAt      time.Time `json:"checked_at,omitzero"`
	DriftFlaggedAt time.Time `json:"drift_flagged_at,omitzero"`
	Drift          bool      `json:"drift"`
}
