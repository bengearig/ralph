package taskmanager

import (
	"encoding/json"
	"time"
)

// JobKind is what a card job does.
type JobKind string

// Kinds of card job.
const (
	JobSync      JobKind = "sync"
	JobReconcile JobKind = "reconcile"
)

// JobState is where a card job is.
type JobState string

// States of a card job.
const (
	JobQueued  JobState = "queued"
	JobRunning JobState = "running"
	JobDone    JobState = "done"
	JobFailed  JobState = "failed"
)

// JobParams are what a card job was asked to do; a sync reads the initiative
// and the include fields, a reconcile the rest. CreatedAfter is a date,
// YYYY-MM-DD.
type JobParams struct {
	InitiativeID    int64  `json:"initiative_id,omitempty"`
	IncludeArchived bool   `json:"include_archived,omitempty"`
	IncludeInSync   bool   `json:"include_in_sync,omitempty"`
	CreatedAfter    string `json:"created_after,omitempty"`
	Apply           bool   `json:"apply,omitempty"`
}

// Job is a sync or reconcile queued for a server's processor.
type Job struct {
	ID        int64
	ProjectID int64
	Kind      JobKind
	Params    JobParams
	State     JobState
	// Report is the JSON report of a finished job, nil when it made none.
	Report json.RawMessage
	Error  string
	// RequestedBy is the principal who asked, 0 for none. Requester is its
	// name, filled by reads.
	RequestedBy int64
	Requester   string
	// Attempts counts the claims; it tells one claim from a later one.
	Attempts     int
	CreatedAt    time.Time
	StartedAt    time.Time
	FinishedAt   time.Time
	ClaimedUntil time.Time
}

// JobFilter selects card jobs. An empty State means every state, a zero MaxID
// no upper bound on the ID and a zero Limit no limit.
type JobFilter struct {
	State JobState
	MaxID int64
	Limit int
}
