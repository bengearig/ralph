package cards

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// staleClaim is how long a claim on a card being created is respected.
const staleClaim = 5 * time.Minute

// Results of Engine.Ensure.
const (
	ResultCreated = "created"
	ResultUpdated = "updated"
	ResultInSync  = "in_sync"
	ResultSkipped = "skipped"
)

// Engine makes the card of a resource match the resource. The Notifier and the
// Syncer both use it.
type Engine struct {
	Store store.Store
	// Source builds card requests; the service satisfies it.
	Source Source
	// ProviderName keys the card records, such as jira.
	ProviderName string
	// Provider builds and validates the task manager provider. It is called
	// on the first use that needs the provider and again after a failure.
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

// EnsureOptions says what Ensure may do besides making an existing card match.
type EnsureOptions struct {
	// CreateMissing allows creating the card when the resource has no card
	// key yet.
	CreateMissing bool
	// AddToSprint allows adding a milestone's card to a sprint.
	AddToSprint bool

	// started says the change moved the resource's status, which is when a
	// card is added to a sprint under the started moment.
	started bool
}

// Outcome is what Ensure did. Key is empty when the resource has no card.
type Outcome struct {
	Result string
	Key    string
	URL    string
	Reason string
}

// NewEngine returns an Engine, defaulting Now to the current time in UTC.
func NewEngine(e Engine) (*Engine, error) {
	switch {
	case e.Store == nil:
		return nil, fmt.Errorf("%w: card engine needs a store", domain.ErrInvalid)
	case e.Source == nil:
		return nil, fmt.Errorf("%w: card engine needs a source", domain.ErrInvalid)
	case e.ProviderName == "":
		return nil, fmt.Errorf("%w: card engine needs a provider name", domain.ErrInvalid)
	case e.Provider == nil:
		return nil, fmt.Errorf("%w: card engine needs a provider function", domain.ErrInvalid)
	}
	if e.Now == nil {
		e.Now = func() time.Time { return time.Now().UTC() }
	}
	if e.Log == nil {
		e.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	e.built = &builtProvider{}
	return &e, nil
}

// provider returns the provider, building it when it is not built yet.
func (e *Engine) provider() (taskmanager.Provider, error) {
	e.built.mu.Lock()
	defer e.built.mu.Unlock()
	if e.built.p != nil {
		return e.built.p, nil
	}
	p, err := e.Provider()
	if err != nil {
		return nil, fmt.Errorf("task manager provider %s: %w", e.ProviderName, err)
	}
	if p == nil {
		return nil, fmt.Errorf("task manager provider %s: none was built", e.ProviderName)
	}
	e.built.p = p
	return p, nil
}

// Ensure makes the card of the resource match it. A resource that no longer
// exists, or that has no card and may not be given one, is skipped. On a
// failure the outcome still carries the card's key when one was created.
func (e *Engine) Ensure(ctx context.Context, kind domain.Kind, id int64, o EnsureOptions) (Outcome, error) {
	src, err := e.Source.CardRequest(ctx, kind, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return Outcome{Result: ResultSkipped, Reason: "the resource no longer exists"}, nil
	case err != nil:
		return Outcome{}, fmt.Errorf("build card request for %s: %w", domain.FormatID(kind, id), err)
	}
	req := src.Request
	rec, err := e.Store.GetCard(ctx, kind, id, e.ProviderName)
	switch {
	case errors.Is(err, store.ErrNotFound):
		rec = taskmanager.Record{Kind: kind, EntityID: id, Provider: e.ProviderName}
	case err != nil:
		return Outcome{}, fmt.Errorf("get card record of %s: %w", req.ID, err)
	}
	if rec.Key == "" && !o.CreateMissing {
		return Outcome{Result: ResultSkipped, Reason: "the resource has no card"}, nil
	}
	if src.Parent != nil {
		if req.ParentKey, err = e.parentKey(ctx, *src.Parent, req.ID); err != nil {
			return Outcome{}, err
		}
	}
	req.PreviousParentKey = rec.ParentKey
	hash := req.Hash()
	switch rec.Pending(hash) {
	case taskmanager.PendingNone:
		return Outcome{Result: ResultInSync, Key: rec.Key, URL: rec.URL}, nil
	case taskmanager.PendingCreate:
		return e.create(ctx, rec, req, hash, o)
	default:
		if err := e.update(ctx, rec, req, hash, o); err != nil {
			return Outcome{Key: rec.Key}, err
		}
		return Outcome{Result: ResultUpdated, Key: rec.Key, URL: rec.URL}, nil
	}
}

// parentKey finds the key of the parent's card, creating the card first when
// its kind is listed.
func (e *Engine) parentKey(ctx context.Context, parent service.CardParent, childID string) (string, error) {
	parentID := domain.FormatID(parent.Kind, parent.ID)
	rec, err := e.Store.GetCard(ctx, parent.Kind, parent.ID, e.ProviderName)
	switch {
	case err == nil && rec.Key != "":
		return rec.Key, nil
	case err != nil && !errors.Is(err, store.ErrNotFound):
		return "", fmt.Errorf("get card record of %s: %w", parentID, err)
	}
	if !e.Config.HasCardKind(string(parent.Kind)) {
		return "", fmt.Errorf("card for %s needs the card of its parent %s: add %s to task_manager.card_kinds", childID, parentID, parent.Kind)
	}
	out, err := e.Ensure(ctx, parent.Kind, parent.ID, EnsureOptions{CreateMissing: true, AddToSprint: true})
	if err != nil {
		return "", fmt.Errorf("parent card %s: %w", parentID, err)
	}
	if out.Key == "" {
		return "", fmt.Errorf("parent card %s: the resource no longer exists", parentID)
	}
	return out.Key, nil
}

func (e *Engine) create(ctx context.Context, rec taskmanager.Record, req taskmanager.CardRequest, hash string, o EnsureOptions) (Outcome, error) {
	p, err := e.provider()
	if err != nil {
		return Outcome{}, err
	}
	now := e.Now()
	claimed, err := e.Store.ClaimCard(ctx, rec.Kind, rec.EntityID, e.ProviderName, now, staleClaim)
	switch {
	case err != nil:
		return Outcome{}, fmt.Errorf("claim card for %s: %w", req.ID, err)
	case !claimed:
		return Outcome{}, fmt.Errorf("card for %s is being created by another process", req.ID)
	}
	card, err := p.Create(ctx, req)
	if err != nil {
		err = fmt.Errorf("create card for %s: %w", req.ID, err)
		return Outcome{}, e.fail(ctx, taskmanager.Record{Kind: rec.Kind, EntityID: rec.EntityID, Provider: e.ProviderName}, now, err)
	}
	rec = taskmanager.Record{
		Kind: rec.Kind, EntityID: rec.EntityID, Provider: e.ProviderName,
		Key: card.Key, URL: card.URL, AttemptedAt: now,
	}
	out := Outcome{Result: ResultCreated, Key: card.Key, URL: card.URL}
	// What the task manager did is recorded even when ctx is cancelled.
	if err := e.Store.SaveCard(context.WithoutCancel(ctx), rec); err != nil {
		return Outcome{Key: card.Key, URL: card.URL}, fmt.Errorf("save card record of %s (card %s was created): %w", req.ID, card.Key, err)
	}
	if err := e.finish(ctx, p, rec, req, hash); err != nil {
		return Outcome{Key: card.Key, URL: card.URL}, err
	}
	if o.AddToSprint && e.sprintMoment() == taskmanager.SprintMomentCreated {
		e.addToSprint(ctx, p, rec, req, taskmanager.SprintMomentCreated)
	}
	return out, nil
}

func (e *Engine) update(ctx context.Context, rec taskmanager.Record, req taskmanager.CardRequest, hash string, o EnsureOptions) error {
	p, err := e.provider()
	if err != nil {
		return err
	}
	now := e.Now()
	if err := p.Update(ctx, rec.Key, req); err != nil {
		return e.fail(ctx, rec, now, fmt.Errorf("update card %s for %s: %w", rec.Key, req.ID, err))
	}
	if err := e.finish(ctx, p, rec, req, hash); err != nil {
		return err
	}
	if o.AddToSprint && o.started && req.Status == string(domain.StatusInProgress) && e.sprintMoment() == taskmanager.SprintMomentStarted {
		e.addToSprint(ctx, p, rec, req, taskmanager.SprintMomentStarted)
	}
	return nil
}

// sprintMoment returns the configured moment of a sprint add.
func (e *Engine) sprintMoment() string {
	if e.Config.Jira.Sprint.When == taskmanager.SprintMomentStarted {
		return taskmanager.SprintMomentStarted
	}
	return taskmanager.SprintMomentCreated
}

// addToSprint asks a provider that can to add a milestone's card to a sprint.
// It is tried once: a failure or a note is logged and kept on the card record
// and never fails the delivery.
func (e *Engine) addToSprint(ctx context.Context, p taskmanager.Provider, rec taskmanager.Record, req taskmanager.CardRequest, moment string) {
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
	e.Log.Warn("card sprint", "card", rec.Key, "id", req.ID, "problem", msg)
	ctx = context.WithoutCancel(ctx)
	cur, err := e.Store.GetCard(ctx, rec.Kind, rec.EntityID, e.ProviderName)
	if err != nil {
		e.Log.Warn("card sprint: record not saved", "card", rec.Key, "id", req.ID, "error", err)
		return
	}
	cur.LastError = domain.CleanText(msg)
	if err := e.Store.SaveCard(ctx, cur); err != nil {
		e.Log.Warn("card sprint: record not saved", "card", rec.Key, "id", req.ID, "error", err)
	}
}

// finish moves the card to the request's status and records the content as
// synced. A failed move leaves the hash alone, so the next event retries.
func (e *Engine) finish(ctx context.Context, p taskmanager.Provider, rec taskmanager.Record, req taskmanager.CardRequest, hash string) error {
	if req.Status != "" {
		if err := p.SetStatus(ctx, rec.Key, req.Status); err != nil {
			return e.fail(ctx, rec, e.Now(), fmt.Errorf("set status of card %s for %s: %w", rec.Key, req.ID, err))
		}
	}
	rec.ContentHash = hash
	rec.ParentKey = req.ParentKey
	rec.SyncedAt = e.Now()
	rec.LastError = ""
	if err := e.Store.SaveCard(context.WithoutCancel(ctx), rec); err != nil {
		return fmt.Errorf("save card record of %s: %w", req.ID, err)
	}
	return nil
}

// fail records cause on the card record and returns it, joined with any
// failure to record it.
func (e *Engine) fail(ctx context.Context, rec taskmanager.Record, at time.Time, cause error) error {
	rec.LastError = domain.CleanText(cause.Error())
	rec.AttemptedAt = at
	if err := e.Store.SaveCard(context.WithoutCancel(ctx), rec); err != nil {
		return errors.Join(cause, fmt.Errorf("save card record: %w", err))
	}
	return cause
}
