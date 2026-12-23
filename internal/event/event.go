// Package event defines the domain events recorded for resource changes and their versioned payloads.
package event

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/bengearig/ralph/internal/domain"
)

// ErrUnknownVersion is returned for a payload version this package does not know.
var ErrUnknownVersion = errors.New("unknown event payload version")

// Type names a kind of event, as "<kind>.<verb>".
type Type string

// The event types.
const (
	InitiativeCreated    Type = "initiative.created"
	InitiativeUpdated    Type = "initiative.updated"
	InitiativeArchived   Type = "initiative.archived"
	InitiativeUnarchived Type = "initiative.unarchived"
	InitiativeDeleted    Type = "initiative.deleted"

	InitiativeSourceLinked  Type = "initiative.source_linked"
	InitiativeSourceUpdated Type = "initiative.source_updated"

	MilestoneCreated       Type = "milestone.created"
	MilestoneUpdated       Type = "milestone.updated"
	MilestoneStatusChanged Type = "milestone.status_changed"
	MilestoneDeleted       Type = "milestone.deleted"
	MilestoneMerged        Type = "milestone.merged"

	TaskCreated       Type = "task.created"
	TaskUpdated       Type = "task.updated"
	TaskStatusChanged Type = "task.status_changed"
	TaskDeleted       Type = "task.deleted"
	TaskMerged        Type = "task.merged"

	DocumentCreated    Type = "document.created"
	DocumentUpdated    Type = "document.updated"
	DocumentArchived   Type = "document.archived"
	DocumentUnarchived Type = "document.unarchived"
	DocumentDeleted    Type = "document.deleted"

	PullRequestRecorded Type = "pull_request.recorded"
	PullRequestCleared  Type = "pull_request.cleared"
)

var kinds = map[Type]domain.Kind{
	InitiativeCreated:       domain.KindInitiative,
	InitiativeUpdated:       domain.KindInitiative,
	InitiativeArchived:      domain.KindInitiative,
	InitiativeUnarchived:    domain.KindInitiative,
	InitiativeDeleted:       domain.KindInitiative,
	InitiativeSourceLinked:  domain.KindInitiative,
	InitiativeSourceUpdated: domain.KindInitiative,
	MilestoneCreated:        domain.KindMilestone,
	MilestoneUpdated:        domain.KindMilestone,
	MilestoneStatusChanged:  domain.KindMilestone,
	MilestoneDeleted:        domain.KindMilestone,
	MilestoneMerged:         domain.KindMilestone,
	TaskCreated:             domain.KindTask,
	TaskUpdated:             domain.KindTask,
	TaskStatusChanged:       domain.KindTask,
	TaskDeleted:             domain.KindTask,
	TaskMerged:              domain.KindTask,
	DocumentCreated:         domain.KindDocument,
	DocumentUpdated:         domain.KindDocument,
	DocumentArchived:        domain.KindDocument,
	DocumentUnarchived:      domain.KindDocument,
	DocumentDeleted:         domain.KindDocument,
	PullRequestRecorded:     domain.KindMilestone,
	PullRequestCleared:      domain.KindMilestone,
}

// Types returns every event type, in a fresh slice.
func Types() []Type {
	return []Type{
		InitiativeCreated, InitiativeUpdated, InitiativeArchived, InitiativeUnarchived, InitiativeDeleted,
		InitiativeSourceLinked, InitiativeSourceUpdated,
		MilestoneCreated, MilestoneUpdated, MilestoneStatusChanged, MilestoneDeleted, MilestoneMerged,
		TaskCreated, TaskUpdated, TaskStatusChanged, TaskDeleted, TaskMerged,
		DocumentCreated, DocumentUpdated, DocumentArchived, DocumentUnarchived, DocumentDeleted,
		PullRequestRecorded, PullRequestCleared,
	}
}

// Valid reports whether t is a known event type.
func (t Type) Valid() bool {
	_, ok := kinds[t]
	return ok
}

// Kind returns the kind of resource t is about, or "" for an invalid type.
func (t Type) Kind() domain.Kind {
	return kinds[t]
}

// Version returns the current payload version of t, or 0 for an invalid type.
func Version(t Type) int {
	if !t.Valid() {
		return 0
	}
	return 1
}

// Matches reports whether t passes filter; an empty filter passes every type.
func Matches(filter []Type, t Type) bool {
	return len(filter) == 0 || slices.Contains(filter, t)
}

// Event is one recorded change to a resource.
type Event struct {
	ID         int64           `json:"id"`
	ProjectID  int64           `json:"project_id"`
	Type       Type            `json:"type"`
	Version    int             `json:"version"`
	Kind       domain.Kind     `json:"kind"`
	ResourceID int64           `json:"resource_id"`
	Payload    json.RawMessage `json:"payload"`
	// ActorID is the principal who made the change, 0 for none.
	ActorID int64 `json:"-"`
	// Actor is that principal's name, filled by the store on read only.
	Actor     string    `json:"actor,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Filter selects a project's events with an ID above AfterID, of any of Types
// (empty means every type). An empty Kind and a zero ResourceID match every
// resource. A Limit of 0 means no limit.
type Filter struct {
	AfterID    int64
	Types      []Type
	Kind       domain.Kind
	ResourceID int64
	Limit      int
}

// Delivery is one event owed to one consumer, with its retry state.
type Delivery struct {
	ID            int64
	EventID       int64
	Consumer      string
	Attempts      int
	LastError     string
	NextAttemptAt time.Time
	ClaimedUntil  time.Time
	DeliveredAt   time.Time
	Event         Event
}

// ClaimOptions selects the deliveries to claim. A claim lasts Lease from Now.
// A Limit of 0 means no limit. IgnoreWait also claims deliveries whose next
// attempt is still in the future. Only deliveries after the position
// (AfterEventID, AfterID) in (event ID, delivery ID) order are claimed, the
// zero position meaning every delivery.
type ClaimOptions struct {
	ProjectID  int64
	Consumers  []string
	Now        time.Time
	Lease      time.Duration
	Limit      int
	IgnoreWait bool

	AfterEventID int64
	AfterID      int64
}

// DeliveryFilter selects deliveries to list. A failed delivery is undelivered
// with attempts above 0 and a last error. A Limit of 0 means no limit.
type DeliveryFilter struct {
	OnlyFailed bool
	Limit      int
}

// DeliveryCounts counts a project's undelivered deliveries, Failed being the
// part of Queued that has failed at least once.
type DeliveryCounts struct {
	Queued, Failed int
}

// Payload is the decoded body of an event.
type Payload struct {
	Resource      json.RawMessage `json:"resource"`
	From          string          `json:"from,omitempty"`
	To            string          `json:"to,omitempty"`
	PreviousTitle string          `json:"previous_title,omitempty"`
}

// Change describes what moved: a status transition or a renamed title.
type Change struct {
	From, To, PreviousTitle string
}

// EncodePayload marshals resource and c into a payload at the current version.
func EncodePayload(resource any, c Change) (json.RawMessage, error) {
	raw, err := json.Marshal(resource)
	if err != nil {
		return nil, fmt.Errorf("encode event resource: %w", err)
	}
	out, err := json.Marshal(Payload{Resource: raw, From: c.From, To: c.To, PreviousTitle: c.PreviousTitle})
	if err != nil {
		return nil, fmt.Errorf("encode event payload: %w", err)
	}
	return out, nil
}

// DecodePayload parses raw, written at the given payload version.
func DecodePayload(version int, raw json.RawMessage) (Payload, error) {
	if version != 1 {
		return Payload{}, fmt.Errorf("%w: %d", ErrUnknownVersion, version)
	}
	var p Payload
	if err := json.Unmarshal(raw, &p); err != nil {
		return Payload{}, fmt.Errorf("decode event payload: %w", err)
	}
	return p, nil
}
