// Package taskmanager is the task tracker port: the provider interface and
// the registry the providers register in.
package taskmanager

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
)

// Card is a card in the task tracker.
type Card struct {
	Key string `json:"key"`
	URL string `json:"url"`
}

// AssigneeConflictError reports that a card is held by someone other than the
// user ralph acts as. Assignee is the holder's display name, or the account ID
// when there is none.
type AssigneeConflictError struct {
	Key, Assignee string
}

func (e *AssigneeConflictError) Error() string {
	return fmt.Sprintf("card %s is already assigned to %s", e.Key, e.Assignee)
}

// CardRequest describes the card an entity maps to.
type CardRequest struct {
	Kind domain.Kind
	// ID is the display ID, such as T-12.
	ID          string
	Title       string
	Description string
	// ParentKey is the key of the parent's card.
	ParentKey string
	// PreviousParentKey is the parent last sent to the tracker. The hash
	// ignores it.
	PreviousParentKey string
	// Status is the ralph status of a task or milestone; empty for an
	// initiative.
	Status string
	// StoreID is the identifier of the store that owns the card; empty for
	// none.
	StoreID string
	// Sprint is the initiative's sprint name, set only for a milestone's
	// card; empty for none. The hash ignores it.
	Sprint string
}

// Hash returns the SHA-256 hex digest of the request's JSON encoding, so every
// caller hashes alike.
func (r CardRequest) Hash() string {
	b, err := json.Marshal(struct {
		Kind        domain.Kind `json:"kind"`
		ID          string      `json:"id"`
		Title       string      `json:"title"`
		Description string      `json:"description"`
		ParentKey   string      `json:"parent_key"`
		Status      string      `json:"status"`
		StoreID     string      `json:"store_id"`
	}{r.Kind, r.ID, r.Title, r.Description, r.ParentKey, r.Status, r.StoreID})
	if err != nil {
		panic("taskmanager: hashing a card request: " + err.Error())
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// The moments a milestone's card can be added to a sprint.
const (
	SprintMomentCreated = "created"
	SprintMomentStarted = "started"
)

// SprintRequest says which kind of card and which moment asked for a sprint
// add. Sprint is the initiative's sprint name, empty for none.
type SprintRequest struct {
	Kind   domain.Kind
	Moment string
	Sprint string
}

// SprintAdder is implemented by providers that can add a card to a sprint.
// Callers skip providers that do not. A non-empty note means the card was
// added with a caveat; an error means it was not added.
type SprintAdder interface {
	AddToSprint(ctx context.Context, key string, r SprintRequest) (note string, err error)
}

// Preflighter is implemented by providers that can check their configuration
// against the real service before a sync creates anything. Callers skip
// providers that do not.
type Preflighter interface {
	Preflight(ctx context.Context) error
}

// PullRequestLink is a pull request shown on a card. ID is stable for the
// pull request, so a repeated link updates the one already there.
type PullRequestLink struct {
	ID, Title, URL string
}

// PullRequestLinker is implemented by providers that can link a pull request
// to a card. Callers skip providers that do not.
type PullRequestLinker interface {
	LinkPullRequest(ctx context.Context, key string, l PullRequestLink) error
}

// CardCandidate is an open card found in the tracker.
type CardCandidate struct {
	Key, URL, Summary, Status string
	Created                   time.Time
}

// CardSearch narrows a search for open cards. The zero CreatedAfter means no
// date limit.
type CardSearch struct {
	CreatedAfter time.Time
}

// CardFinder is implemented by providers that can find the open ralph cards
// in the tracker. Callers skip providers that do not.
type CardFinder interface {
	FindOpenCards(ctx context.Context, s CardSearch) ([]CardCandidate, error)
}

// Provider creates and updates cards in a task tracker.
type Provider interface {
	Name() string
	// Validate checks configuration and credentials without network calls.
	Validate() error
	Create(ctx context.Context, req CardRequest) (Card, error)
	Update(ctx context.Context, key string, req CardRequest) error
	// SetStatus moves the card to the state matching a ralph status. It does
	// nothing, successfully, when the provider has no mapping for status.
	SetStatus(ctx context.Context, key, status string) error
}

// Factory builds a provider from the configuration and an environment lookup.
type Factory func(cfg *config.Config, env func(name string) (string, bool)) (Provider, error)

type registry struct {
	mu        sync.RWMutex
	factories map[string]Factory
}

func newRegistry() *registry {
	return &registry{factories: map[string]Factory{}}
}

var defaultRegistry = newRegistry()

func (g *registry) register(name string, f Factory) {
	if f == nil {
		panic("taskmanager: registration of " + name + " has a nil factory")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, dup := g.factories[name]; dup {
		panic("taskmanager: duplicate registration of " + name)
	}
	g.factories[name] = f
}

func (g *registry) names() []string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.namesLocked()
}

func (g *registry) namesLocked() []string {
	names := make([]string, 0, len(g.factories))
	for n := range g.factories {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (g *registry) open(cfg *config.Config, env func(string) (string, bool)) (Provider, error) {
	name := cfg.TaskManager.Provider
	if name == config.TaskManagerNone {
		return nil, nil
	}
	g.mu.RLock()
	f, ok := g.factories[name]
	names := g.namesLocked()
	g.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("unknown task manager provider %q (registered: %s)", name, strings.Join(names, ", "))
	}
	return f(cfg, env)
}

// Register makes a provider available under name. It panics on a duplicate
// name or a nil factory.
func Register(name string, f Factory) { defaultRegistry.register(name, f) }

// Names returns the registered provider names, sorted.
func Names() []string { return defaultRegistry.names() }

// New builds the configured provider. It returns a nil provider and a nil
// error when task_manager.provider is none.
func New(cfg *config.Config, env func(string) (string, bool)) (Provider, error) {
	return defaultRegistry.open(cfg, env)
}
