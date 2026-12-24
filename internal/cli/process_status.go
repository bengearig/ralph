package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
)

const statusFailedLimit = 20

// failedItem is one failed delivery or index item.
type failedItem struct {
	Kind        string    `json:"kind"`
	ID          int64     `json:"id"`
	Consumer    string    `json:"consumer,omitempty"`
	Type        string    `json:"type,omitempty"`
	Resource    string    `json:"resource"`
	Attempts    int       `json:"attempts"`
	Error       string    `json:"error"`
	NextAttempt time.Time `json:"next_attempt_at"`
	recorded    time.Time
}

// processStatus is the JSON form of the queue's state.
type processStatus struct {
	QueuedDeliveries int          `json:"queued_deliveries"`
	FailedDeliveries int          `json:"failed_deliveries"`
	QueuedIndex      int          `json:"queued_index"`
	FailedIndex      int          `json:"failed_index"`
	Failed           []failedItem `json:"failed"`
}

func (b *builder) processStatusCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show queued and failed deliveries and index items",
		Long: `Prints how many event deliveries and index items are queued and how many of
those have failed, then one line for each failed item, newest first, up to
` + fmt.Sprint(statusFailedLimit) + `. A failed item whose next attempt is still ahead is marked waiting;
"process --once --retry-now" retries it at once. Failed items do not fail the
command. A connected clone refuses it: the server does this work.`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{annotationNotConnected: refusedServerDoes, annotationSkipAuto: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				st, err := a.processStatus(ctx)
				if err != nil {
					return err
				}
				return a.writeProcessStatus(st, time.Now().UTC())
			})
		},
	}
}

func (a *app) processStatus(ctx context.Context) (processStatus, error) {
	local, err := a.localOnly()
	if err != nil {
		return processStatus{}, err
	}
	pid := local.project.Project.ID
	counts, err := local.st.CountDeliveries(ctx, pid)
	if err != nil {
		return processStatus{}, err
	}
	deliveries, err := local.st.ListDeliveries(ctx, pid, event.DeliveryFilter{OnlyFailed: true, Limit: statusFailedLimit})
	if err != nil {
		return processStatus{}, err
	}
	failedIndex, err := local.st.ListIndexItems(ctx, pid, true, 0)
	if err != nil {
		return processStatus{}, err
	}
	queuedIndex, err := local.st.CountIndexQueue(ctx, pid)
	if err != nil {
		return processStatus{}, err
	}
	st := processStatus{
		QueuedDeliveries: counts.Queued, FailedDeliveries: counts.Failed,
		QueuedIndex: queuedIndex, FailedIndex: len(failedIndex),
		Failed: []failedItem{},
	}
	for _, d := range deliveries {
		st.Failed = append(st.Failed, failedItem{
			Kind: "delivery", ID: d.ID, Consumer: d.Consumer, Type: string(d.Event.Type),
			Resource: domain.FormatID(d.Event.Kind, d.Event.ResourceID),
			Attempts: d.Attempts, Error: d.LastError, NextAttempt: d.NextAttemptAt, recorded: d.Event.CreatedAt,
		})
	}
	for _, it := range failedIndex {
		st.Failed = append(st.Failed, failedItem{
			Kind: "index", ID: it.ID, Resource: domain.FormatID(it.Owner.Kind, it.Owner.ID),
			Attempts: it.Attempts, Error: it.LastError, NextAttempt: it.NextAttemptAt, recorded: it.QueuedAt,
		})
	}
	slices.SortStableFunc(st.Failed, func(x, y failedItem) int { return -x.recorded.Compare(y.recorded) })
	if len(st.Failed) > statusFailedLimit {
		st.Failed = st.Failed[:statusFailedLimit]
	}
	return st, nil
}

func (a *app) writeProcessStatus(st processStatus, now time.Time) error {
	if a.json {
		return json.NewEncoder(a.rt.Out).Encode(st)
	}
	w := a.rt.Out
	if _, err := fmt.Fprintf(w, "deliveries: %d queued, %d failed\nindex: %d queued, %d failed\n",
		st.QueuedDeliveries, st.FailedDeliveries, st.QueuedIndex, st.FailedIndex); err != nil {
		return err
	}
	for _, f := range st.Failed {
		next := "next try " + f.NextAttempt.Local().Format(time.TimeOnly)
		if f.NextAttempt.After(now) {
			next += " (waiting)"
		}
		var err error
		if f.Kind == "delivery" {
			_, err = fmt.Fprintf(w, "delivery %d %s %s %s: attempt %d, %s: %s\n", f.ID, f.Consumer, f.Type, f.Resource, f.Attempts, next, f.Error)
		} else {
			_, err = fmt.Fprintf(w, "index %s: attempt %d, %s: %s\n", f.Resource, f.Attempts, next, f.Error)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
