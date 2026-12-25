// Package processor dispatches recorded events to consumers and delivers them
// with retries.
package processor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

const maxErrorLength = 2000

const (
	defaultLease   = 5 * time.Minute
	defaultBatch   = 50
	firstBackoff   = 30 * time.Second
	maxBackoff     = time.Hour
	backoffDoubles = 7
)

// Handler consumes events. An empty Types means every type.
type Handler interface {
	Name() string
	Types() []event.Type
	Handle(ctx context.Context, e event.Event) error
}

// Indexer embeds the chunks of one owner; *search.Index satisfies it.
type Indexer interface {
	EmbedOwner(ctx context.Context, st store.Store, owner store.Owner) (int, error)
}

// Options configures a Processor. Zero fields take their defaults.
type Options struct {
	Store     store.Store
	ProjectID int64
	Handlers  []Handler
	Indexer   Indexer
	// IndexError is the text recorded for a failed index item; nil records the
	// error's own. The log always gets the error.
	IndexError func(error) string
	Clock      func() time.Time
	Log        *slog.Logger
	Lease      time.Duration
	Batch      int
	Backoff    func(attempts int) time.Duration
}

// DefaultBackoff waits 30 seconds after the first failed attempt, doubling with
// each further one up to one hour.
func DefaultBackoff(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	if attempts > backoffDoubles {
		return maxBackoff
	}
	return min(firstBackoff<<(attempts-1), maxBackoff)
}

// PassOptions tunes one pass. RetryNow delivers rows that are not yet due.
// OneBatch stops after one batch of index items and one of deliveries, so that
// processors sharing a worker take turns. Closing Stop ends the pass before its
// next item. A pass with a Stop gives back the claims of the items it claimed
// but did not finish, whether it was stopped or cancelled.
type PassOptions struct {
	RetryNow bool
	OneBatch bool
	Stop     <-chan struct{}
}

func (o PassOptions) stopped() bool {
	select {
	case <-o.Stop:
		return true
	default:
		return false
	}
}

// record is the context the outcome of an item is written with.
func (o PassOptions) record(ctx context.Context) context.Context {
	if o.Stop == nil {
		return ctx
	}
	return context.WithoutCancel(ctx)
}

// Result counts what a pass did.
type Result struct {
	Dispatched, Delivered, Failed int
	// Embedded counts index inbox owners embedded; an owner whose embedding failed counts in Failed.
	Embedded int
	// More is set when a OneBatch pass filled a batch, so that rows may be left.
	More bool
}

func (r Result) String() string {
	return fmt.Sprintf("%d dispatched, %d delivered, %d failed", r.Dispatched, r.Delivered, r.Failed)
}

// Processor turns events into deliveries and hands them to handlers.
type Processor struct {
	st       store.Store
	project  int64
	handlers []Handler
	indexer  Indexer
	indexErr func(error) string
	names    []string
	clock    func() time.Time
	log      *slog.Logger
	lease    time.Duration
	batch    int
	backoff  func(attempts int) time.Duration
	wait     func(ctx context.Context, d time.Duration) error
}

// New validates the options and returns a Processor.
func New(o Options) (*Processor, error) {
	if o.Store == nil {
		return nil, fmt.Errorf("%w: processor needs a store", domain.ErrInvalid)
	}
	if o.ProjectID == 0 {
		return nil, fmt.Errorf("%w: processor needs a project", domain.ErrInvalid)
	}
	seen := make(map[string]bool, len(o.Handlers))
	names := make([]string, 0, len(o.Handlers))
	for _, h := range o.Handlers {
		if h == nil {
			return nil, fmt.Errorf("%w: nil handler", domain.ErrInvalid)
		}
		name := h.Name()
		if name == "" {
			return nil, fmt.Errorf("%w: handler with an empty name", domain.ErrInvalid)
		}
		if seen[name] {
			return nil, fmt.Errorf("%w: duplicate handler name %q", domain.ErrInvalid, name)
		}
		seen[name] = true
		names = append(names, name)
	}
	p := &Processor{
		st:       o.Store,
		project:  o.ProjectID,
		handlers: append([]Handler(nil), o.Handlers...),
		indexer:  o.Indexer,
		indexErr: o.IndexError,
		names:    names,
		clock:    o.Clock,
		log:      o.Log,
		lease:    o.Lease,
		batch:    o.Batch,
		backoff:  o.Backoff,
		wait:     sleepContext,
	}
	if p.clock == nil {
		p.clock = func() time.Time { return time.Now().UTC() }
	}
	if p.log == nil {
		p.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if p.lease <= 0 {
		p.lease = defaultLease
	}
	if p.batch <= 0 {
		p.batch = defaultBatch
	}
	if p.backoff == nil {
		p.backoff = DefaultBackoff
	}
	if p.indexErr == nil {
		p.indexErr = error.Error
	}
	return p, nil
}

// Register marks each handler that is new to the project as caught up, so that
// it receives the events recorded from now on. A pass does the same, but only
// for events recorded after it.
func (p *Processor) Register(ctx context.Context) error {
	for _, h := range p.handlers {
		name := h.Name()
		_, found, err := p.st.ConsumerMark(ctx, p.project, name)
		if err == nil && !found {
			err = p.st.InTx(ctx, func(tx store.Store) error {
				_, err := p.consumerMark(ctx, tx, name)
				return err
			})
		}
		if err != nil {
			return fmt.Errorf("registering %s: %w", name, err)
		}
	}
	return nil
}

// consumerMark returns the consumer's mark, setting that of a new consumer to
// the highest event ID.
func (p *Processor) consumerMark(ctx context.Context, tx store.Store, name string) (int64, error) {
	mark, found, err := tx.ConsumerMark(ctx, p.project, name)
	if err != nil || found {
		return mark, err
	}
	highest, err := tx.MaxEventID(ctx, p.project)
	if err != nil {
		return 0, err
	}
	return highest, tx.SetConsumerMark(ctx, p.project, name, highest)
}

// Once makes one pass: it dispatches new events, drains the index inbox, then
// delivers what is due.
func (p *Processor) Once(ctx context.Context, o PassOptions) (Result, error) {
	var res Result
	for _, h := range p.handlers {
		n, err := p.dispatch(ctx, o, h)
		res.Dispatched += n
		if err != nil {
			return res, err
		}
	}
	if err := p.drainIndex(ctx, o, &res); err != nil {
		return res, err
	}
	if err := p.deliver(ctx, o, &res); err != nil {
		return res, err
	}
	return res, nil
}

// Run makes a pass with o, reports it to onPass, waits interval and repeats
// until ctx is done, then returns its error. Only the first pass uses o, so
// RetryNow does not defeat the backoff of every later pass.
func (p *Processor) Run(ctx context.Context, interval time.Duration, o PassOptions, onPass func(Result, error)) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		res, err := p.Once(ctx, o)
		o = PassOptions{}
		if cerr := ctx.Err(); cerr != nil && err != nil {
			return cerr
		}
		if onPass != nil {
			onPass(res, err)
		}
		if err := p.wait(ctx, interval); err != nil {
			return err
		}
	}
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (p *Processor) dispatch(ctx context.Context, o PassOptions, h Handler) (int, error) {
	name, types := h.Name(), h.Types()
	total := 0
	for !o.stopped() {
		var created, listed int
		err := p.st.InTx(ctx, func(tx store.Store) error {
			created, listed = 0, 0
			mark, err := p.consumerMark(ctx, tx, name)
			if err != nil {
				return err
			}
			events, err := tx.ListEvents(ctx, p.project, event.Filter{AfterID: mark, Limit: p.batch})
			if err != nil {
				return err
			}
			listed = len(events)
			if listed == 0 {
				return nil
			}
			now := p.clock()
			var ds []event.Delivery
			for _, e := range events {
				if event.Matches(types, e.Type) {
					ds = append(ds, event.Delivery{EventID: e.ID, Consumer: name, NextAttemptAt: now})
				}
			}
			if len(ds) > 0 {
				if err := tx.CreateDeliveries(ctx, ds); err != nil {
					return err
				}
			}
			created = len(ds)
			return tx.SetConsumerMark(ctx, p.project, name, events[listed-1].ID)
		})
		if err != nil {
			return total, fmt.Errorf("dispatching to %s: %w", name, err)
		}
		total += created
		if listed < p.batch {
			break
		}
	}
	return total, nil
}

func (p *Processor) deliver(ctx context.Context, o PassOptions, res *Result) error {
	if len(p.handlers) == 0 {
		return nil
	}
	byName := make(map[string]Handler, len(p.handlers))
	for _, h := range p.handlers {
		byName[h.Name()] = h
	}
	// A failed row is unclaimed again, so the pass only moves forward.
	var afterEvent, afterID int64
	for !o.stopped() {
		rows, err := p.st.ClaimDeliveries(ctx, event.ClaimOptions{
			ProjectID:  p.project,
			Consumers:  p.names,
			Now:        p.clock(),
			Lease:      p.lease,
			Limit:      p.batch,
			IgnoreWait: o.RetryNow,

			AfterEventID: afterEvent,
			AfterID:      afterID,
		})
		if err != nil {
			return fmt.Errorf("claiming deliveries: %w", err)
		}
		for i, d := range rows {
			if d.EventID > afterEvent || d.EventID == afterEvent && d.ID > afterID {
				afterEvent, afterID = d.EventID, d.ID
			}
			if o.stopped() || ctx.Err() != nil {
				p.releaseDeliveries(ctx, o, rows[i:])
				return ctx.Err()
			}
			if err := p.deliverOne(ctx, o, byName[d.Consumer], d, res); err != nil {
				if ctx.Err() != nil {
					p.releaseDeliveries(ctx, o, rows[i:])
				}
				return err
			}
		}
		if len(rows) < p.batch {
			return nil
		}
		if o.OneBatch {
			res.More = true
			return nil
		}
	}
	return nil
}

func (p *Processor) drainIndex(ctx context.Context, o PassOptions, res *Result) error {
	if p.indexer == nil {
		return nil
	}
	var after int64
	for !o.stopped() {
		items, err := p.st.ClaimIndexItems(ctx, store.ClaimIndexOptions{
			ProjectID:  p.project,
			Now:        p.clock(),
			Lease:      p.lease,
			Limit:      p.batch,
			IgnoreWait: o.RetryNow,
			AfterID:    after,
		})
		if err != nil {
			return fmt.Errorf("claiming index items: %w", err)
		}
		for i, it := range items {
			after = max(after, it.ID)
			if o.stopped() || ctx.Err() != nil {
				p.releaseIndexItems(ctx, o, items[i:])
				return ctx.Err()
			}
			if err := p.indexOne(ctx, o, it, res); err != nil {
				if ctx.Err() != nil {
					p.releaseIndexItems(ctx, o, items[i:])
				}
				return err
			}
		}
		if len(items) < p.batch {
			return nil
		}
		if o.OneBatch {
			res.More = true
			return nil
		}
	}
	return nil
}

func (p *Processor) releaseDeliveries(ctx context.Context, o PassOptions, rows []event.Delivery) {
	ids := make([]int64, len(rows))
	for i, d := range rows {
		ids[i] = d.ID
	}
	p.release(ctx, o, ids, store.Store.ReleaseDelivery)
}

func (p *Processor) releaseIndexItems(ctx context.Context, o PassOptions, items []store.IndexItem) {
	ids := make([]int64, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	p.release(ctx, o, ids, store.Store.ReleaseIndexItem)
}

// release gives back the claims of a pass with a Stop, even once ctx is done. A
// claim that cannot be given back expires.
func (p *Processor) release(ctx context.Context, o PassOptions, ids []int64, one func(store.Store, context.Context, int64) error) {
	if o.Stop == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	err := p.st.InTx(ctx, func(tx store.Store) error {
		for _, id := range ids {
			// A row that is gone needs nothing.
			if err := one(tx, ctx, id); err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
		}
		return nil
	})
	if err != nil {
		p.log.Warn("releasing claims failed; the items are retried once they expire", "count", len(ids), "error", err)
	}
}

func (p *Processor) indexOne(ctx context.Context, o PassOptions, it store.IndexItem, res *Result) error {
	_, ierr := p.embed(ctx, it.Owner)
	// Cut off rather than failed.
	if ierr != nil && o.Stop != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	ctx = o.record(ctx)
	if ierr == nil || errors.Is(ierr, store.ErrNotFound) {
		if err := p.ignoreReplaced(ctx, p.st.CompleteIndexItem(ctx, it.ID)); err != nil {
			return fmt.Errorf("completing index item %d: %w", it.ID, err)
		}
		if ierr == nil {
			res.Embedded++
		}
		return nil
	}
	next := p.clock().Add(p.backoff(it.Attempts))
	err := p.st.FailIndexItem(ctx, it.ID, truncate(p.indexErr(ierr), maxErrorLength), next)
	// A row that is gone went with its project or was queued afresh.
	if !errors.Is(err, store.ErrNotFound) {
		p.log.Warn("indexing failed", "owner", domain.FormatID(it.Owner.Kind, it.Owner.ID), "error", ierr)
	}
	if err := p.ignoreReplaced(ctx, err); err != nil {
		return fmt.Errorf("recording failure of index item %d: %w", it.ID, err)
	}
	res.Failed++
	return nil
}

// ignoreReplaced drops the error for an index row that was queued afresh while
// it was in hand. The row of a deleted project stays an error.
func (p *Processor) ignoreReplaced(ctx context.Context, err error) error {
	if errors.Is(err, store.ErrNotFound) {
		if _, perr := p.st.GetProject(ctx, p.project); perr == nil {
			return nil
		}
	}
	return err
}

func (p *Processor) embed(ctx context.Context, owner store.Owner) (n int, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("indexer panicked: %v", r)
		}
	}()
	return p.indexer.EmbedOwner(ctx, p.st, owner)
}

func (p *Processor) deliverOne(ctx context.Context, o PassOptions, h Handler, d event.Delivery, res *Result) error {
	herr := p.call(ctx, h, d.Event)
	// Cut off rather than failed.
	if herr != nil && o.Stop != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	ctx = o.record(ctx)
	if herr == nil {
		if err := p.st.CompleteDelivery(ctx, d.ID, p.clock()); err != nil {
			return fmt.Errorf("completing delivery %d: %w", d.ID, err)
		}
		res.Delivered++
		return nil
	}
	next := p.clock().Add(p.backoff(d.Attempts))
	err := p.st.FailDelivery(ctx, d.ID, truncate(herr.Error(), maxErrorLength), next)
	// A delivery that is gone went with its project.
	if !errors.Is(err, store.ErrNotFound) {
		p.log.Warn("event delivery failed", "consumer", d.Consumer, "event", d.EventID, "error", herr)
	}
	if err != nil {
		return fmt.Errorf("recording failure of delivery %d: %w", d.ID, err)
	}
	res.Failed++
	return nil
}

func (p *Processor) call(ctx context.Context, h Handler, e event.Event) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("handler panicked: %v", r)
		}
	}()
	return h.Handle(ctx, e)
}

// truncate cuts s to n characters, without the NULs and invalid UTF-8 that not
// every store can hold.
func truncate(s string, n int) string {
	s = domain.CleanText(s)
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
