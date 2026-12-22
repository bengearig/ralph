package domain

import (
	"fmt"
	"slices"
)

func field(name string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", name, err)
}

func firstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func atLeastOne(name string, n int) error {
	if n < 1 {
		return fmt.Errorf("%w: %s must be at least 1, got %d", ErrInvalid, name, n)
	}
	return nil
}

// Validate returns the first problem with p as an error wrapping ErrInvalid.
func (p Project) Validate() error {
	return firstError(
		field("Slug", ValidateSlug(p.Slug)),
		field("Name", RequireText("Name", p.Name)),
	)
}

// Validate returns the first problem with r as an error wrapping ErrInvalid.
func (r Repository) Validate() error {
	return firstError(
		RequireText("Name", r.Name),
		RequireText("BaseBranch", r.BaseBranch),
	)
}

// Validate returns the first problem with i as an error wrapping ErrInvalid.
func (i Initiative) Validate() error {
	return firstError(
		field("Slug", ValidateSlug(i.Slug)),
		RequireText("Title", i.Title),
		field("Git.BaseCommit", ValidCommit(i.Git.BaseCommit)),
	)
}

// Validate returns the first problem with m as an error wrapping ErrInvalid.
func (m Milestone) Validate() error {
	return firstError(
		field("Slug", ValidateSlug(m.Slug)),
		RequireText("Title", m.Title),
		atLeastOne("Position", m.Position),
		field("Git.BaseCommit", ValidCommit(m.Git.BaseCommit)),
		field("Git.HeadCommit", ValidCommit(m.Git.HeadCommit)),
		m.PullRequest.validate(),
	)
}

func (p PullRequestRecord) validate() error {
	if p.IsZero() {
		return nil
	}
	return firstError(
		RequireText("PullRequest.Provider", p.Provider),
		RequireText("PullRequest.Namespace", p.Namespace),
		RequireText("PullRequest.Repository", p.Repository),
		atLeastOne("PullRequest.Number", p.Number),
	)
}

// Validate returns the first problem with t as an error wrapping ErrInvalid.
func (t Task) Validate() error {
	var failures, blocked error
	if t.FailureCount < 0 {
		failures = fmt.Errorf("%w: FailureCount must not be negative, got %d", ErrInvalid, t.FailureCount)
	}
	if t.Status == StatusBlocked {
		blocked = RequireText("BlockedReason", t.BlockedReason)
	}
	var status error
	if !t.Status.Valid() {
		status = fmt.Errorf("%w: Status %q is not a task status", ErrInvalid, t.Status)
	}
	return firstError(
		RequireText("Title", t.Title),
		status,
		atLeastOne("Position", t.Position),
		failures,
		blocked,
		field("Commit", ValidCommit(t.Commit)),
	)
}

// Validate returns the first problem with n as an error wrapping ErrInvalid.
func (n TaskNote) Validate() error {
	var kind error
	switch n.Kind {
	case NoteGeneral, NoteKickback, NoteIteration:
	default:
		kind = fmt.Errorf("%w: Kind %q is not a note kind", ErrInvalid, n.Kind)
	}
	return firstError(kind, RequireText("Body", n.Body))
}

// Validate returns the first problem with d as an error wrapping ErrInvalid.
func (d Document) Validate() error {
	var kind, origin error
	if !slices.Contains(DocKinds(), d.Kind) {
		kind = fmt.Errorf("%w: Kind %q is not a document kind", ErrInvalid, d.Kind)
	}
	if d.OriginInitiativeID != nil && d.InitiativeID != nil {
		origin = fmt.Errorf("%w: OriginInitiativeID must be unset when InitiativeID is set", ErrInvalid)
	}
	return firstError(
		field("Slug", ValidateSlug(d.Slug)),
		RequireText("Title", d.Title),
		kind,
		origin,
	)
}
