// Package watch polls a source and renders it whenever its snapshot changes.
package watch

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/store"
)

const (
	MinInterval     = 100 * time.Millisecond
	DefaultInterval = time.Second
	TickPeriod      = 250 * time.Millisecond
)

// State says whether the watched item is finished or stuck.
type State int

const (
	NotDone State = iota
	Done
	Stuck
)

// Snapshot is what one poll produced.
type Snapshot struct {
	Text  string
	JSON  []byte
	State State
}

// Equal reports whether both snapshots render the same.
func (s Snapshot) Equal(o Snapshot) bool {
	return s.Text == o.Text && bytes.Equal(s.JSON, o.JSON)
}

// Source fetches the current snapshot.
type Source func(ctx context.Context) (Snapshot, error)

// Renderer draws snapshots; prev is nil for the first update.
type Renderer interface {
	Start() error
	Update(prev, cur *Snapshot) error
	Tick(now time.Time) error
	Notice(message string) error
	Stop() error
}

// Options configures Run. A nil Clock means RealClock.
type Options struct {
	Interval  time.Duration
	UntilDone bool
	Clock     Clock
}

// Validate rejects an interval below MinInterval.
func (o Options) Validate() error {
	if o.Interval < MinInterval {
		return errors.New("interval must be at least 100ms")
	}
	return nil
}

// StuckError ends an until-done watch whose item needs a person.
type StuckError struct{}

func (StuckError) Error() string { return "stopped: needs a person" }
func (StuckError) Unwrap() error { return errs.ErrNeedsHuman }

func isTransient(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, store.ErrBusy) {
		return true
	}
	msg := err.Error()
	for _, s := range []string{"database is locked", "SQLITE_BUSY", "database table is locked"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

func isClosedOutput(err error) bool {
	return errors.Is(err, syscall.EPIPE) || errors.Is(err, os.ErrClosed)
}

// render passes a renderer error through, treating a closed output as a clean end.
func render(err error) (stop bool, ret error) {
	switch {
	case err == nil:
		return false, nil
	case isClosedOutput(err):
		return true, nil
	}
	return true, err
}

// Run polls src until ctx is cancelled, a fatal error occurs, the output
// closes, or (with UntilDone) the watched item finishes or gets stuck.
func Run(ctx context.Context, src Source, opts Options, r Renderer) (err error) {
	clock := opts.Clock
	if clock == nil {
		clock = RealClock{}
	}

	if err := r.Start(); err != nil {
		if isClosedOutput(err) {
			err = nil
		}
		return errors.Join(err, r.Stop())
	}
	defer func() {
		if stopErr := r.Stop(); stopErr != nil && !isClosedOutput(stopErr) {
			err = errors.Join(err, stopErr)
		}
	}()

	var prev *Snapshot
	noticed := false

	// poll returns stop=true when the watch must end with ret.
	poll := func() (stop bool, ret error) {
		cur, ferr := src(ctx)
		if ctx.Err() != nil {
			return true, errs.ErrInterrupted
		}
		if ferr != nil {
			if prev == nil || !isTransient(ferr) {
				return true, ferr
			}
			noticed = true
			return render(r.Notice("waiting: " + strings.Join(strings.Fields(ferr.Error()), " ")))
		}
		if noticed {
			noticed = false
			if stop, ret := render(r.Notice("")); stop {
				return stop, ret
			}
		}
		if prev == nil || !cur.Equal(*prev) {
			var p *Snapshot
			if prev != nil {
				pc := *prev
				p = &pc
			}
			c := cur
			if stop, ret := render(r.Update(p, &c)); stop {
				return stop, ret
			}
		}
		prev = &cur
		if opts.UntilDone {
			switch cur.State {
			case Done:
				return true, nil
			case Stuck:
				return true, StuckError{}
			}
		}
		return false, nil
	}

	if stop, ret := poll(); stop {
		return ret
	}

	pollTicker := clock.NewTicker(opts.Interval)
	defer pollTicker.Stop()
	tickTicker := clock.NewTicker(TickPeriod)
	defer tickTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return errs.ErrInterrupted
		case <-pollTicker.C():
			if stop, ret := poll(); stop {
				return ret
			}
		case <-tickTicker.C():
			if stop, ret := render(r.Tick(clock.Now())); stop {
				return ret
			}
		}
	}
}
