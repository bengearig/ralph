// Package fake is an issue tracker for tests. It records its calls and does
// not register itself.
package fake

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/store"
)

// Operations a Call and FailNext name.
const (
	OpRead   = "read"
	OpUpsert = "upsert_status_comment"
	OpClose  = "close"
)

// Call is one recorded call.
type Call struct {
	Op     string
	Ref    issuetracker.Ref
	Marker string
	Body   string
}

type commentKey struct {
	ref    issuetracker.Ref
	marker string
}

// Tracker is a recording issuetracker.Tracker.
type Tracker struct {
	mu       sync.Mutex
	issues   map[issuetracker.Ref]issuetracker.Issue
	readErrs map[issuetracker.Ref]error
	comments map[commentKey]string
	calls    []Call
	fails    map[string]error
}

var _ issuetracker.Tracker = (*Tracker)(nil)

// New returns an empty fake tracker.
func New() *Tracker {
	return &Tracker{
		issues:   map[issuetracker.Ref]issuetracker.Issue{},
		readErrs: map[issuetracker.Ref]error{},
		comments: map[commentKey]string{},
		fails:    map[string]error{},
	}
}

// Name returns "fake".
func (*Tracker) Name() string { return "fake" }

var refRE = regexp.MustCompile(`^(?:fake/)?([^/#\s]+)/([^/#\s]+)#([0-9]+)$`)

// ParseRef accepts fake/owner/repo#n and owner/repo#n.
func (*Tracker) ParseRef(raw string) (issuetracker.Ref, error) {
	m := refRE.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return issuetracker.Ref{}, fmt.Errorf("%w: %q is not an issue reference; use fake/owner/repo#number or owner/repo#number", domain.ErrInvalid, raw)
	}
	n, err := strconv.Atoi(m[3])
	if err != nil || n < 1 {
		return issuetracker.Ref{}, fmt.Errorf("%w: %q has an invalid issue number", domain.ErrInvalid, raw)
	}
	return issuetracker.Ref{Provider: "fake", Namespace: m[1], Repository: m[2], Number: n}, nil
}

// Set stores issue under ref, replacing any earlier one, and clears an error
// set with SetReadError.
func (t *Tracker) Set(ref issuetracker.Ref, issue issuetracker.Issue) {
	t.mu.Lock()
	defer t.mu.Unlock()
	issue.Ref = ref
	t.issues[ref] = issue
	delete(t.readErrs, ref)
}

// SetReadError makes every Read of ref fail with err until Set is called for
// ref.
func (t *Tracker) SetReadError(ref issuetracker.Ref, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.readErrs[ref] = err
}

// FailNext makes the next call of op fail once with err.
func (t *Tracker) FailNext(op string, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.fails[op] = err
}

// Calls returns the recorded calls in order.
func (t *Tracker) Calls() []Call {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]Call(nil), t.calls...)
}

// Comment returns the latest body upserted for ref and marker.
func (t *Tracker) Comment(ref issuetracker.Ref, marker string) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	body, ok := t.comments[commentKey{ref, marker}]
	return body, ok
}

// record stores c and returns the failure armed for its operation, if any.
// Failed calls are recorded too. The caller holds the lock.
func (t *Tracker) record(c Call) error {
	t.calls = append(t.calls, c)
	err := t.fails[c.Op]
	delete(t.fails, c.Op)
	return err
}

// Read returns the issue set for ref, or an error wrapping store.ErrNotFound.
func (t *Tracker) Read(_ context.Context, ref issuetracker.Ref) (issuetracker.Issue, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.record(Call{Op: OpRead, Ref: ref}); err != nil {
		return issuetracker.Issue{}, err
	}
	if err := t.readErrs[ref]; err != nil {
		return issuetracker.Issue{}, err
	}
	issue, ok := t.issues[ref]
	if !ok {
		return issuetracker.Issue{}, fmt.Errorf("%w: issue %s", store.ErrNotFound, ref)
	}
	return issue, nil
}

// UpsertStatusComment keeps the latest body for ref and marker.
func (t *Tracker) UpsertStatusComment(_ context.Context, ref issuetracker.Ref, marker, body string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.record(Call{Op: OpUpsert, Ref: ref, Marker: marker, Body: body}); err != nil {
		return err
	}
	t.comments[commentKey{ref, marker}] = body
	return nil
}

// Close sets the issue's state to closed. It succeeds when the issue is
// already closed and fails with an error wrapping store.ErrNotFound when no
// issue is set for ref.
func (t *Tracker) Close(_ context.Context, ref issuetracker.Ref) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.record(Call{Op: OpClose, Ref: ref}); err != nil {
		return err
	}
	issue, ok := t.issues[ref]
	if !ok {
		return fmt.Errorf("%w: issue %s", store.ErrNotFound, ref)
	}
	issue.State = issuetracker.StateClosed
	t.issues[ref] = issue
	return nil
}
