// Package issuetracker is the issue tracker port: reading an issue, writing
// progress back to it, and the registry the providers register in. It is
// separate from the task manager port.
package issuetracker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
)

// A tracker's errors wrap these, so that callers can tell them apart.
var (
	// ErrNotFound marks an issue the tracker does not have or will not show.
	ErrNotFound = errors.New("issue not found")
	// ErrUnavailable marks a tracker that could not be reached or gave no
	// usable answer, refusal of the token included.
	ErrUnavailable = errors.New("issue tracker unavailable")
)

// Ref identifies an issue in a tracker.
type Ref struct {
	Provider   string `json:"provider"`
	Namespace  string `json:"namespace"`
	Repository string `json:"repository"`
	Number     int    `json:"number"`
}

// String returns namespace/repository#number.
func (r Ref) String() string {
	return fmt.Sprintf("%s/%s#%d", r.Namespace, r.Repository, r.Number)
}

// Issue states.
const (
	StateOpen   = "open"
	StateClosed = "closed"
)

// Issue is an issue as read from a tracker. State is StateOpen or StateClosed;
// Revision is the tracker's revision marker.
type Issue struct {
	Ref      Ref
	Title    string
	Body     string
	State    string
	URL      string
	Revision string
}

// Text returns the issue's title and body as one text, trimmed.
func Text(i Issue) string {
	return strings.TrimSpace(i.Title + "\n\n" + i.Body)
}

// Hash returns the SHA-256 hex digest of text.
func Hash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// Tracker reads issues from an issue tracker and writes progress back.
type Tracker interface {
	Name() string
	// ParseRef accepts an issue's URL or namespace/repository#number. Anything
	// else is an error wrapping domain.ErrInvalid that shows both forms.
	ParseRef(raw string) (Ref, error)
	Read(ctx context.Context, ref Ref) (Issue, error)
	// UpsertStatusComment finds ralph's comment on the issue by marker, a
	// string the caller supplies, and replaces its body, or creates it.
	UpsertStatusComment(ctx context.Context, ref Ref, marker, body string) error
	// Close closes the issue. It succeeds when the issue is already closed.
	Close(ctx context.Context, ref Ref) error
}

// Factory builds a tracker from the configuration and an environment lookup.
type Factory func(cfg *config.Config, env func(name string) (string, bool)) (Tracker, error)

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
		panic("issuetracker: registration of " + name + " has a nil factory")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, dup := g.factories[name]; dup {
		panic("issuetracker: duplicate registration of " + name)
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

func (g *registry) open(cfg *config.Config, env func(string) (string, bool)) (Tracker, error) {
	name := cfg.IssueTracker.Provider
	if name == config.IssueTrackerNone {
		return nil, nil
	}
	g.mu.RLock()
	f, ok := g.factories[name]
	names := g.namesLocked()
	g.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("unknown issue tracker provider %q (registered: %s)", name, strings.Join(names, ", "))
	}
	return f(cfg, env)
}

// Register makes a tracker available under name. It panics on a duplicate
// name or a nil factory.
func Register(name string, f Factory) { defaultRegistry.register(name, f) }

// Names returns the registered tracker names, sorted.
func Names() []string { return defaultRegistry.names() }

// New builds the configured tracker. It returns a nil tracker and a nil error
// when issue_tracker.provider is none.
func New(cfg *config.Config, env func(string) (string, bool)) (Tracker, error) {
	return defaultRegistry.open(cfg, env)
}

// Require is New for callers that cannot proceed without a tracker: it
// returns an error wrapping domain.ErrInvalid when issue_tracker.provider is
// none.
func Require(cfg *config.Config, env func(string) (string, bool)) (Tracker, error) {
	t, err := New(cfg, env)
	if err != nil {
		return nil, err
	}
	if t == nil {
		return nil, fmt.Errorf("%w: issue_tracker.provider is %s; set it to %s",
			domain.ErrInvalid, config.IssueTrackerNone, config.IssueTrackerGitHub)
	}
	return t, nil
}
