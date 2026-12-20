package taskmanager

import (
	"time"

	"github.com/bengearig/ralph/internal/domain"
)

// Record is what ralph remembers about the card of one resource. A zero time
// means never.
type Record struct {
	Kind     domain.Kind
	EntityID int64
	Provider string
	Key      string
	URL      string
	// ParentKey is the parent key last sent.
	ParentKey   string
	ContentHash string
	LastError   string
	AttemptedAt time.Time
	SyncedAt    time.Time
}

// Pending is the work a record still needs.
type Pending string

const (
	PendingNone   Pending = ""
	PendingCreate Pending = "create"
	PendingUpdate Pending = "update"
)

// Pending reports whether the card must be created, updated or left alone,
// given the hash of the resource's current content.
func (r Record) Pending(currentHash string) Pending {
	switch {
	case r.Key == "":
		return PendingCreate
	case r.ContentHash != currentHash:
		return PendingUpdate
	}
	return PendingNone
}
