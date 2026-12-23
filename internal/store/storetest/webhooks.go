package storetest

import (
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/webhook"
)

var webhookTime = time.Date(2030, 7, 8, 9, 10, 11, 123456789, time.UTC)

func webhookValue(projectID int64) webhook.Subscription {
	return webhook.Subscription{
		ProjectID:  projectID,
		Name:       unique("hook"),
		URL:        "https://example.test/hook",
		SecretEnv:  "RALPH_TEST_SECRET",
		EventTypes: []event.Type{event.TaskCreated, event.MilestoneUpdated},
		Active:     true,
		CreatedAt:  webhookTime,
	}
}

func newWebhook(t *testing.T, st store.Store, projectID int64) webhook.Subscription {
	t.Helper()
	w := webhookValue(projectID)
	noErr(t, "CreateWebhook", st.CreateWebhook(t.Context(), &w))
	return w
}

func saveWebhookDelivery(t *testing.T, st store.Store, eventID, subscriptionID int64, attempts int, delivered time.Time, updated time.Time) webhook.Delivery {
	t.Helper()
	d := webhook.Delivery{EventID: eventID, SubscriptionID: subscriptionID, Attempts: attempts, DeliveredAt: delivered, UpdatedAt: updated}
	noErr(t, "SaveWebhookDelivery", st.SaveWebhookDelivery(t.Context(), &d))
	return d
}

func webhookDeliveryIDs(items []webhook.Delivery) []int64 {
	return idsOf(items, func(d webhook.Delivery) int64 { return d.ID })
}

func webhookNames(items []webhook.Subscription) []string {
	out := make([]string, len(items))
	for i, w := range items {
		out[i] = w.Name
	}
	return out
}

var webhookCases = []Case{
	{
		Name:   "create-assigns-ids-and-stores-every-field",
		Covers: []string{"CreateWebhook", "GetWebhookByName"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			first := newWebhook(t, st, p.ID)
			second := webhookValue(p.ID)
			second.Active, second.EventTypes, second.CreatedAt = false, nil, time.Time{}
			noErr(t, "CreateWebhook", st.CreateWebhook(t.Context(), &second))
			if first.ID <= 0 || second.ID <= first.ID {
				t.Fatalf("IDs = %d, %d, want ascending positive IDs", first.ID, second.ID)
			}
			if second.CreatedAt.IsZero() || second.CreatedAt.Location() != time.UTC {
				t.Fatalf("CreatedAt = %v, want a UTC time from the store clock", second.CreatedAt)
			}
			got, err := st.GetWebhookByName(t.Context(), p.ID, first.Name)
			noErr(t, "GetWebhookByName", err)
			sameValue(t, "first webhook", got, first)
			wantTypes := []event.Type{event.TaskCreated, event.MilestoneUpdated}
			if len(got.EventTypes) != 2 || got.EventTypes[0] != wantTypes[0] || got.EventTypes[1] != wantTypes[1] {
				t.Fatalf("EventTypes = %v, want %v", got.EventTypes, wantTypes)
			}
			got, err = st.GetWebhookByName(t.Context(), p.ID, second.Name)
			noErr(t, "GetWebhookByName", err)
			if got.Active || len(got.EventTypes) != 0 {
				t.Fatalf("second webhook = %+v, want inactive and without event types", got)
			}
			sameTime(t, "second CreatedAt", got.CreatedAt, second.CreatedAt)
		},
	},
	{
		Name:   "create-refuses-invalid-values",
		Covers: []string{"CreateWebhook", "ListWebhooks"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			cases := map[string]func(w *webhook.Subscription){
				"empty name":         func(w *webhook.Subscription) { w.Name = "" },
				"upper-case name":    func(w *webhook.Subscription) { w.Name = "Alerts" },
				"name with space":    func(w *webhook.Subscription) { w.Name = "a b" },
				"empty URL":          func(w *webhook.Subscription) { w.URL = "" },
				"empty secret":       func(w *webhook.Subscription) { w.SecretEnv = "" },
				"unknown event type": func(w *webhook.Subscription) { w.EventTypes = []event.Type{event.TaskCreated, "task.exploded"} },
			}
			for label, mutate := range cases {
				w := webhookValue(p.ID)
				mutate(&w)
				wantErr(t, "CreateWebhook with "+label, st.CreateWebhook(t.Context(), &w), domain.ErrInvalid)
			}
			got, err := st.ListWebhooks(t.Context(), p.ID, false)
			noErr(t, "ListWebhooks", err)
			if len(got) != 0 {
				t.Fatalf("%d webhooks after refused creates, want 0", len(got))
			}
		},
	},
	{
		Name:   "create-refuses-a-duplicate-name-in-the-project-only",
		Covers: []string{"CreateWebhook"},
		Run: func(t *testing.T, st store.Store) {
			a, b := newProject(t, st), newProject(t, st)
			first := newWebhook(t, st, a.ID)
			dup := webhookValue(a.ID)
			dup.Name = first.Name
			wantErr(t, "CreateWebhook duplicate", st.CreateWebhook(t.Context(), &dup), store.ErrConflict)
			other := webhookValue(b.ID)
			other.Name = first.Name
			noErr(t, "CreateWebhook in another project", st.CreateWebhook(t.Context(), &other))
		},
	},
	{
		Name:   "create-in-a-missing-project-is-not-found",
		Covers: []string{"CreateWebhook"},
		Run: func(t *testing.T, st store.Store) {
			w := webhookValue(999999)
			wantErr(t, "CreateWebhook", st.CreateWebhook(t.Context(), &w), store.ErrNotFound)
		},
	},
	{
		Name:   "get-finds-only-the-projects-own",
		Covers: []string{"CreateWebhook", "GetWebhookByName"},
		Run: func(t *testing.T, st store.Store) {
			mine, other := newProject(t, st), newProject(t, st)
			w := newWebhook(t, st, mine.ID)
			_, err := st.GetWebhookByName(t.Context(), other.ID, w.Name)
			wantErr(t, "GetWebhookByName in another project", err, store.ErrNotFound)
			_, err = st.GetWebhookByName(t.Context(), mine.ID, "missing")
			wantErr(t, "GetWebhookByName missing", err, store.ErrNotFound)
		},
	},
	{
		Name:   "list-orders-by-name-and-honours-active-only",
		Covers: []string{"CreateWebhook", "ListWebhooks", "SetWebhookActive"},
		Run: func(t *testing.T, st store.Store) {
			p, other := newProject(t, st), newProject(t, st)
			var ids = map[string]int64{}
			for _, name := range []string{"charlie", "alpha", "bravo"} {
				w := webhookValue(p.ID)
				w.Name = name
				noErr(t, "CreateWebhook", st.CreateWebhook(t.Context(), &w))
				ids[name] = w.ID
			}
			newWebhook(t, st, other.ID)
			noErr(t, "SetWebhookActive", st.SetWebhookActive(t.Context(), ids["bravo"], false))
			all, err := st.ListWebhooks(t.Context(), p.ID, false)
			noErr(t, "ListWebhooks", err)
			if got := webhookNames(all); len(got) != 3 || got[0] != "alpha" || got[1] != "bravo" || got[2] != "charlie" {
				t.Fatalf("names = %v, want alpha, bravo, charlie", got)
			}
			active, err := st.ListWebhooks(t.Context(), p.ID, true)
			noErr(t, "ListWebhooks active", err)
			if got := webhookNames(active); len(got) != 2 || got[0] != "alpha" || got[1] != "charlie" {
				t.Fatalf("active names = %v, want alpha, charlie", got)
			}
			none, err := st.ListWebhooks(t.Context(), newProject(t, st).ID, false)
			noErr(t, "ListWebhooks empty", err)
			if none == nil || len(none) != 0 {
				t.Fatalf("webhooks of an empty project = %v, want an empty, non-nil slice", none)
			}
		},
	},
	{
		Name:   "set-active-changes-only-the-flag",
		Covers: []string{"CreateWebhook", "GetWebhookByName", "SetWebhookActive"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			w := newWebhook(t, st, p.ID)
			noErr(t, "SetWebhookActive off", st.SetWebhookActive(t.Context(), w.ID, false))
			got, err := st.GetWebhookByName(t.Context(), p.ID, w.Name)
			noErr(t, "GetWebhookByName", err)
			w.Active = false
			sameValue(t, "webhook", got, w)
			noErr(t, "SetWebhookActive on", st.SetWebhookActive(t.Context(), w.ID, true))
			got, err = st.GetWebhookByName(t.Context(), p.ID, w.Name)
			noErr(t, "GetWebhookByName", err)
			w.Active = true
			sameValue(t, "webhook", got, w)
		},
	},
	{
		Name:   "unknown-ids-are-not-found",
		Covers: []string{"SetWebhookActive", "DeleteWebhook"},
		Run: func(t *testing.T, st store.Store) {
			wantErr(t, "SetWebhookActive", st.SetWebhookActive(t.Context(), 999999, true), store.ErrNotFound)
			wantErr(t, "DeleteWebhook", st.DeleteWebhook(t.Context(), 999999), store.ErrNotFound)
		},
	},
	{
		Name:   "delete-removes-the-subscription-and-its-deliveries",
		Covers: []string{"DeleteWebhook", "CreateWebhook", "GetWebhookByName", "SaveWebhookDelivery", "GetWebhookDelivery", "ListWebhookDeliveries"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			gone, kept := newWebhook(t, st, p.ID), newWebhook(t, st, p.ID)
			e := newEvent(t, st, p.ID)
			saveWebhookDelivery(t, st, e.ID, gone.ID, 1, time.Time{}, webhookTime)
			keep := saveWebhookDelivery(t, st, e.ID, kept.ID, 1, time.Time{}, webhookTime)
			noErr(t, "DeleteWebhook", st.DeleteWebhook(t.Context(), gone.ID))
			_, err := st.GetWebhookByName(t.Context(), p.ID, gone.Name)
			wantErr(t, "GetWebhookByName", err, store.ErrNotFound)
			_, found, err := st.GetWebhookDelivery(t.Context(), e.ID, gone.ID)
			noErr(t, "GetWebhookDelivery", err)
			if found {
				t.Fatal("the deleted subscription's delivery is still found")
			}
			got, err := st.ListWebhookDeliveries(t.Context(), p.ID, webhook.DeliveryFilter{})
			noErr(t, "ListWebhookDeliveries", err)
			wantIDs(t, "remaining deliveries", webhookDeliveryIDs(got), []int64{keep.ID})
		},
	},
	{
		Name:   "save-inserts-then-updates-the-same-row",
		Covers: []string{"SaveWebhookDelivery", "GetWebhookDelivery", "CreateWebhook"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			w := newWebhook(t, st, p.ID)
			e := newEvent(t, st, p.ID)
			_, found, err := st.GetWebhookDelivery(t.Context(), e.ID, w.ID)
			noErr(t, "GetWebhookDelivery before", err)
			if found {
				t.Fatal("a delivery is found before any is saved")
			}
			d := webhook.Delivery{EventID: e.ID, SubscriptionID: w.ID, Attempts: 1, LastStatus: 500, LastError: "boom", UpdatedAt: webhookTime}
			noErr(t, "SaveWebhookDelivery insert", st.SaveWebhookDelivery(t.Context(), &d))
			if d.ID <= 0 {
				t.Fatalf("ID = %d, want a positive ID", d.ID)
			}
			got, found, err := st.GetWebhookDelivery(t.Context(), e.ID, w.ID)
			noErr(t, "GetWebhookDelivery", err)
			if !found {
				t.Fatal("the saved delivery is not found")
			}
			d.SubscriptionName, d.EventType = w.Name, e.Type
			sameValue(t, "inserted delivery", got, d)

			later := webhookTime.Add(time.Hour)
			upd := webhook.Delivery{EventID: e.ID, SubscriptionID: w.ID, Attempts: 2, LastStatus: 204, DeliveredAt: later, UpdatedAt: later}
			noErr(t, "SaveWebhookDelivery update", st.SaveWebhookDelivery(t.Context(), &upd))
			if upd.ID != d.ID {
				t.Fatalf("update ID = %d, want the row's ID %d", upd.ID, d.ID)
			}
			got, _, err = st.GetWebhookDelivery(t.Context(), e.ID, w.ID)
			noErr(t, "GetWebhookDelivery", err)
			upd.SubscriptionName, upd.EventType = w.Name, e.Type
			sameValue(t, "updated delivery", got, upd)
			all, err := st.ListWebhookDeliveries(t.Context(), p.ID, webhook.DeliveryFilter{})
			noErr(t, "ListWebhookDeliveries", err)
			if len(all) != 1 {
				t.Fatalf("%d deliveries after an update, want 1", len(all))
			}
		},
	},
	{
		Name:   "save-with-a-missing-event-or-subscription-is-not-found",
		Covers: []string{"SaveWebhookDelivery"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			w := newWebhook(t, st, p.ID)
			e := newEvent(t, st, p.ID)
			d := webhook.Delivery{EventID: 999999, SubscriptionID: w.ID, UpdatedAt: webhookTime}
			wantErr(t, "SaveWebhookDelivery missing event", st.SaveWebhookDelivery(t.Context(), &d), store.ErrNotFound)
			d = webhook.Delivery{EventID: e.ID, SubscriptionID: 999999, UpdatedAt: webhookTime}
			wantErr(t, "SaveWebhookDelivery missing subscription", st.SaveWebhookDelivery(t.Context(), &d), store.ErrNotFound)
		},
	},
	{
		Name:   "list-deliveries-newest-first-with-names-filters-and-limit",
		Covers: []string{"ListWebhookDeliveries", "SaveWebhookDelivery", "CreateWebhook"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			a, b := newWebhook(t, st, p.ID), newWebhook(t, st, p.ID)
			events := newEvents(t, st, p.ID, 3)
			failed := saveWebhookDelivery(t, st, events[0].ID, a.ID, 2, time.Time{}, webhookTime)
			done := saveWebhookDelivery(t, st, events[1].ID, a.ID, 1, webhookTime, webhookTime)
			fresh := saveWebhookDelivery(t, st, events[2].ID, a.ID, 0, time.Time{}, webhookTime)
			onB := saveWebhookDelivery(t, st, events[0].ID, b.ID, 1, time.Time{}, webhookTime)

			all, err := st.ListWebhookDeliveries(t.Context(), p.ID, webhook.DeliveryFilter{})
			noErr(t, "ListWebhookDeliveries", err)
			wantIDs(t, "all", webhookDeliveryIDs(all), []int64{onB.ID, fresh.ID, done.ID, failed.ID})
			if g := all[0]; g.SubscriptionName != b.Name || g.EventType != event.TaskCreated {
				t.Fatalf("all[0] = %+v, want subscription %q and event type %q", g, b.Name, event.TaskCreated)
			}
			onlyA, err := st.ListWebhookDeliveries(t.Context(), p.ID, webhook.DeliveryFilter{SubscriptionID: a.ID})
			noErr(t, "ListWebhookDeliveries subscription", err)
			wantIDs(t, "subscription", webhookDeliveryIDs(onlyA), []int64{fresh.ID, done.ID, failed.ID})
			bad, err := st.ListWebhookDeliveries(t.Context(), p.ID, webhook.DeliveryFilter{OnlyFailed: true})
			noErr(t, "ListWebhookDeliveries failed", err)
			wantIDs(t, "failed", webhookDeliveryIDs(bad), []int64{onB.ID, failed.ID})
			limited, err := st.ListWebhookDeliveries(t.Context(), p.ID, webhook.DeliveryFilter{Limit: 2})
			noErr(t, "ListWebhookDeliveries limited", err)
			wantIDs(t, "limited", webhookDeliveryIDs(limited), []int64{onB.ID, fresh.ID})
			from, err := st.ListWebhookDeliveries(t.Context(), p.ID, webhook.DeliveryFilter{MaxID: fresh.ID})
			noErr(t, "ListWebhookDeliveries up to an ID", err)
			wantIDs(t, "up to an ID", webhookDeliveryIDs(from), []int64{fresh.ID, done.ID, failed.ID})
			from, err = st.ListWebhookDeliveries(t.Context(), p.ID,
				webhook.DeliveryFilter{MaxID: fresh.ID, SubscriptionID: a.ID, OnlyFailed: true, Limit: 1})
			noErr(t, "ListWebhookDeliveries up to an ID, filtered", err)
			wantIDs(t, "up to an ID, filtered", webhookDeliveryIDs(from), []int64{failed.ID})
			_, err = st.ListWebhookDeliveries(t.Context(), p.ID, webhook.DeliveryFilter{Limit: -1})
			wantErr(t, "ListWebhookDeliveries negative limit", err, domain.ErrInvalid)
		},
	},
	{
		Name:   "list-deliveries-defaults-to-fifty",
		Covers: []string{"ListWebhookDeliveries", "SaveWebhookDelivery"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			w := newWebhook(t, st, p.ID)
			for _, e := range newEvents(t, st, p.ID, 51) {
				saveWebhookDelivery(t, st, e.ID, w.ID, 1, time.Time{}, webhookTime)
			}
			got, err := st.ListWebhookDeliveries(t.Context(), p.ID, webhook.DeliveryFilter{})
			noErr(t, "ListWebhookDeliveries", err)
			if len(got) != 50 {
				t.Fatalf("%d deliveries, want 50", len(got))
			}
		},
	},
	{
		Name:   "list-deliveries-never-returns-another-projects-rows",
		Covers: []string{"ListWebhookDeliveries", "SaveWebhookDelivery"},
		Run: func(t *testing.T, st store.Store) {
			mine, other := newProject(t, st), newProject(t, st)
			w, ow := newWebhook(t, st, mine.ID), newWebhook(t, st, other.ID)
			saveWebhookDelivery(t, st, newEvent(t, st, other.ID).ID, ow.ID, 1, time.Time{}, webhookTime)
			own := saveWebhookDelivery(t, st, newEvent(t, st, mine.ID).ID, w.ID, 1, time.Time{}, webhookTime)
			got, err := st.ListWebhookDeliveries(t.Context(), mine.ID, webhook.DeliveryFilter{})
			noErr(t, "ListWebhookDeliveries", err)
			wantIDs(t, "own deliveries", webhookDeliveryIDs(got), []int64{own.ID})
			got, err = st.ListWebhookDeliveries(t.Context(), mine.ID, webhook.DeliveryFilter{SubscriptionID: ow.ID})
			noErr(t, "ListWebhookDeliveries other subscription", err)
			if len(got) != 0 {
				t.Fatalf("%d rows of another project's subscription, want 0", len(got))
			}
		},
	},
}
