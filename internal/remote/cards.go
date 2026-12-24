package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/bengearig/ralph/internal/cards"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// runCardJob queues a card job, waits for the server to end it and reads its
// report into out. The job goes on if the wait is given up. A failed job is an
// error only when its report names no failed item.
func (c *Client) runCardJob(ctx context.Context, path string, body any, stop <-chan struct{}, out interface{ failed() int }) error {
	queued := time.Now()
	job, err := post[service.CardJobView](ctx, c, path, body)
	if err != nil {
		return err
	}
	id := strconv.FormatInt(job.ID, 10)
	notice := c.onQueued
	for job.State != string(taskmanager.JobDone) && job.State != string(taskmanager.JobFailed) {
		if notice != nil && job.State == string(taskmanager.JobQueued) && time.Since(queued) >= c.patience {
			notice(job.ID)
			notice = nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for card job %s: %w", id, ctx.Err())
		case <-stop:
			return cards.ErrStopped
		case <-time.After(c.poll):
		}
		if job, err = getOne[service.CardJobView](ctx, c, "/card-jobs/"+id); err != nil {
			return fmt.Errorf("waiting for card job %s: %w", id, err)
		}
	}
	if len(job.Report) > 0 {
		if err := json.Unmarshal(job.Report, out); err != nil {
			return fmt.Errorf("reading the report of card job %s: %w", id, err)
		}
	}
	// Failed items are in the report, for the caller to judge as its own.
	if job.State == string(taskmanager.JobFailed) && out.failed() == 0 {
		return errors.New(c.redact(fmt.Sprintf("card job %s failed: %s", id, job.Error)))
	}
	return nil
}

type syncReport struct{ cards.SyncReport }

func (r *syncReport) failed() int { return r.Failed }

type reconcileReport struct{ cards.ReconcileReport }

func (r *reconcileReport) failed() int { return r.Failed }

const (
	cardSyncPath      = "/card-jobs/sync"
	cardReconcilePath = "/card-jobs/reconcile"
)

type cardSyncBody struct {
	InitiativeID    int64 `json:"initiative_id,omitempty"`
	IncludeArchived bool  `json:"include_archived,omitempty"`
	IncludeInSync   bool  `json:"include_in_sync,omitempty"`
}

func syncBody(o cards.SyncOptions) cardSyncBody {
	return cardSyncBody{o.InitiativeID, o.IncludeArchived, o.IncludeInSync}
}

type cardReconcileBody struct {
	CreatedAfter string `json:"created_after,omitempty"`
	Apply        bool   `json:"apply,omitempty"`
}

func reconcileBody(o cards.ReconcileOptions) cardReconcileBody {
	var after string
	if !o.CreatedAfter.IsZero() {
		after = o.CreatedAfter.Format(time.DateOnly)
	}
	return cardReconcileBody{after, o.Apply}
}

// QueueCardSync queues a sync on the server and returns the job's ID without
// waiting for it.
func (c *Client) QueueCardSync(ctx context.Context, o cards.SyncOptions) (int64, error) {
	job, err := post[service.CardJobView](ctx, c, cardSyncPath, syncBody(o))
	return job.ID, err
}

// QueueCardReconcile is QueueCardSync for a reconcile.
func (c *Client) QueueCardReconcile(ctx context.Context, o cards.ReconcileOptions) (int64, error) {
	job, err := post[service.CardJobView](ctx, c, cardReconcilePath, reconcileBody(o))
	return job.ID, err
}

// SyncCards has the server sync the cards. Progress is called with the report's
// items once the job has ended.
func (c *Client) SyncCards(ctx context.Context, o cards.SyncOptions) (cards.SyncReport, error) {
	var out syncReport
	err := c.runCardJob(ctx, cardSyncPath, syncBody(o), o.Stop, &out)
	if o.Progress != nil {
		for _, it := range out.Items {
			o.Progress(it)
		}
	}
	// A run that was stopped still reports a list.
	if errors.Is(err, cards.ErrStopped) && out.Items == nil {
		out.Items = []cards.SyncItem{}
	}
	return out.SyncReport, err
}

// ReconcileCards has the server reconcile the cards. OnItem is called with the
// report's items once the job has ended.
func (c *Client) ReconcileCards(ctx context.Context, o cards.ReconcileOptions) (cards.ReconcileReport, error) {
	var out reconcileReport
	err := c.runCardJob(ctx, cardReconcilePath, reconcileBody(o), o.Stop, &out)
	if o.OnItem != nil {
		for _, it := range out.Items {
			o.OnItem(it)
		}
	}
	if errors.Is(err, cards.ErrStopped) && out.Items == nil {
		out.Items = []cards.ReconcileItem{}
	}
	return out.ReconcileReport, err
}

// ListCardRecords returns the card records of a kind, or all for "".
func (c *Client) ListCardRecords(ctx context.Context, kind domain.Kind) ([]service.CardRecordView, error) {
	q := url.Values{}
	if kind != "" {
		q.Set("kind", string(kind))
	}
	return listAll[service.CardRecordView](ctx, c, "/cards", q)
}

// cardPath is the path of a route of an initiative, milestone or task.
func cardPath(kind domain.Kind, id int64, route string) (string, error) {
	switch kind {
	case domain.KindInitiative, domain.KindMilestone, domain.KindTask:
		return itemPath(kind, id) + route, nil
	}
	return "", newError(fmt.Sprintf("invalid input: a %s has no card", kind), domain.ErrInvalid)
}

// CardKey returns the key of a resource's card, "" without one and for a kind
// that has no card.
func (c *Client) CardKey(ctx context.Context, kind domain.Kind, id int64) (string, error) {
	path, err := cardPath(kind, id, "/card-key")
	if err != nil {
		return "", nil
	}
	out, err := getOne[struct {
		Key string `json:"key"`
	}](ctx, c, path)
	return out.Key, err
}

// CardRequest returns what a resource's card is built from.
func (c *Client) CardRequest(ctx context.Context, kind domain.Kind, id int64) (service.CardSource, error) {
	path, err := cardPath(kind, id, "/card-request")
	if err != nil {
		return service.CardSource{}, err
	}
	v, err := getOne[struct {
		Kind        domain.Kind `json:"kind"`
		ID          string      `json:"id"`
		Title       string      `json:"title"`
		Description string      `json:"description"`
		ParentKey   string      `json:"parent_key"`
		Status      string      `json:"status"`
		StoreID     string      `json:"store_id"`
		Sprint      string      `json:"sprint"`
		Parent      *struct {
			Kind domain.Kind `json:"kind"`
			ID   string      `json:"id"`
		} `json:"parent"`
	}](ctx, c, path)
	if err != nil {
		return service.CardSource{}, err
	}
	src := service.CardSource{Request: taskmanager.CardRequest{
		Kind: v.Kind, ID: v.ID, Title: v.Title, Description: v.Description,
		ParentKey: v.ParentKey, Status: v.Status, StoreID: v.StoreID, Sprint: v.Sprint,
	}}
	if p := v.Parent; p != nil {
		parent, err := optionalID(p.Kind, p.ID)
		if err != nil {
			return service.CardSource{}, err
		}
		src.Parent = &service.CardParent{Kind: p.Kind, ID: parent}
	}
	return src, nil
}

// StoreID returns the server's store identifier. With create it is not served.
func (c *Client) StoreID(ctx context.Context, create bool) (id, source string, err error) {
	if create {
		return "", "", notServed("StoreID with create", "the server makes the identifier when it needs one")
	}
	out, err := getOne[struct {
		StoreID string `json:"store_id"`
		Source  string `json:"source"`
	}](ctx, c, "/store-id")
	return out.StoreID, out.Source, err
}

// InAnotherProject is not served.
func (c *Client) InAnotherProject(context.Context, domain.Kind, int64) (bool, error) {
	return false, notServed("InAnotherProject", "it would tell what other projects hold")
}
