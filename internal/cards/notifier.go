// Package cards makes a task tracker card match its resource from the events
// the processor delivers.
package cards

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/notifier"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// NotifierName is the consumer name of the card notifier.
const NotifierName = "cards"

// staleClaim is how long a claim on a card being created is respected.
const staleClaim = 5 * time.Minute

// Source reads a resource as it is now and builds its card request.
type Source interface {
	CardRequest(ctx context.Context, kind domain.Kind, id int64) (service.CardSource, error)
	PullRequestLink(ctx context.Context, milestoneID int64) (taskmanager.PullRequestLink, bool, error)
}

// Notifier makes the card of an event's resource match the resource.
type Notifier struct {
	Store store.Store
	// Source builds card requests; the service satisfies it.
	Source Source
	// ProviderName keys the card records, such as jira.
	ProviderName string
	// Provider builds and validates the task manager provider. It is called
	// on the first event that needs the provider and again after a failure.
	Provider func() (taskmanager.Provider, error)
	Config   config.TaskManagerConfig
	Now      func() time.Time
	// Log receives warnings; nil discards them.
	Log *slog.Logger

	built *builtProvider
}

type builtProvider struct {
	mu sync.Mutex
	p  taskmanager.Provider
}

var _ notifier.Notifier = (*Notifier)(nil)

// New returns a Notifier, defaulting Now to the current time in UTC.
func New(n Notifier) (*Notifier, error) {
	switch {
	case n.Store == nil:
		return nil, fmt.Errorf("%w: card notifier needs a store", domain.ErrInvalid)
	case n.Source == nil:
		return nil, fmt.Errorf("%w: card notifier needs a source", domain.ErrInvalid)
	case n.ProviderName == "":
		return nil, fmt.Errorf("%w: card notifier needs a provider name", domain.ErrInvalid)
	case n.Provider == nil:
		return nil, fmt.Errorf("%w: card notifier needs a provider function", domain.ErrInvalid)
	}
	if n.Now == nil {
		n.Now = func() time.Time { return time.Now().UTC() }
	}
	if n.Log == nil {
		n.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	n.built = &builtProvider{}
	return &n, nil
}

// Name returns the consumer name.
func (n *Notifier) Name() string { return NotifierName }

// Types lists the events that can change a card.
func (n *Notifier) Types() []event.Type {
	return []event.Type{
		event.InitiativeCreated, event.InitiativeUpdated,
		event.MilestoneCreated, event.MilestoneUpdated, event.MilestoneStatusChanged,
		event.TaskCreated, event.TaskUpdated, event.TaskStatusChanged,
		event.InitiativeDeleted, event.MilestoneDeleted, event.TaskDeleted,
		event.PullRequestRecorded,
	}
}

// Notify makes the card of e's resource match the resource as it is now. It
// never applies the event's payload.
func (n *Notifier) Notify(ctx context.Context, e event.Event) error {
	kind := e.Type.Kind()
	listed := n.Config.HasCardKind(string(kind))
	switch e.Type {
	case event.InitiativeCreated, event.MilestoneCreated, event.TaskCreated:
		if !listed {
			return nil
		}
	case event.InitiativeUpdated, event.MilestoneUpdated, event.MilestoneStatusChanged,
		event.TaskUpdated, event.TaskStatusChanged:
		rec, err := n.Store.GetCard(ctx, kind, e.ResourceID, n.ProviderName)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return nil
		case err != nil:
			return fmt.Errorf("get card record of %s: %w", domain.FormatID(kind, e.ResourceID), err)
		case rec.Key == "" && !listed:
			return nil
		}
	case event.InitiativeDeleted, event.MilestoneDeleted, event.TaskDeleted:
		return n.cancel(ctx, kind, e.ResourceID)
	case event.PullRequestRecorded:
		return n.linkPullRequest(ctx, e.ResourceID)
	default:
		return nil
	}
	_, err := n.ensure(ctx, kind, e.ResourceID, ensureOpts{
		Sprint:  true,
		Started: e.Type == event.MilestoneStatusChanged,
	})
	return err
}

// linkPullRequest shows the milestone's recorded pull request on its card. It
// never creates a card, and a pull request cleared since is left alone.
func (n *Notifier) linkPullRequest(ctx context.Context, milestoneID int64) error {
	name := domain.FormatID(domain.KindMilestone, milestoneID)
	rec, err := n.Store.GetCard(ctx, domain.KindMilestone, milestoneID, n.ProviderName)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil
	case err != nil:
		return fmt.Errorf("get card record of %s: %w", name, err)
	case rec.Key == "":
		return nil
	}
	link, ok, err := n.Source.PullRequestLink(ctx, milestoneID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil
	case err != nil:
		return fmt.Errorf("build pull request link of %s: %w", name, err)
	case !ok:
		return nil
	}
	p, err := n.provider()
	if err != nil {
		return err
	}
	linker, ok := p.(taskmanager.PullRequestLinker)
	if !ok {
		return nil
	}
	if err := linker.LinkPullRequest(ctx, rec.Key, link); err != nil {
		return n.fail(ctx, rec, n.Now(), fmt.Errorf("%s%s for %s: %w", linkFailure, rec.Key, name, err))
	}
	if strings.HasPrefix(rec.LastError, linkFailure) {
		rec.LastError = ""
		if err := n.Store.SaveCard(ctx, rec); err != nil {
			return fmt.Errorf("save card record of %s: %w", name, err)
		}
	}
	return nil
}

// linkFailure starts the LastError of a failed pull request link.
const linkFailure = "link pull request to card "

// cancel moves the card of a deleted resource to the cancelled status and
// removes its record. The card itself is never deleted.
func (n *Notifier) cancel(ctx context.Context, kind domain.Kind, id int64) error {
	name := domain.FormatID(kind, id)
	rec, err := n.Store.GetCard(ctx, kind, id, n.ProviderName)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil
	case err != nil:
		return fmt.Errorf("get card record of %s: %w", name, err)
	}
	if rec.Key != "" {
		p, err := n.provider()
		if err != nil {
			return err
		}
		if err := p.SetStatus(ctx, rec.Key, string(domain.StatusCancelled)); err != nil {
			return n.fail(ctx, rec, n.Now(), fmt.Errorf("cancel card %s for %s: %w", rec.Key, name, err))
		}
	}
	if err := n.Store.DeleteCard(ctx, kind, id, n.ProviderName); err != nil {
		return fmt.Errorf("delete card record of %s: %w", name, err)
	}
	return nil
}

// provider returns the provider, building it when it is not built yet.
func (n *Notifier) provider() (taskmanager.Provider, error) {
	n.built.mu.Lock()
	defer n.built.mu.Unlock()
	if n.built.p != nil {
		return n.built.p, nil
	}
	p, err := n.Provider()
	if err != nil {
		return nil, fmt.Errorf("task manager provider %s: %w", n.ProviderName, err)
	}
	if p == nil {
		return nil, fmt.Errorf("task manager provider %s: none was built", n.ProviderName)
	}
	n.built.p = p
	return p, nil
}

// ensureOpts says what ensure may do besides making the card match.
type ensureOpts struct {
	// Sprint allows adding a milestone's card to a sprint.
	Sprint bool
	// Started says the event moved the resource's status, which is when a
	// card is added to a sprint under the started moment.
	Started bool
}

// ensure makes the card of the resource match it and returns the card's key,
// which is empty when the resource no longer exists.
func (n *Notifier) ensure(ctx context.Context, kind domain.Kind, id int64, opts ensureOpts) (string, error) {
	src, err := n.Source.CardRequest(ctx, kind, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return "", nil
	case err != nil:
		return "", fmt.Errorf("build card request for %s: %w", domain.FormatID(kind, id), err)
	}
	req := src.Request
	if src.Parent != nil {
		if req.ParentKey, err = n.parentKey(ctx, *src.Parent, req.ID); err != nil {
			return "", err
		}
	}
	rec, err := n.Store.GetCard(ctx, kind, id, n.ProviderName)
	switch {
	case errors.Is(err, store.ErrNotFound):
		rec = taskmanager.Record{Kind: kind, EntityID: id, Provider: n.ProviderName}
	case err != nil:
		return "", fmt.Errorf("get card record of %s: %w", req.ID, err)
	}
	req.PreviousParentKey = rec.ParentKey
	hash := req.Hash()
	switch rec.Pending(hash) {
	case taskmanager.PendingNone:
		return rec.Key, nil
	case taskmanager.PendingCreate:
		return n.create(ctx, rec, req, hash, opts)
	default:
		return rec.Key, n.update(ctx, rec, req, hash, opts)
	}
}

// parentKey finds the key of the parent's card, creating the card first when
// its kind is listed.
func (n *Notifier) parentKey(ctx context.Context, parent service.CardParent, childID string) (string, error) {
	parentID := domain.FormatID(parent.Kind, parent.ID)
	rec, err := n.Store.GetCard(ctx, parent.Kind, parent.ID, n.ProviderName)
	switch {
	case err == nil && rec.Key != "":
		return rec.Key, nil
	case err != nil && !errors.Is(err, store.ErrNotFound):
		return "", fmt.Errorf("get card record of %s: %w", parentID, err)
	}
	if !n.Config.HasCardKind(string(parent.Kind)) {
		return "", fmt.Errorf("card for %s needs the card of its parent %s: add %s to task_manager.card_kinds", childID, parentID, parent.Kind)
	}
	key, err := n.ensure(ctx, parent.Kind, parent.ID, ensureOpts{Sprint: true})
	if err != nil {
		return "", fmt.Errorf("parent card %s: %w", parentID, err)
	}
	if key == "" {
		return "", fmt.Errorf("parent card %s: the resource no longer exists", parentID)
	}
	return key, nil
}

func (n *Notifier) create(ctx context.Context, rec taskmanager.Record, req taskmanager.CardRequest, hash string, opts ensureOpts) (string, error) {
	p, err := n.provider()
	if err != nil {
		return "", err
	}
	now := n.Now()
	// A recorded failure means no process is creating the card, so the
	// claim is not held against the retry.
	stale := staleClaim
	if rec.LastError != "" {
		stale = 0
	}
	claimed, err := n.Store.ClaimCard(ctx, rec.Kind, rec.EntityID, n.ProviderName, now, stale)
	switch {
	case err != nil:
		return "", fmt.Errorf("claim card for %s: %w", req.ID, err)
	case !claimed:
		return "", fmt.Errorf("card for %s is being created by another process", req.ID)
	}
	card, err := p.Create(ctx, req)
	if err != nil {
		err = fmt.Errorf("create card for %s: %w", req.ID, err)
		return "", n.fail(ctx, taskmanager.Record{Kind: rec.Kind, EntityID: rec.EntityID, Provider: n.ProviderName}, now, err)
	}
	rec = taskmanager.Record{
		Kind: rec.Kind, EntityID: rec.EntityID, Provider: n.ProviderName,
		Key: card.Key, URL: card.URL, AttemptedAt: now,
	}
	if err := n.Store.SaveCard(ctx, rec); err != nil {
		return card.Key, fmt.Errorf("save card record of %s (card %s was created): %w", req.ID, card.Key, err)
	}
	if err := n.finish(ctx, p, rec, req, hash); err != nil {
		return card.Key, err
	}
	if opts.Sprint && n.sprintMoment() == taskmanager.SprintMomentCreated {
		n.addToSprint(ctx, p, rec, req, taskmanager.SprintMomentCreated)
	}
	return card.Key, nil
}

func (n *Notifier) update(ctx context.Context, rec taskmanager.Record, req taskmanager.CardRequest, hash string, opts ensureOpts) error {
	p, err := n.provider()
	if err != nil {
		return err
	}
	now := n.Now()
	if err := p.Update(ctx, rec.Key, req); err != nil {
		return n.fail(ctx, rec, now, fmt.Errorf("update card %s for %s: %w", rec.Key, req.ID, err))
	}
	if err := n.finish(ctx, p, rec, req, hash); err != nil {
		return err
	}
	if opts.Sprint && opts.Started && req.Status == string(domain.StatusInProgress) && n.sprintMoment() == taskmanager.SprintMomentStarted {
		n.addToSprint(ctx, p, rec, req, taskmanager.SprintMomentStarted)
	}
	return nil
}

// sprintMoment returns the configured moment of a sprint add.
func (n *Notifier) sprintMoment() string {
	if n.Config.Jira.Sprint.When == taskmanager.SprintMomentStarted {
		return taskmanager.SprintMomentStarted
	}
	return taskmanager.SprintMomentCreated
}

// addToSprint asks a provider that can to add a milestone's card to a sprint.
// It is tried once: a failure or a note is logged and kept on the card record
// and never fails the delivery.
func (n *Notifier) addToSprint(ctx context.Context, p taskmanager.Provider, rec taskmanager.Record, req taskmanager.CardRequest, moment string) {
	adder, ok := p.(taskmanager.SprintAdder)
	if !ok || req.Kind != domain.KindMilestone {
		return
	}
	note, err := adder.AddToSprint(ctx, rec.Key, taskmanager.SprintRequest{Kind: req.Kind, Moment: moment, Sprint: req.Sprint})
	var msg string
	switch {
	case err != nil:
		msg = "not added to a sprint: " + err.Error()
	case note != "":
		msg = "sprint: " + note
	default:
		return
	}
	n.Log.Warn("card sprint", "card", rec.Key, "id", req.ID, "problem", msg)
	cur, err := n.Store.GetCard(ctx, rec.Kind, rec.EntityID, n.ProviderName)
	if err != nil {
		n.Log.Warn("card sprint: record not saved", "card", rec.Key, "id", req.ID, "error", err)
		return
	}
	cur.LastError = msg
	if err := n.Store.SaveCard(ctx, cur); err != nil {
		n.Log.Warn("card sprint: record not saved", "card", rec.Key, "id", req.ID, "error", err)
	}
}

// finish moves the card to the request's status and records the content as
// synced. A failed move leaves the hash alone, so the next event retries.
func (n *Notifier) finish(ctx context.Context, p taskmanager.Provider, rec taskmanager.Record, req taskmanager.CardRequest, hash string) error {
	if req.Status != "" {
		if err := p.SetStatus(ctx, rec.Key, req.Status); err != nil {
			return n.fail(ctx, rec, n.Now(), fmt.Errorf("set status of card %s for %s: %w", rec.Key, req.ID, err))
		}
	}
	rec.ContentHash = hash
	rec.ParentKey = req.ParentKey
	rec.SyncedAt = n.Now()
	rec.LastError = ""
	if err := n.Store.SaveCard(ctx, rec); err != nil {
		return fmt.Errorf("save card record of %s: %w", req.ID, err)
	}
	return nil
}

// fail records cause on the card record and returns it, joined with any
// failure to record it.
func (n *Notifier) fail(ctx context.Context, rec taskmanager.Record, at time.Time, cause error) error {
	rec.LastError = cause.Error()
	rec.AttemptedAt = at
	if err := n.Store.SaveCard(ctx, rec); err != nil {
		return errors.Join(cause, fmt.Errorf("save card record: %w", err))
	}
	return cause
}
