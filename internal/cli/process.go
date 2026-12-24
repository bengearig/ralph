package cli

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/processor"
)

// processReport is the JSON form of one pass.
type processReport struct {
	Embedded   int `json:"embedded"`
	Dispatched int `json:"dispatched"`
	Delivered  int `json:"delivered"`
	Failed     int `json:"failed"`
}

func (b *builder) processCommand() *cobra.Command {
	var once, retryNow bool
	cmd := &cobra.Command{
		Use:   "process",
		Short: "Embed queued text and deliver recorded events",
		Long: `Runs the processor: it embeds the owners queued for search and delivers recorded
events to their consumers, retrying failures with backoff.

With no flag it runs every processor.interval until interrupted (exit code 130),
printing a line for each pass that did anything. --once makes one pass, prints
its line and returns. --retry-now ignores the wait before a retry. A failed item
stays queued and does not fail the command; a store error does.

"process status" shows what is queued and what failed.

Other commands make a pass of their own first unless processor.auto is false.

A connected clone refuses it: the server does this work.`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{annotationNotConnected: refusedServerDoes, annotationSkipAuto: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				return a.process(ctx, once, processor.PassOptions{RetryNow: retryNow})
			})
		},
	}
	f := cmd.Flags()
	f.BoolVar(&once, "once", false, "make one pass and return")
	cmd.AddCommand(b.processStatusCommand())
	f.BoolVar(&retryNow, "retry-now", false, "ignore the wait before retrying failed items")
	return cmd
}

func (a *app) process(ctx context.Context, once bool, opts processor.PassOptions) error {
	local, err := a.localOnly()
	if err != nil {
		return err
	}
	if once {
		res, err := local.proc.Once(ctx, opts)
		if werr := a.writePass(res); werr != nil {
			return werr
		}
		if err != nil && ctx.Err() != nil {
			return fmt.Errorf("%w: %w", errs.ErrInterrupted, ctx.Err())
		}
		return err
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var failure error
	err = local.proc.Run(runCtx, a.cfg.Processor.Interval, opts, func(res processor.Result, err error) {
		if err != nil {
			failure = err
			cancel()
			return
		}
		if res != (processor.Result{}) {
			if failure = a.writePass(res); failure != nil {
				cancel()
			}
		}
	})
	switch {
	case failure != nil:
		return failure
	case ctx.Err() != nil:
		return fmt.Errorf("%w: %w", errs.ErrInterrupted, ctx.Err())
	}
	return err
}

func (a *app) writePass(res processor.Result) error {
	if a.json {
		return json.NewEncoder(a.rt.Out).Encode(processReport{
			Embedded: res.Embedded, Dispatched: res.Dispatched, Delivered: res.Delivered, Failed: res.Failed,
		})
	}
	_, err := fmt.Fprintf(a.rt.Out, "processed: %d embedded, %d delivered, %d failed\n", res.Embedded, res.Delivered, res.Failed)
	return err
}
