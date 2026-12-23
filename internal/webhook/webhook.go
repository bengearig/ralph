// Package webhook holds the types of webhook subscriptions and of their
// delivery ledger.
package webhook

import (
	"regexp"
	"time"

	"github.com/bengearig/ralph/internal/event"
)

// Subscription sends a project's events of the listed types to a URL. An empty
// EventTypes means every type. SecretEnv names the environment variable that
// holds the signing secret, never the secret itself.
type Subscription struct {
	ID         int64
	ProjectID  int64
	Name       string
	URL        string
	SecretEnv  string
	EventTypes []event.Type
	Active     bool
	CreatedAt  time.Time
}

// Delivery is the ledger row of one event sent to one subscription.
// SubscriptionName and EventType are filled by the store's reads and ignored
// when saving.
type Delivery struct {
	ID               int64
	EventID          int64
	SubscriptionID   int64
	SubscriptionName string
	EventType        event.Type
	Attempts         int
	LastStatus       int
	LastError        string
	DeliveredAt      time.Time
	UpdatedAt        time.Time
}

// DeliveryFilter selects ledger rows. A zero Limit means the store's default,
// and a non-zero MaxID leaves out the rows with a higher ID.
type DeliveryFilter struct {
	SubscriptionID int64
	OnlyFailed     bool
	Limit          int
	MaxID          int64
}

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// ValidName reports whether s can name a subscription.
func ValidName(s string) bool { return namePattern.MatchString(s) }
