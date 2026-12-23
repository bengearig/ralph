package storetest

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

var eventTime = time.Date(2030, 6, 7, 8, 9, 10, 123456789, time.UTC)

func eventValue(projectID int64) event.Event {
	return event.Event{
		ProjectID:  projectID,
		Type:       event.TaskCreated,
		Version:    event.Version(event.TaskCreated),
		Kind:       domain.KindTask,
		ResourceID: 42,
		Payload:    json.RawMessage(`{"resource":{"id":42}}`),
		CreatedAt:  eventTime,
	}
}

func newEvent(t *testing.T, st store.Store, projectID int64) event.Event {
	t.Helper()
	e := eventValue(projectID)
	noErr(t, "AppendEvent", st.AppendEvent(t.Context(), &e))
	return e
}

func newEvents(t *testing.T, st store.Store, projectID int64, n int) []event.Event {
	t.Helper()
	out := make([]event.Event, n)
	for i := range out {
		out[i] = newEvent(t, st, projectID)
	}
	return out
}

func eventIDs(items []event.Event) []int64 {
	return idsOf(items, func(e event.Event) int64 { return e.ID })
}

func deliveryEventIDs(items []event.Delivery) []int64 {
	return idsOf(items, func(d event.Delivery) int64 { return d.EventID })
}

func deliver(t *testing.T, st store.Store, eventID int64, consumer string, next time.Time) {
	t.Helper()
	noErr(t, "CreateDeliveries", st.CreateDeliveries(t.Context(), []event.Delivery{{EventID: eventID, Consumer: consumer, NextAttemptAt: next}}))
}

func claim(t *testing.T, st store.Store, o event.ClaimOptions) []event.Delivery {
	t.Helper()
	got, err := st.ClaimDeliveries(t.Context(), o)
	noErr(t, "ClaimDeliveries", err)
	if got == nil {
		t.Fatal("ClaimDeliveries returned a nil slice")
	}
	return got
}

func claimOptions(projectID int64, consumers ...string) event.ClaimOptions {
	return event.ClaimOptions{ProjectID: projectID, Consumers: consumers, Now: eventTime.Add(time.Hour), Lease: time.Minute}
}

var eventCases = []Case{
	{
		Name:   "release-delivery-undoes-the-claim-and-its-attempt",
		Covers: []string{"ReleaseDelivery", "CreateDeliveries", "ClaimDeliveries", "CompleteDelivery", "AppendEvent"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			e := newEvent(t, st, p.ID)
			noErr(t, "CreateDeliveries", st.CreateDeliveries(t.Context(), []event.Delivery{
				{EventID: e.ID, Consumer: "a", NextAttemptAt: eventTime},
			}))
			o := claimOptions(p.ID, "a")
			first := claim(t, st, o)
			if len(first) != 1 {
				t.Fatalf("claimed %d deliveries, want 1", len(first))
			}
			noErr(t, "ReleaseDelivery", st.ReleaseDelivery(t.Context(), first[0].ID))
			// A second release takes no attempt below none.
			noErr(t, "ReleaseDelivery again", st.ReleaseDelivery(t.Context(), first[0].ID))
			again := claim(t, st, o)
			if len(again) != 1 || again[0].Attempts != 1 {
				t.Fatalf("claimed again = %+v, want the delivery with 1 attempt", again)
			}

			noErr(t, "CompleteDelivery", st.CompleteDelivery(t.Context(), first[0].ID, eventTime))
			wantErr(t, "ReleaseDelivery of a delivered one", st.ReleaseDelivery(t.Context(), first[0].ID), store.ErrNotFound)
			wantErr(t, "ReleaseDelivery of an unknown ID", st.ReleaseDelivery(t.Context(), 999999), store.ErrNotFound)
		},
	},
	{
		Name:   "update-delivery-due-moves-only-the-undelivered-delivery-of-the-consumer",
		Covers: []string{"UpdateDeliveryDue", "CreateDeliveries", "ClaimDeliveries", "FailDelivery", "CompleteDelivery", "ListDeliveries", "AppendEvent"},
		Run: func(t *testing.T, st store.Store) {
			p, other := newProject(t, st), newProject(t, st)
			e, done := newEvent(t, st, p.ID), newEvent(t, st, p.ID)
			now := time.Date(2030, 1, 2, 3, 4, 5, 600, time.UTC)
			noErr(t, "CreateDeliveries", st.CreateDeliveries(t.Context(), []event.Delivery{
				{EventID: e.ID, Consumer: "a", NextAttemptAt: now},
				{EventID: e.ID, Consumer: "b", NextAttemptAt: now},
				{EventID: done.ID, Consumer: "a", NextAttemptAt: now},
			}))
			claim := event.ClaimOptions{ProjectID: p.ID, Consumers: []string{"a", "b"}, Now: now, Lease: time.Minute}
			claimed, err := st.ClaimDeliveries(t.Context(), claim)
			noErr(t, "ClaimDeliveries", err)
			if len(claimed) != 3 {
				t.Fatalf("claimed %d deliveries, want 3", len(claimed))
			}
			for _, d := range claimed {
				if d.EventID == done.ID {
					noErr(t, "CompleteDelivery", st.CompleteDelivery(t.Context(), d.ID, now))
				} else {
					noErr(t, "FailDelivery", st.FailDelivery(t.Context(), d.ID, "boom", now.Add(time.Hour)))
				}
			}

			wantErr(t, "UpdateDeliveryDue of another project",
				st.UpdateDeliveryDue(t.Context(), other.ID, e.ID, "a", now), store.ErrNotFound)
			wantErr(t, "UpdateDeliveryDue of an unknown event",
				st.UpdateDeliveryDue(t.Context(), p.ID, 999999, "a", now), store.ErrNotFound)
			wantErr(t, "UpdateDeliveryDue of an unknown consumer",
				st.UpdateDeliveryDue(t.Context(), p.ID, e.ID, "c", now), store.ErrNotFound)
			wantErr(t, "UpdateDeliveryDue of a delivered one",
				st.UpdateDeliveryDue(t.Context(), p.ID, done.ID, "a", now), store.ErrNotFound)
			due, err := st.ClaimDeliveries(t.Context(), claim)
			noErr(t, "ClaimDeliveries before", err)
			if len(due) != 0 {
				t.Fatalf("%d deliveries due after refusals, want 0", len(due))
			}

			noErr(t, "UpdateDeliveryDue", st.UpdateDeliveryDue(t.Context(), p.ID, e.ID, "a", now))
			due, err = st.ClaimDeliveries(t.Context(), claim)
			noErr(t, "ClaimDeliveries after", err)
			if len(due) != 1 || due[0].EventID != e.ID || due[0].Consumer != "a" ||
				due[0].Attempts != 2 || due[0].LastError != "boom" {
				t.Fatalf("due = %+v, want only a's delivery of event %d with its history", due, e.ID)
			}
		},
	},
	{
		Name:   "append-assigns-ids-in-order-and-stores-the-fields",
		Covers: []string{"AppendEvent", "ListEvents"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			first := newEvent(t, st, p.ID)
			second := eventValue(p.ID)
			second.Type, second.Kind, second.ResourceID = event.MilestoneUpdated, domain.KindMilestone, 7
			second.CreatedAt = time.Time{}
			noErr(t, "AppendEvent", st.AppendEvent(t.Context(), &second))
			if first.ID <= 0 || second.ID <= first.ID {
				t.Fatalf("IDs = %d, %d, want ascending positive IDs", first.ID, second.ID)
			}
			if second.CreatedAt.IsZero() || second.CreatedAt.Location() != time.UTC {
				t.Fatalf("CreatedAt = %v, want a UTC time from the store clock", second.CreatedAt)
			}
			got, err := st.ListEvents(t.Context(), p.ID, event.Filter{})
			noErr(t, "ListEvents", err)
			if len(got) != 2 {
				t.Fatalf("%d events, want 2", len(got))
			}
			sameValue(t, "first event", got[0], first)
			sameValue(t, "second event", got[1], second)
		},
	},
	{
		Name:   "append-refuses-an-unknown-type",
		Covers: []string{"AppendEvent", "MaxEventID"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			e := eventValue(p.ID)
			e.Type = "task.exploded"
			wantErr(t, "AppendEvent", st.AppendEvent(t.Context(), &e), domain.ErrInvalid)
			max, err := st.MaxEventID(t.Context(), p.ID)
			noErr(t, "MaxEventID", err)
			if max != 0 {
				t.Fatalf("MaxEventID = %d after a refused append, want 0", max)
			}
		},
	},
	{
		Name:   "append-refuses-a-payload-that-is-not-json",
		Covers: []string{"AppendEvent"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			for _, payload := range []string{"", "not json", `{"a":`} {
				e := eventValue(p.ID)
				e.Payload = json.RawMessage(payload)
				wantErr(t, "AppendEvent("+payload+")", st.AppendEvent(t.Context(), &e), domain.ErrInvalid)
			}
		},
	},
	{
		Name:   "append-to-a-missing-project-is-not-found",
		Covers: []string{"AppendEvent"},
		Run: func(t *testing.T, st store.Store) {
			e := eventValue(999999)
			wantErr(t, "AppendEvent", st.AppendEvent(t.Context(), &e), store.ErrNotFound)
		},
	},
	{
		Name:   "list-returns-later-events-in-order-up-to-the-limit",
		Covers: []string{"AppendEvent", "ListEvents"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			events := newEvents(t, st, p.ID, 4)
			ids := eventIDs(events)
			got, err := st.ListEvents(t.Context(), p.ID, event.Filter{AfterID: ids[0]})
			noErr(t, "ListEvents after the first", err)
			wantIDs(t, "events after the first", eventIDs(got), ids[1:])
			got, err = st.ListEvents(t.Context(), p.ID, event.Filter{AfterID: ids[0], Limit: 2})
			noErr(t, "ListEvents with a limit", err)
			wantIDs(t, "events with a limit", eventIDs(got), ids[1:3])
			got, err = st.ListEvents(t.Context(), p.ID, event.Filter{AfterID: ids[3]})
			noErr(t, "ListEvents after the last", err)
			if got == nil || len(got) != 0 {
				t.Fatalf("events after the last = %v, want an empty, non-nil slice", got)
			}
			_, err = st.ListEvents(t.Context(), p.ID, event.Filter{Limit: -1})
			wantErr(t, "ListEvents with a negative limit", err, domain.ErrInvalid)
		},
	},
	{
		Name:   "list-returns-only-the-projects-own-events",
		Covers: []string{"AppendEvent", "ListEvents"},
		Run: func(t *testing.T, st store.Store) {
			mine, other := newProject(t, st), newProject(t, st)
			a := newEvent(t, st, mine.ID)
			newEvent(t, st, other.ID)
			b := newEvent(t, st, mine.ID)
			got, err := st.ListEvents(t.Context(), mine.ID, event.Filter{})
			noErr(t, "ListEvents", err)
			wantIDs(t, "own events", eventIDs(got), []int64{a.ID, b.ID})
		},
	},
	{
		Name:   "list-filters-by-type-kind-and-resource",
		Covers: []string{"AppendEvent", "ListEvents"},
		Run: func(t *testing.T, st store.Store) {
			p, other := newProject(t, st), newProject(t, st)
			add := func(projectID int64, typ event.Type, resourceID int64) int64 {
				t.Helper()
				e := eventValue(projectID)
				e.Type, e.Kind, e.ResourceID = typ, typ.Kind(), resourceID
				noErr(t, "AppendEvent", st.AppendEvent(t.Context(), &e))
				return e.ID
			}
			created := add(p.ID, event.TaskCreated, 1)
			milestone := add(p.ID, event.MilestoneCreated, 1)
			updated := add(p.ID, event.TaskUpdated, 2)
			add(other.ID, event.TaskCreated, 1)
			moved := add(p.ID, event.TaskStatusChanged, 1)
			list := func(label string, f event.Filter, want ...int64) {
				t.Helper()
				got, err := st.ListEvents(t.Context(), p.ID, f)
				noErr(t, "ListEvents "+label, err)
				if got == nil {
					t.Fatalf("ListEvents %s returned a nil slice", label)
				}
				wantIDs(t, label, eventIDs(got), want)
			}
			list("one type", event.Filter{Types: []event.Type{event.TaskCreated}}, created)
			list("several types", event.Filter{Types: []event.Type{event.TaskStatusChanged, event.TaskCreated}}, created, moved)
			list("a kind", event.Filter{Kind: domain.KindTask}, created, updated, moved)
			list("a resource", event.Filter{Kind: domain.KindTask, ResourceID: 1}, created, moved)
			list("a resource ID of any kind", event.Filter{ResourceID: 1}, created, milestone, moved)
			list("every filter", event.Filter{
				AfterID: created, Types: []event.Type{event.TaskCreated, event.TaskStatusChanged},
				Kind: domain.KindTask, ResourceID: 1, Limit: 1,
			}, moved)
			list("a limit counts matches", event.Filter{Kind: domain.KindTask, Limit: 2}, created, updated)
			list("a type of another kind", event.Filter{Types: []event.Type{event.TaskCreated}, Kind: domain.KindMilestone})
			list("no such resource", event.Filter{Kind: domain.KindTask, ResourceID: 9})
		},
	},
	{
		Name:   "get-returns-the-projects-own-event",
		Covers: []string{"AppendEvent", "GetEvent"},
		Run: func(t *testing.T, st store.Store) {
			mine, other := newProject(t, st), newProject(t, st)
			e := newEvent(t, st, mine.ID)
			got, err := st.GetEvent(t.Context(), mine.ID, e.ID)
			noErr(t, "GetEvent", err)
			sameValue(t, "event", got, e)
			_, err = st.GetEvent(t.Context(), other.ID, e.ID)
			wantErr(t, "GetEvent of another project", err, store.ErrNotFound)
			_, err = st.GetEvent(t.Context(), mine.ID, e.ID+100)
			wantErr(t, "GetEvent of an unknown ID", err, store.ErrNotFound)
		},
	},
	{
		Name:   "list-deliveries-shows-failed-ones-newest-first-up-to-the-limit",
		Covers: []string{"ListDeliveries", "CreateDeliveries", "ClaimDeliveries", "FailDelivery", "CompleteDelivery"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			events := newEvents(t, st, p.ID, 4)
			for _, e := range events {
				deliver(t, st, e.ID, "hook", eventTime)
			}
			claimed := claim(t, st, claimOptions(p.ID, "hook"))
			if len(claimed) != 4 {
				t.Fatalf("claimed %d deliveries, want 4", len(claimed))
			}
			next := eventTime.Add(2 * time.Hour)
			noErr(t, "FailDelivery", st.FailDelivery(t.Context(), claimed[0].ID, "boom", next))
			noErr(t, "FailDelivery", st.FailDelivery(t.Context(), claimed[2].ID, "bang", next))
			noErr(t, "CompleteDelivery", st.CompleteDelivery(t.Context(), claimed[3].ID, eventTime))
			ids := eventIDs(events)

			all, err := st.ListDeliveries(t.Context(), p.ID, event.DeliveryFilter{})
			noErr(t, "ListDeliveries", err)
			wantIDs(t, "undelivered", deliveryEventIDs(all), []int64{ids[2], ids[1], ids[0]})
			failed, err := st.ListDeliveries(t.Context(), p.ID, event.DeliveryFilter{OnlyFailed: true})
			noErr(t, "ListDeliveries failed", err)
			wantIDs(t, "failed", deliveryEventIDs(failed), []int64{ids[2], ids[0]})
			if g := failed[0]; g.Attempts != 1 || g.LastError != "bang" || !g.NextAttemptAt.Equal(next) || g.Event.ID != ids[2] || g.Event.Type != event.TaskCreated {
				t.Fatalf("failed[0] = %+v, want attempt 1, error bang, next %v and its event", g, next)
			}
			limited, err := st.ListDeliveries(t.Context(), p.ID, event.DeliveryFilter{OnlyFailed: true, Limit: 1})
			noErr(t, "ListDeliveries limited", err)
			wantIDs(t, "limited", deliveryEventIDs(limited), []int64{ids[2]})
			_, err = st.ListDeliveries(t.Context(), p.ID, event.DeliveryFilter{Limit: -1})
			wantErr(t, "ListDeliveries with a negative limit", err, domain.ErrInvalid)
		},
	},
	{
		Name:   "list-deliveries-is-empty-and-non-nil-for-none-and-ignores-other-projects",
		Covers: []string{"ListDeliveries", "CreateDeliveries"},
		Run: func(t *testing.T, st store.Store) {
			mine, other := newProject(t, st), newProject(t, st)
			deliver(t, st, newEvent(t, st, other.ID).ID, "hook", eventTime)
			got, err := st.ListDeliveries(t.Context(), mine.ID, event.DeliveryFilter{})
			noErr(t, "ListDeliveries", err)
			if got == nil || len(got) != 0 {
				t.Fatalf("deliveries = %v, want an empty, non-nil slice", got)
			}
		},
	},
	{
		Name:   "count-deliveries-separates-queued-from-failed-per-project",
		Covers: []string{"CountDeliveries", "CreateDeliveries", "ClaimDeliveries", "FailDelivery", "CompleteDelivery"},
		Run: func(t *testing.T, st store.Store) {
			mine, other := newProject(t, st), newProject(t, st)
			count := func(label string, id int64, want event.DeliveryCounts) {
				t.Helper()
				got, err := st.CountDeliveries(t.Context(), id)
				noErr(t, "CountDeliveries", err)
				if got != want {
					t.Fatalf("%s = %+v, want %+v", label, got, want)
				}
			}
			count("no deliveries", mine.ID, event.DeliveryCounts{})
			events := newEvents(t, st, mine.ID, 3)
			for _, e := range events {
				deliver(t, st, e.ID, "hook", eventTime)
			}
			deliver(t, st, newEvent(t, st, other.ID).ID, "hook", eventTime)
			claimed := claim(t, st, claimOptions(mine.ID, "hook"))
			noErr(t, "FailDelivery", st.FailDelivery(t.Context(), claimed[0].ID, "boom", eventTime.Add(2*time.Hour)))
			noErr(t, "CompleteDelivery", st.CompleteDelivery(t.Context(), claimed[1].ID, eventTime))
			count("mine", mine.ID, event.DeliveryCounts{Queued: 2, Failed: 1})
			count("other", other.ID, event.DeliveryCounts{Queued: 1})
		},
	},
	{
		Name:   "max-event-id-is-zero-for-none-and-the-highest-otherwise",
		Covers: []string{"MaxEventID", "AppendEvent"},
		Run: func(t *testing.T, st store.Store) {
			p, other := newProject(t, st), newProject(t, st)
			max, err := st.MaxEventID(t.Context(), p.ID)
			noErr(t, "MaxEventID", err)
			if max != 0 {
				t.Fatalf("MaxEventID = %d, want 0", max)
			}
			events := newEvents(t, st, p.ID, 2)
			newEvent(t, st, other.ID)
			max, err = st.MaxEventID(t.Context(), p.ID)
			noErr(t, "MaxEventID", err)
			if max != events[1].ID {
				t.Fatalf("MaxEventID = %d, want %d", max, events[1].ID)
			}
		},
	},
	{
		Name:   "consumer-mark-is-not-found-until-set-then-updated",
		Covers: []string{"ConsumerMark", "SetConsumerMark"},
		Run: func(t *testing.T, st store.Store) {
			p, other := newProject(t, st), newProject(t, st)
			id, found, err := st.ConsumerMark(t.Context(), p.ID, "webhooks")
			noErr(t, "ConsumerMark", err)
			if found || id != 0 {
				t.Fatalf("ConsumerMark = %d, %v before a set, want 0, false", id, found)
			}
			noErr(t, "SetConsumerMark", st.SetConsumerMark(t.Context(), p.ID, "webhooks", 5))
			id, found, err = st.ConsumerMark(t.Context(), p.ID, "webhooks")
			noErr(t, "ConsumerMark", err)
			if !found || id != 5 {
				t.Fatalf("ConsumerMark = %d, %v, want 5, true", id, found)
			}
			noErr(t, "SetConsumerMark again", st.SetConsumerMark(t.Context(), p.ID, "webhooks", 9))
			id, _, err = st.ConsumerMark(t.Context(), p.ID, "webhooks")
			noErr(t, "ConsumerMark", err)
			if id != 9 {
				t.Fatalf("ConsumerMark = %d after an update, want 9", id)
			}
			for _, c := range []struct {
				project int64
				name    string
			}{{p.ID, "issues"}, {other.ID, "webhooks"}} {
				if _, found, err := st.ConsumerMark(t.Context(), c.project, c.name); err != nil || found {
					t.Fatalf("ConsumerMark(%d, %q) found = %v, err %v, want not found", c.project, c.name, found, err)
				}
			}
			wantErr(t, "SetConsumerMark of a missing project", st.SetConsumerMark(t.Context(), 999999, "webhooks", 1), store.ErrNotFound)
		},
	},
	{
		Name:   "create-deliveries-is-idempotent-for-a-pair",
		Covers: []string{"CreateDeliveries", "ClaimDeliveries", "AppendEvent"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			e := newEvent(t, st, p.ID)
			later := e.CreatedAt.Add(time.Hour)
			deliver(t, st, e.ID, "webhooks", time.Time{})
			deliver(t, st, e.ID, "webhooks", later)
			deliver(t, st, e.ID, "issues", later)
			got := claim(t, st, claimOptions(p.ID, "webhooks", "issues"))
			if len(got) != 2 {
				t.Fatalf("%d deliveries, want one per pair", len(got))
			}
			byConsumer := map[string]event.Delivery{}
			for _, d := range got {
				byConsumer[d.Consumer] = d
			}
			sameTime(t, "default next attempt", byConsumer["webhooks"].NextAttemptAt, e.CreatedAt)
			sameTime(t, "given next attempt", byConsumer["issues"].NextAttemptAt, later)
		},
	},
	{
		Name:   "create-deliveries-refuses-a-missing-event-and-an-empty-consumer",
		Covers: []string{"CreateDeliveries"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			e := newEvent(t, st, p.ID)
			wantErr(t, "CreateDeliveries of a missing event", st.CreateDeliveries(t.Context(), []event.Delivery{{EventID: e.ID + 100, Consumer: "webhooks"}}), store.ErrNotFound)
			wantErr(t, "CreateDeliveries of an empty consumer", st.CreateDeliveries(t.Context(), []event.Delivery{{EventID: e.ID}}), domain.ErrInvalid)
		},
	},
	{
		Name:   "claim-returns-due-rows-with-their-events-oldest-first",
		Covers: []string{"ClaimDeliveries", "CreateDeliveries", "AppendEvent"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			events := newEvents(t, st, p.ID, 3)
			for _, e := range []event.Event{events[2], events[0], events[1]} {
				deliver(t, st, e.ID, "webhooks", time.Time{})
			}
			got := claim(t, st, claimOptions(p.ID, "webhooks"))
			wantIDs(t, "claimed events", deliveryEventIDs(got), eventIDs(events))
			for i, d := range got {
				sameValue(t, "delivered event", d.Event, events[i])
				if d.ID <= 0 || d.EventID != events[i].ID || d.Consumer != "webhooks" {
					t.Fatalf("delivery = %+v, want event %d for webhooks", d, events[i].ID)
				}
			}
		},
	},
	{
		Name:   "claim-skips-future-claimed-delivered-and-other-consumers",
		Covers: []string{"ClaimDeliveries", "CompleteDelivery", "CreateDeliveries", "AppendEvent"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			events := newEvents(t, st, p.ID, 5)
			o := claimOptions(p.ID, "webhooks")
			deliver(t, st, events[0].ID, "webhooks", o.Now.Add(time.Second))
			deliver(t, st, events[1].ID, "webhooks", o.Now)
			deliver(t, st, events[2].ID, "issues", time.Time{})
			deliver(t, st, events[3].ID, "webhooks", time.Time{})
			deliver(t, st, events[4].ID, "webhooks", time.Time{})

			done := claim(t, st, event.ClaimOptions{ProjectID: p.ID, Consumers: []string{"webhooks"}, Now: o.Now, Lease: time.Minute, Limit: 1})
			wantIDs(t, "first claim", deliveryEventIDs(done), []int64{events[1].ID})
			noErr(t, "CompleteDelivery", st.CompleteDelivery(t.Context(), done[0].ID, o.Now))

			got := claim(t, st, event.ClaimOptions{ProjectID: p.ID, Consumers: []string{"webhooks"}, Now: o.Now, Lease: time.Minute, Limit: 1})
			wantIDs(t, "second claim", deliveryEventIDs(got), []int64{events[3].ID})
			got = claim(t, st, o)
			wantIDs(t, "claim past the held one", deliveryEventIDs(got), []int64{events[4].ID})
			if got = claim(t, st, o); len(got) != 0 {
				t.Fatalf("%d deliveries left, want none: the rest are future, claimed, delivered or another consumer's", len(got))
			}
			o.IgnoreWait = true
			got = claim(t, st, o)
			wantIDs(t, "claim ignoring the wait", deliveryEventIDs(got), []int64{events[0].ID})
		},
	},
	{
		Name:   "claim-is-scoped-to-the-project",
		Covers: []string{"ClaimDeliveries", "CreateDeliveries", "AppendEvent"},
		Run: func(t *testing.T, st store.Store) {
			mine, other := newProject(t, st), newProject(t, st)
			deliver(t, st, newEvent(t, st, other.ID).ID, "webhooks", time.Time{})
			mineEvent := newEvent(t, st, mine.ID)
			deliver(t, st, mineEvent.ID, "webhooks", time.Time{})
			got := claim(t, st, claimOptions(mine.ID, "webhooks"))
			wantIDs(t, "claimed events", deliveryEventIDs(got), []int64{mineEvent.ID})
			if got = claim(t, st, claimOptions(mine.ID)); len(got) != 0 {
				t.Fatalf("%d deliveries for no consumers, want none", len(got))
			}
		},
	},
	{
		Name:   "claim-honours-the-limit",
		Covers: []string{"ClaimDeliveries", "CreateDeliveries", "AppendEvent"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			events := newEvents(t, st, p.ID, 3)
			for _, e := range events {
				deliver(t, st, e.ID, "webhooks", time.Time{})
			}
			o := claimOptions(p.ID, "webhooks")
			o.Limit = 2
			wantIDs(t, "limited claim", deliveryEventIDs(claim(t, st, o)), eventIDs(events[:2]))
			wantIDs(t, "remaining claim", deliveryEventIDs(claim(t, st, o)), eventIDs(events[2:]))
			o.Limit = -1
			_, err := st.ClaimDeliveries(t.Context(), o)
			wantErr(t, "ClaimDeliveries with a negative limit", err, domain.ErrInvalid)
		},
	},
	{
		Name:   "claim-leaves-the-deliveries-up-to-the-cursor",
		Covers: []string{"ClaimDeliveries", "CreateDeliveries", "AppendEvent", "FailDelivery", "ListDeliveries"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			events := newEvents(t, st, p.ID, 3)
			// Delivery IDs run against event order, so neither ID alone gives the position.
			for _, i := range []int{2, 1, 0} {
				deliver(t, st, events[i].ID, "webhooks", time.Time{})
				deliver(t, st, events[i].ID, "issues", time.Time{})
			}
			o := claimOptions(p.ID, "webhooks", "issues")
			all := claim(t, st, o)
			if len(all) != 6 {
				t.Fatalf("%d deliveries from the start, want 6", len(all))
			}
			for _, d := range all {
				noErr(t, "FailDelivery", st.FailDelivery(t.Context(), d.ID, "boom", o.Now))
			}
			ids := func(ds []event.Delivery) []int64 {
				return idsOf(ds, func(d event.Delivery) int64 { return d.ID })
			}

			// all[2] and all[3] are the deliveries of one event.
			o.AfterEventID, o.AfterID, o.Limit = all[2].EventID, all[2].ID, 2
			wantIDs(t, "limited claim after the cursor", ids(claim(t, st, o)), ids(all[3:5]))
			o.Limit = 0
			wantIDs(t, "rest after the cursor", ids(claim(t, st, o)), ids(all[5:]))
			o.AfterEventID, o.AfterID = all[5].EventID, all[5].ID
			o.Now = o.Now.Add(2 * o.Lease)
			if got := claim(t, st, o); len(got) != 0 {
				t.Fatalf("claim after the last delivery = %+v, want none", got)
			}

			listed, err := st.ListDeliveries(t.Context(), p.ID, event.DeliveryFilter{})
			noErr(t, "ListDeliveries", err)
			untouched := map[int64]bool{all[0].ID: true, all[1].ID: true, all[2].ID: true}
			for _, d := range listed {
				if untouched[d.ID] && (d.Attempts != 1 || !d.ClaimedUntil.IsZero()) {
					t.Fatalf("delivery at or before the cursor = %+v, want 1 attempt and no claim", d)
				}
			}
		},
	},
	{
		Name:   "claim-bumps-attempts-and-holds-until-the-lease-expires",
		Covers: []string{"ClaimDeliveries", "CreateDeliveries", "AppendEvent"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			e := newEvent(t, st, p.ID)
			deliver(t, st, e.ID, "webhooks", time.Time{})
			o := claimOptions(p.ID, "webhooks")
			first := claim(t, st, o)
			if len(first) != 1 || first[0].Attempts != 1 {
				t.Fatalf("first claim = %+v, want one delivery on attempt 1", first)
			}
			sameTime(t, "claimed until", first[0].ClaimedUntil, o.Now.Add(o.Lease))
			if got := claim(t, st, o); len(got) != 0 {
				t.Fatalf("a second claim at the same time returned %d deliveries, want none", len(got))
			}
			o.Now = o.Now.Add(o.Lease - time.Nanosecond)
			if got := claim(t, st, o); len(got) != 0 {
				t.Fatalf("a claim before the lease expired returned %d deliveries, want none", len(got))
			}
			o.Now = first[0].ClaimedUntil
			again := claim(t, st, o)
			if len(again) != 1 || again[0].ID != first[0].ID || again[0].Attempts != 2 {
				t.Fatalf("claim after the lease = %+v, want the same delivery on attempt 2", again)
			}
			sameTime(t, "claimed until again", again[0].ClaimedUntil, o.Now.Add(o.Lease))
		},
	},
	{
		Name:   "complete-removes-the-row-from-later-claims",
		Covers: []string{"CompleteDelivery", "ClaimDeliveries", "CreateDeliveries", "AppendEvent"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			e := newEvent(t, st, p.ID)
			deliver(t, st, e.ID, "webhooks", time.Time{})
			o := claimOptions(p.ID, "webhooks")
			got := claim(t, st, o)
			noErr(t, "CompleteDelivery", st.CompleteDelivery(t.Context(), got[0].ID, o.Now))
			o.Now = o.Now.Add(24 * time.Hour)
			o.IgnoreWait = true
			if got = claim(t, st, o); len(got) != 0 {
				t.Fatalf("%d deliveries after completion, want none", len(got))
			}
		},
	},
	{
		Name:   "fail-keeps-the-message-moves-the-attempt-and-clears-the-claim",
		Covers: []string{"FailDelivery", "ClaimDeliveries", "CreateDeliveries", "AppendEvent"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			e := newEvent(t, st, p.ID)
			deliver(t, st, e.ID, "webhooks", time.Time{})
			o := claimOptions(p.ID, "webhooks")
			got := claim(t, st, o)
			next := o.Now.Add(10 * time.Minute)
			noErr(t, "FailDelivery", st.FailDelivery(t.Context(), got[0].ID, "connection refused", next))
			if got = claim(t, st, o); len(got) != 0 {
				t.Fatalf("%d deliveries before the next attempt, want none", len(got))
			}
			o.Now = next
			got = claim(t, st, o)
			if len(got) != 1 {
				t.Fatalf("%d deliveries at the next attempt, want 1", len(got))
			}
			d := got[0]
			if d.LastError != "connection refused" || d.Attempts != 2 {
				t.Fatalf("delivery = %+v, want the stored message on attempt 2", d)
			}
			sameTime(t, "next attempt", d.NextAttemptAt, next)
		},
	},
	{
		Name:   "complete-and-fail-of-an-unknown-id-are-not-found",
		Covers: []string{"CompleteDelivery", "FailDelivery"},
		Run: func(t *testing.T, st store.Store) {
			wantErr(t, "CompleteDelivery", st.CompleteDelivery(t.Context(), 999999, eventTime), store.ErrNotFound)
			wantErr(t, "FailDelivery", st.FailDelivery(t.Context(), 999999, "x", eventTime), store.ErrNotFound)
		},
	},
}
