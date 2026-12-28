package doctor

import (
	"context"
	"fmt"
	"strconv"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/webhook"
)

const (
	checkDeliveryDeliveries = "delivery.deliveries"
	checkDeliveryIndex      = "delivery.index"
	checkDeliveryEvents     = "delivery.events"
)

// Longer lists of events or deliveries are not counted to their end.
const listLimit = 1000

// delivery is what the checks of one project's queues read; a server host has
// one per project. Its checks find warnings at most: queued work holds nothing up.
type delivery struct {
	st        store.Store
	projectID int64
	// automatic is set when events are dispatched without anyone asking.
	automatic                        bool
	deliveriesFix, indexFix, waitFix string
}

func unreadable(err error) Finding {
	return warning(err.Error(), "resolve the problem the message names")
}

func (d delivery) deliveries(ctx context.Context) Finding {
	ctx, cancel := context.WithTimeout(ctx, networkTimeout)
	defer cancel()
	counts, err := d.st.CountDeliveries(ctx, d.projectID)
	if err != nil {
		return unreadable(err)
	}
	if counts.Failed == 0 {
		return ok(fmt.Sprintf("%d queued", counts.Queued))
	}
	newest, err := d.st.ListDeliveries(ctx, d.projectID, event.DeliveryFilter{OnlyFailed: true, Limit: 1})
	if err != nil {
		return unreadable(err)
	}
	message := fmt.Sprintf("%d queued, %d failed", counts.Queued, counts.Failed)
	// Another process may have delivered it since the count.
	if len(newest) > 0 {
		message += fmt.Sprintf("; newest failure, consumer %s: %s", newest[0].Consumer, newest[0].LastError)
	}
	return warning(message, d.deliveriesFix)
}

func (d delivery) index(ctx context.Context) Finding {
	ctx, cancel := context.WithTimeout(ctx, networkTimeout)
	defer cancel()
	failed, err := d.st.ListIndexItems(ctx, d.projectID, true, 0)
	if err != nil {
		return unreadable(err)
	}
	queued, err := d.st.CountIndexQueue(ctx, d.projectID)
	if err != nil {
		return unreadable(err)
	}
	if len(failed) == 0 {
		return ok(fmt.Sprintf("%d queued", queued))
	}
	// An index item has no consumer; what failed is the owner of its text.
	owner := failed[0].Owner
	return warning(fmt.Sprintf("%d queued, %d failed; newest failure, %s: %s",
		queued, len(failed), domain.FormatID(owner.Kind, owner.ID), failed[0].LastError), d.indexFix)
}

// events counts those after the webhook consumer's mark. That consumer is
// always registered, while one that was turned off keeps an old mark.
func (d delivery) events(ctx context.Context) Finding {
	ctx, cancel := context.WithTimeout(ctx, networkTimeout)
	defer cancel()
	mark, found, err := d.st.ConsumerMark(ctx, d.projectID, webhook.NotifierName)
	if err != nil {
		return unreadable(err)
	}
	waiting := 0
	// A consumer without a mark starts after the events there are.
	if found {
		events, err := d.st.ListEvents(ctx, d.projectID, event.Filter{AfterID: mark, Limit: listLimit})
		if err != nil {
			return unreadable(err)
		}
		waiting = len(events)
	}
	count := strconv.Itoa(waiting)
	if waiting == listLimit {
		count += " or more"
	}
	message := count + " event(s) not dispatched yet"
	if waiting > 0 && !d.automatic {
		return warning(message, d.waitFix)
	}
	return ok(message)
}
