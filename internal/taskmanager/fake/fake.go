// Package fake is a task manager provider for tests. It records its calls and
// does not register itself.
package fake

import (
	"context"
	"fmt"
	"sync"

	"github.com/bengearig/ralph/internal/taskmanager"
)

// Operations a Call and FailNext name.
const (
	OpCreate    = "create"
	OpUpdate    = "update"
	OpSetStatus = "set_status"
	OpLink      = "link_pull_request"
	OpPreflight = "preflight"
)

// Call is one recorded call.
type Call struct {
	Op      string
	Key     string
	Request taskmanager.CardRequest
	Status  string
}

// SprintCall is one recorded AddToSprint call.
type SprintCall struct {
	Key     string
	Request taskmanager.SprintRequest
}

// LinkCall is one recorded LinkPullRequest call.
type LinkCall struct {
	Key  string
	Link taskmanager.PullRequestLink
}

// Provider is a recording taskmanager.Provider, taskmanager.SprintAdder,
// taskmanager.PullRequestLinker and taskmanager.Preflighter.
type Provider struct {
	mu         sync.Mutex
	calls      []Call
	sprints    []SprintCall
	links      []LinkCall
	sprintNote string
	sprintErr  error
	next       int
	fails      map[string]error
}

var (
	_ taskmanager.Provider          = (*Provider)(nil)
	_ taskmanager.SprintAdder       = (*Provider)(nil)
	_ taskmanager.PullRequestLinker = (*Provider)(nil)
	_ taskmanager.Preflighter       = (*Provider)(nil)
)

// New returns an empty fake provider.
func New() *Provider { return &Provider{fails: map[string]error{}} }

// Name returns "fake".
func (*Provider) Name() string { return "fake" }

// Validate always succeeds.
func (*Provider) Validate() error { return nil }

// Calls returns the recorded calls in order.
func (p *Provider) Calls() []Call {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Call(nil), p.calls...)
}

// FailNext makes the next call of op fail once with err.
func (p *Provider) FailNext(op string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fails[op] = err
}

// record stores c and returns the failure armed for its operation, if any.
// Failed calls are recorded too. The caller holds the lock.
func (p *Provider) record(c Call) error {
	p.calls = append(p.calls, c)
	err := p.fails[c.Op]
	delete(p.fails, c.Op)
	return err
}

// Create records the call and returns the next card.
func (p *Provider) Create(_ context.Context, req taskmanager.CardRequest) (taskmanager.Card, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.record(Call{Op: OpCreate, Request: req}); err != nil {
		return taskmanager.Card{}, err
	}
	p.next++
	key := fmt.Sprintf("FAKE-%d", p.next)
	return taskmanager.Card{Key: key, URL: "https://fake.example/browse/" + key}, nil
}

// Update records the call.
func (p *Provider) Update(_ context.Context, key string, req taskmanager.CardRequest) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.record(Call{Op: OpUpdate, Key: key, Request: req})
}

// SetStatus records the call.
func (p *Provider) SetStatus(_ context.Context, key, status string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.record(Call{Op: OpSetStatus, Key: key, Status: status})
}

// SetSprintResult sets what AddToSprint returns.
func (p *Provider) SetSprintResult(note string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sprintNote, p.sprintErr = note, err
}

// SprintCalls returns the recorded AddToSprint calls in order.
func (p *Provider) SprintCalls() []SprintCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]SprintCall(nil), p.sprints...)
}

// AddToSprint records the call and returns the result set with
// SetSprintResult.
func (p *Provider) AddToSprint(_ context.Context, key string, r taskmanager.SprintRequest) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sprints = append(p.sprints, SprintCall{Key: key, Request: r})
	return p.sprintNote, p.sprintErr
}

// LinkPullRequest records the call, or fails once when armed with
// FailNext(OpLink, err). A failed call is recorded too.
func (p *Provider) LinkPullRequest(_ context.Context, key string, l taskmanager.PullRequestLink) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.links = append(p.links, LinkCall{Key: key, Link: l})
	err := p.fails[OpLink]
	delete(p.fails, OpLink)
	return err
}

// LinkCalls returns the recorded LinkPullRequest calls in order.
func (p *Provider) LinkCalls() []LinkCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]LinkCall(nil), p.links...)
}

// Preflight succeeds, or fails once when armed with FailNext(OpPreflight, err).
func (p *Provider) Preflight(context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	err := p.fails[OpPreflight]
	delete(p.fails, OpPreflight)
	return err
}
