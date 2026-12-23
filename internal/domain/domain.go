// Package domain defines the types of ralph's planning model.
package domain

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// ErrInvalid marks input that fails validation.
var ErrInvalid = errors.New("invalid input")

// Project is a logical unit of work bound to one or more repositories.
type Project struct {
	ID        int64
	StableID  string
	Slug      string
	Name      string
	CreatedAt time.Time
	UpdatedAt time.Time
	// ArchivedAt is zero for an active project.
	ArchivedAt time.Time
}

// Repository is a git repository bound to a project.
type Repository struct {
	ID         int64
	StableID   string
	ProjectID  int64
	Name       string
	RemoteURL  string
	BaseBranch string
	Primary    bool
	CreatedAt  time.Time
}

// Initiative holds one set of received instructions as its brief.
type Initiative struct {
	ID         int64
	StableID   string
	ProjectID  int64
	Slug       string
	Title      string
	Brief      string
	ParentCard string
	Sprint     string
	// Implicit is true for the hidden initiative of a one-off task, which holds
	// one milestone holding one task; a milestone is implicit when its
	// initiative is.
	Implicit   bool
	Git        InitiativeGit
	CreatedAt  time.Time
	UpdatedAt  time.Time
	ArchivedAt time.Time
}

// InitiativeGit is the git record of an initiative: its branch and the commit
// that branch started from.
type InitiativeGit struct {
	Branch     string
	BaseCommit string
}

// InitiativeSource links an initiative to the issue it was written from.
// SnapshotHash and Revision describe the issue as last reviewed against the
// brief; DriftFlaggedAt is zero when there is no drift.
type InitiativeSource struct {
	InitiativeID   int64
	Provider       string
	Namespace      string
	Repository     string
	IssueNumber    int
	URL            string
	SnapshotHash   string
	Revision       string
	CheckedAt      time.Time
	DriftFlaggedAt time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// DriftFlagged reports whether the issue has drifted from the brief.
func (s InitiativeSource) DriftFlagged() bool { return !s.DriftFlaggedAt.IsZero() }

// Ref returns the issue as namespace/repository#number.
func (s InitiativeSource) Ref() string {
	return fmt.Sprintf("%s/%s#%d", s.Namespace, s.Repository, s.IssueNumber)
}

// MilestoneGit is the git record of a milestone.
type MilestoneGit struct {
	Branch     string
	BaseCommit string
	HeadCommit string
}

// PullRequestRecord identifies the pull request of a milestone.
type PullRequestRecord struct {
	Provider   string
	Namespace  string
	Repository string
	Number     int
}

// IsZero reports whether the record is the zero value.
func (p PullRequestRecord) IsZero() bool {
	return p == PullRequestRecord{}
}

// Milestone is an ordered group of tasks that becomes one branch and, by default, one pull request.
type Milestone struct {
	ID           int64
	StableID     string
	InitiativeID int64
	// RepositoryID is nil when the milestone lives in the project's primary repository.
	RepositoryID *int64
	Slug         string
	Title        string
	Description  string
	Position     int
	Git          MilestoneGit
	PullRequest  PullRequestRecord
	// MergedAt is when the milestone merged into the base branch; zero means not merged.
	MergedAt  time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Status is the state of a task.
type Status string

// The task statuses.
const (
	StatusProposed   Status = "PROPOSED"
	StatusTodo       Status = "TODO"
	StatusInProgress Status = "IN_PROGRESS"
	StatusBlocked    Status = "BLOCKED"
	StatusCancelled  Status = "CANCELLED"
	StatusDone       Status = "DONE"
)

// Valid reports whether s is one of the defined statuses.
func (s Status) Valid() bool {
	switch s {
	case StatusProposed, StatusTodo, StatusInProgress, StatusBlocked, StatusCancelled, StatusDone:
		return true
	}
	return false
}

// Task is a unit of work within a milestone.
type Task struct {
	ID                 int64
	StableID           string
	MilestoneID        int64
	Title              string
	Description        string
	AcceptanceCriteria string
	Status             Status
	Position           int
	FailureCount       int
	BlockedReason      string
	Commit             string
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// NoteKind classifies a task note.
type NoteKind string

// The kinds of task note.
const (
	NoteGeneral    NoteKind = "NOTE"
	NoteKickback   NoteKind = "KICKBACK"
	NoteIteration  NoteKind = "ITERATION"
	NoteSuggestion NoteKind = "SUGGESTION"
)

// NoteKinds returns the kinds of task note.
func NoteKinds() []NoteKind {
	return []NoteKind{NoteGeneral, NoteKickback, NoteIteration, NoteSuggestion}
}

// ParseNoteKind parses a note kind, ignoring case and surrounding spaces.
func ParseNoteKind(s string) (NoteKind, error) {
	k := NoteKind(strings.ToUpper(strings.TrimSpace(s)))
	if slices.Contains(NoteKinds(), k) {
		return k, nil
	}
	return "", fmt.Errorf("%w: unknown note kind %q (want %s, %s, %s or %s)",
		ErrInvalid, s, NoteGeneral, NoteKickback, NoteIteration, NoteSuggestion)
}

// TaskNote is a note recorded against a task.
type TaskNote struct {
	ID        int64
	StableID  string
	TaskID    int64
	Kind      NoteKind
	Body      string
	CreatedAt time.Time
}

// DocKind classifies a document.
type DocKind string

// The kinds of document.
const (
	DocBrief        DocKind = "brief"
	DocArchitecture DocKind = "architecture"
	DocDesign       DocKind = "design"
	DocDecision     DocKind = "decision"
	DocReference    DocKind = "reference"
	DocNote         DocKind = "note"
)

// DocKinds returns every document kind in display order.
func DocKinds() []DocKind {
	return []DocKind{DocBrief, DocArchitecture, DocDesign, DocDecision, DocReference, DocNote}
}

// ParseDocKind parses a document kind, ignoring case and surrounding spaces.
func ParseDocKind(s string) (DocKind, error) {
	k := DocKind(strings.ToLower(strings.TrimSpace(s)))
	names := make([]string, 0, len(DocKinds()))
	for _, v := range DocKinds() {
		if k == v {
			return k, nil
		}
		names = append(names, string(v))
	}
	return "", fmt.Errorf("%w: unknown document kind %q (want %s)", ErrInvalid, s, strings.Join(names, ", "))
}

// Document holds architecture, design, decisions or references, project-wide or per initiative.
type Document struct {
	ID        int64
	StableID  string
	ProjectID int64
	// InitiativeID is nil for a project-wide document.
	InitiativeID *int64
	// OriginInitiativeID is the initiative a project-wide document was promoted from.
	OriginInitiativeID *int64
	Kind               DocKind
	Slug               string
	Title              string
	Body               string
	CreatedAt          time.Time
	UpdatedAt          time.Time
	ArchivedAt         time.Time
}

// RequireText returns an error wrapping ErrInvalid when value is blank after trimming.
func RequireText(field, value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%w: %s must not be blank", ErrInvalid, field)
	}
	return nil
}

// ValidCommit accepts the empty string or a 40- or 64-character lowercase hexadecimal commit hash.
func ValidCommit(s string) error {
	if s == "" {
		return nil
	}
	if len(s) != 40 && len(s) != 64 {
		return fmt.Errorf("%w: commit %q must be 40 or 64 hexadecimal characters", ErrInvalid, s)
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return fmt.Errorf("%w: commit %q must be lowercase hexadecimal", ErrInvalid, s)
		}
	}
	return nil
}
