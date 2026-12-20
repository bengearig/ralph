// Package pr is the pull request host port: the provider interface, the
// registry the providers register in, and remote URL parsing.
package pr

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/bengearig/ralph/internal/config"
)

// Request describes a pull request to open.
type Request struct {
	Title             string `json:"title"`
	Body              string `json:"body"`
	SourceBranch      string `json:"source_branch"`
	DestinationBranch string `json:"destination_branch"`
	Draft             bool   `json:"draft"`
}

// PullRequest is an opened pull request.
type PullRequest struct {
	ID         string `json:"id"`
	Namespace  string `json:"namespace"`
	Repository string `json:"repository"`
	Number     int    `json:"number"`
	URL        string `json:"url"`
}

// Provider opens pull requests on a hosting service.
type Provider interface {
	Name() string
	// Validate checks configuration and credentials without network calls.
	Validate() error
	Create(ctx context.Context, req Request) (PullRequest, error)
	// FindOpen returns the most recently updated open pull request from
	// sourceBranch into destinationBranch, or false when there is none.
	FindOpen(ctx context.Context, sourceBranch, destinationBranch string) (PullRequest, bool, error)
}

// Coordinates locate a repository on its host.
type Coordinates struct {
	Namespace  string
	Repository string
}

// Registration is what a provider contributes to the registry.
type Registration struct {
	// Locate derives the repository's coordinates from the git remote URL.
	Locate func(cfg *config.Config, remoteURL string) (Coordinates, error)
	// New builds the provider for a located repository.
	New func(cfg *config.Config, c Coordinates) Provider
	// Link builds a pull request's web URL from static identifiers alone.
	Link func(namespace, repository string, number int) string
}

type registry struct {
	mu        sync.RWMutex
	providers map[string]Registration
}

func newRegistry() *registry {
	return &registry{providers: map[string]Registration{}}
}

var defaultRegistry = newRegistry()

func (g *registry) register(name string, r Registration) {
	if r.Locate == nil || r.New == nil || r.Link == nil {
		panic("pr: registration of " + name + " has a nil function")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, dup := g.providers[name]; dup {
		panic("pr: duplicate registration of " + name)
	}
	g.providers[name] = r
}

func (g *registry) names() []string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.namesLocked()
}

func (g *registry) namesLocked() []string {
	names := make([]string, 0, len(g.providers))
	for n := range g.providers {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (g *registry) open(cfg *config.Config, remoteURL string) (Provider, error) {
	name := cfg.PR.Provider
	g.mu.RLock()
	r, ok := g.providers[name]
	names := g.namesLocked()
	g.mu.RUnlock()
	if name == "" {
		return nil, fmt.Errorf("pr.provider is not set; set it to one of: %s", strings.Join(names, ", "))
	}
	if !ok {
		return nil, fmt.Errorf("unknown pull request provider %q (registered: %s)", name, strings.Join(names, ", "))
	}
	c, err := r.Locate(cfg, remoteURL)
	if err != nil {
		return nil, err
	}
	return r.New(cfg, c), nil
}

func (g *registry) link(provider, namespace, repository string, number int) (string, bool) {
	g.mu.RLock()
	r, ok := g.providers[provider]
	g.mu.RUnlock()
	if !ok {
		return "", false
	}
	return r.Link(namespace, repository, number), true
}

// Register makes a provider available under name. It panics on a duplicate
// name or a nil function.
func Register(name string, r Registration) { defaultRegistry.register(name, r) }

// Names returns the registered provider names, sorted.
func Names() []string { return defaultRegistry.names() }

// Open builds the configured provider for the repository behind remoteURL.
func Open(cfg *config.Config, remoteURL string) (Provider, error) {
	return defaultRegistry.open(cfg, remoteURL)
}

// Link returns the web URL of a pull request; false if the provider is not
// registered.
func Link(provider, namespace, repository string, number int) (string, bool) {
	return defaultRegistry.link(provider, namespace, repository, number)
}
