package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/watch"
)

// showWatch holds the watch flags of a show command.
type showWatch struct {
	Watch     bool
	Interval  time.Duration
	UntilDone bool
}

func addShowWatchFlags(cmd *cobra.Command) *showWatch {
	w := &showWatch{}
	f := cmd.Flags()
	f.BoolVarP(&w.Watch, "watch", "w", false, "poll and show the output again whenever it changes")
	f.DurationVar(&w.Interval, "interval", watch.DefaultInterval, "how often to poll for changes with --watch (minimum 100ms)")
	f.BoolVar(&w.UntilDone, "until-done", false, "with --watch, exit when the item is finished; exit 3 when it is stuck")
	return w
}

// check rejects flag combinations that make no sense; it runs before the project is opened.
func (w *showWatch) check(cmd *cobra.Command) error {
	if !w.Watch {
		if cmd.Flags().Changed("interval") {
			return fmt.Errorf("%w: --interval requires --watch", domain.ErrInvalid)
		}
		if w.UntilDone {
			return fmt.Errorf("%w: --until-done requires --watch", domain.ErrInvalid)
		}
		return nil
	}
	if w.Interval < watch.MinInterval {
		return fmt.Errorf("%w: --interval must be at least %s", domain.ErrInvalid, watch.MinInterval)
	}
	return nil
}

// showWatchHelp is the part of a show command's Long help that describes watching.
func showWatchHelp(item, finished, stuck string) string {
	return "With --watch the " + item + " is polled every --interval and shown again whenever it changes.\n" +
		"On a terminal the view is redrawn in place, lines that just changed are highlighted for three seconds,\n" +
		"and a footer shows the interval and the time of the last update. Otherwise, or with --json, one compact\n" +
		"JSON document is written per line for the first view and for every change; notices go to standard error.\n\n" +
		"With --until-done the watch ends when the " + item + " is finished (" + finished + ") and fails\n" +
		"when it is stuck (" + stuck + ").\n\n" +
		"Exit codes:\n" +
		"  0    the item finished with --until-done, or the output was closed\n" +
		"  3    the item is stuck and needs a person (with --until-done)\n" +
		"  130  interrupted\n" +
		"  1    any other error, including an item that no longer exists"
}

func (a *app) watchRenderer(interval time.Duration) watch.Renderer {
	if a.json || !a.rt.OutIsTerminal {
		return watch.NewJSONLines(a.rt.Out, a.rt.Err)
	}
	noColor := false
	for _, kv := range a.rt.Environ {
		if v, ok := strings.CutPrefix(kv, "NO_COLOR="); ok && v != "" {
			noColor = true
		}
	}
	return watch.NewTerminal(watch.TerminalOptions{
		Out: a.rt.Out, Size: a.rt.OutSize, Interval: interval, NoColor: noColor,
	})
}

func (a *app) watch(ctx context.Context, w *showWatch, src watch.Source) error {
	return watch.Run(ctx, src, watch.Options{Interval: w.Interval, UntilDone: w.UntilDone, Clock: a.watchClock},
		a.watchRenderer(w.Interval))
}

// watchSource builds a Source from a fetch function and the functions that
// render and classify its result. Once a fetch has succeeded, a missing item
// reads as deleted.
func watchSource[T any](fetch func(context.Context) (T, error), render func(io.Writer, T) error,
	state func(T) watch.State, id func(T) string) watch.Source {
	seen := ""
	return func(ctx context.Context) (watch.Snapshot, error) {
		detail, err := fetch(ctx)
		if err != nil {
			if seen != "" && errors.Is(err, store.ErrNotFound) {
				return watch.Snapshot{}, fmt.Errorf("%s no longer exists", seen)
			}
			return watch.Snapshot{}, err
		}
		seen = id(detail)
		var text bytes.Buffer
		if err := render(&text, detail); err != nil {
			return watch.Snapshot{}, err
		}
		data, err := json.Marshal(detail)
		if err != nil {
			return watch.Snapshot{}, err
		}
		return watch.Snapshot{Text: text.String(), JSON: data, State: state(detail)}, nil
	}
}

// listWatch holds the watch flags of a list command and of status.
type listWatch struct {
	Watch    bool
	Interval time.Duration
}

func addListWatchFlags(cmd *cobra.Command) *listWatch {
	w := &listWatch{}
	f := cmd.Flags()
	f.BoolVarP(&w.Watch, "watch", "w", false, "poll and show the output again whenever it changes")
	f.DurationVar(&w.Interval, "interval", watch.DefaultInterval, "how often to poll for changes with --watch (minimum 100ms)")
	return w
}

// check rejects flag combinations that make no sense; it runs before the project is opened.
func (w *listWatch) check(cmd *cobra.Command) error {
	if !w.Watch {
		if cmd.Flags().Changed("interval") {
			return fmt.Errorf("%w: --interval requires --watch", domain.ErrInvalid)
		}
		return nil
	}
	if w.Interval < watch.MinInterval {
		return fmt.Errorf("%w: --interval must be at least %s", domain.ErrInvalid, watch.MinInterval)
	}
	return nil
}

// listWatchHelp is the part of a list command's Long help that describes watching.
func listWatchHelp(item string) string {
	return "With --watch the " + item + " is polled every --interval and shown again whenever it changes.\n" +
		"On a terminal the view is redrawn in place, lines that just changed are highlighted for three seconds,\n" +
		"and a footer shows the interval and the time of the last update. Otherwise, or with --json, one compact\n" +
		"JSON document is written per line for the first view and for every change; notices go to standard error.\n" +
		"The watch ends on interruption (exit 130), on an error, or when an initiative or milestone named by a\n" +
		"filter no longer exists (exit 1)."
}

// runList prints a fetched value once, or with --watch shows it again whenever it changes.
// scope names the initiative or milestone a filter selects, or is empty.
func runList[T any](ctx context.Context, a *app, lw *listWatch, scope string,
	fetch func(context.Context) (T, error), render func(io.Writer, T) error) error {
	if lw.Watch {
		src := watchSource(fetch, render, func(T) watch.State { return watch.NotDone },
			func(T) string { return scope })
		return a.watch(ctx, &showWatch{Watch: true, Interval: lw.Interval}, src)
	}
	v, err := fetch(ctx)
	if err != nil {
		return err
	}
	if a.json {
		return writeJSON(a.rt.Out, v)
	}
	return render(a.rt.Out, v)
}
