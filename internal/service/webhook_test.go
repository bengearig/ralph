package service

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/webhook"
)

func TestAddWebhook(t *testing.T) {
	t.Parallel()
	st, a, b := twoWorlds(t)
	svc := newService(t, st, a.project.ID)
	other := newService(t, st, b.project.ID)
	ctx := t.Context()

	v, err := svc.AddWebhook(ctx, AddWebhookInput{Name: "alerts", URL: "https://example.com/hook", SecretEnv: "ALERT_SECRET"})
	if err != nil {
		t.Fatal(err)
	}
	if v.Name != "alerts" || v.URL != "https://example.com/hook" || v.SecretEnv != "ALERT_SECRET" || !v.Active {
		t.Errorf("view = %+v", v)
	}
	if v.Events == nil || len(v.Events) != 0 {
		t.Errorf("events = %#v, want an empty array", v.Events)
	}
	if _, err := time.Parse(time.RFC3339, v.CreatedAt); err != nil || !strings.HasSuffix(v.CreatedAt, "Z") {
		t.Errorf("created_at = %q, want RFC 3339 UTC", v.CreatedAt)
	}

	v, err = svc.AddWebhook(ctx, AddWebhookInput{
		Name: "typed", URL: "http://localhost:8080/x", SecretEnv: "_S1",
		EventTypes: []string{"task.updated", "task.created", "task.updated"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"task.updated", "task.created"}; !slices.Equal(v.Events, want) {
		t.Errorf("events = %v, want %v", v.Events, want)
	}

	if _, err := other.AddWebhook(ctx, AddWebhookInput{Name: "alerts", URL: "https://example.com/hook", SecretEnv: "S"}); err != nil {
		t.Errorf("same name in another project: %v", err)
	}

	_, err = svc.AddWebhook(ctx, AddWebhookInput{Name: "alerts", URL: "https://example.com/hook", SecretEnv: "S"})
	if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "choose another name") {
		t.Errorf("duplicate name error = %v", err)
	}

	bad := []struct {
		label string
		in    AddWebhookInput
		want  string
	}{
		{"name", AddWebhookInput{Name: "Bad Name", URL: "https://e.com", SecretEnv: "S"}, "name"},
		{"scheme", AddWebhookInput{Name: "x", URL: "ftp://e.com/h", SecretEnv: "S"}, "http"},
		{"host", AddWebhookInput{Name: "x", URL: "https:///path", SecretEnv: "S"}, "host"},
		{"no scheme", AddWebhookInput{Name: "x", URL: "example.com/h", SecretEnv: "S"}, "http"},
		{"secret", AddWebhookInput{Name: "x", URL: "https://e.com", SecretEnv: "1BAD-NAME"}, "secret"},
		{"empty secret", AddWebhookInput{Name: "x", URL: "https://e.com"}, "secret"},
		{"event", AddWebhookInput{Name: "x", URL: "https://e.com", SecretEnv: "S", EventTypes: []string{"task.nope"}}, "task.created"},
	}
	for _, c := range bad {
		_, err := svc.AddWebhook(ctx, c.in)
		if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error = %v, want ErrInvalid mentioning %q", c.label, err, c.want)
		}
	}
	if list, _ := svc.ListWebhooks(ctx); len(list) != 2 {
		t.Errorf("list = %+v, want only the two valid adds", list)
	}
}

func TestListRemoveAndSetActive(t *testing.T) {
	t.Parallel()
	st, a, _ := twoWorlds(t)
	svc := newService(t, st, a.project.ID)
	ctx := t.Context()

	for _, n := range []string{"zeta", "alpha", "mid"} {
		if _, err := svc.AddWebhook(ctx, AddWebhookInput{Name: n, URL: "https://e.com/" + n, SecretEnv: "S", EventTypes: []string{"task.created"}}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := svc.ListWebhooks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, v := range list {
		names = append(names, v.Name)
	}
	if want := []string{"alpha", "mid", "zeta"}; !slices.Equal(names, want) {
		t.Fatalf("names = %v, want %v", names, want)
	}

	before := list[1]
	off, err := svc.SetWebhookActive(ctx, "mid", false)
	if err != nil {
		t.Fatal(err)
	}
	want := before
	want.Active = false
	if off.Active || !webhookViewsEqual(off, want) {
		t.Errorf("disabled = %+v, want %+v", off, want)
	}
	on, err := svc.SetWebhookActive(ctx, "mid", true)
	if err != nil {
		t.Fatal(err)
	}
	if !webhookViewsEqual(on, before) {
		t.Errorf("enabled = %+v, want %+v", on, before)
	}

	if err := svc.RemoveWebhook(ctx, "mid"); err != nil {
		t.Fatal(err)
	}
	if err := svc.RemoveWebhook(ctx, "mid"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("second remove = %v, want ErrNotFound", err)
	}
	if _, err := svc.SetWebhookActive(ctx, "nope", true); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("set active on unknown = %v, want ErrNotFound", err)
	}
	if list, _ := svc.ListWebhooks(ctx); len(list) != 2 {
		t.Errorf("list after remove = %+v", list)
	}
}

func webhookViewsEqual(a, b WebhookView) bool {
	return a.Name == b.Name && a.URL == b.URL && a.SecretEnv == b.SecretEnv &&
		slices.Equal(a.Events, b.Events) && a.Active == b.Active && a.CreatedAt == b.CreatedAt
}

func TestListWebhookDeliveries(t *testing.T) {
	t.Parallel()
	st, a, b := twoWorlds(t)
	svc := newService(t, st, a.project.ID)
	other := newService(t, st, b.project.ID)
	ctx := t.Context()

	for _, n := range []string{"alerts", "audit"} {
		if _, err := svc.AddWebhook(ctx, AddWebhookInput{Name: n, URL: "https://e.com/" + n, SecretEnv: "S"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := other.AddWebhook(ctx, AddWebhookInput{Name: "alerts", URL: "https://e.com/o", SecretEnv: "S"}); err != nil {
		t.Fatal(err)
	}
	save := func(projectID int64, hook string, typ event.Type, mutate func(*webhook.Delivery)) {
		t.Helper()
		e := event.Event{ProjectID: projectID, Type: typ, Version: 1, Kind: domain.KindTask, ResourceID: 1, Payload: []byte(`{}`)}
		if err := st.AppendEvent(ctx, &e); err != nil {
			t.Fatal(err)
		}
		w, err := st.GetWebhookByName(ctx, projectID, hook)
		if err != nil {
			t.Fatal(err)
		}
		d := webhook.Delivery{EventID: e.ID, SubscriptionID: w.ID, UpdatedAt: time.Date(2026, 12, 20, 14, 2, 10, 0, time.UTC)}
		mutate(&d)
		if err := st.SaveWebhookDelivery(ctx, &d); err != nil {
			t.Fatal(err)
		}
	}
	delivered := time.Date(2026, 12, 20, 14, 2, 10, 0, time.UTC)
	save(a.project.ID, "alerts", event.TaskCreated, func(d *webhook.Delivery) { d.Attempts, d.LastStatus, d.DeliveredAt = 1, 204, delivered })
	save(a.project.ID, "audit", event.TaskUpdated, func(d *webhook.Delivery) { d.Attempts, d.LastStatus, d.LastError = 3, 500, "boom" })
	save(a.project.ID, "alerts", event.TaskDeleted, func(d *webhook.Delivery) { d.Attempts, d.LastError = 2, "refused" })
	save(b.project.ID, "alerts", event.TaskCreated, func(d *webhook.Delivery) { d.Attempts, d.LastError = 1, "other" })

	types := func(vs []WebhookDeliveryView) []string {
		var out []string
		for _, v := range vs {
			out = append(out, v.EventType)
		}
		return out
	}
	all, err := svc.ListWebhookDeliveries(ctx, "", false, 20)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"task.deleted", "task.updated", "task.created"}; !slices.Equal(types(all), want) {
		t.Errorf("all = %v, want %v newest first and none of the other project's", types(all), want)
	}
	oldest := all[2]
	if oldest.Webhook != "alerts" || oldest.Attempts != 1 || oldest.LastStatus != 204 || !oldest.Delivered ||
		oldest.DeliveredAt != "2026-12-20T14:02:10Z" || oldest.UpdatedAt != "2026-12-20T14:02:10Z" {
		t.Errorf("delivered view = %+v", oldest)
	}
	if v := all[1]; v.Delivered || v.DeliveredAt != "" || v.LastError != "boom" || v.Webhook != "audit" {
		t.Errorf("failed view = %+v", v)
	}

	byName, err := svc.ListWebhookDeliveries(ctx, "alerts", false, 20)
	if err != nil || !slices.Equal(types(byName), []string{"task.deleted", "task.created"}) {
		t.Errorf("by name = %v, err %v", types(byName), err)
	}
	failed, err := svc.ListWebhookDeliveries(ctx, "", true, 20)
	if err != nil || !slices.Equal(types(failed), []string{"task.deleted", "task.updated"}) {
		t.Errorf("failed = %v, err %v", types(failed), err)
	}
	if failed[0].Attempts != 2 {
		t.Errorf("failed attempts = %d, want 2", failed[0].Attempts)
	}
	limited, err := svc.ListWebhookDeliveries(ctx, "", false, 1)
	if err != nil || !slices.Equal(types(limited), []string{"task.deleted"}) {
		t.Errorf("limited = %v, err %v", types(limited), err)
	}
	if _, err := svc.ListWebhookDeliveries(ctx, "nope", false, 20); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown name error = %v, want ErrNotFound", err)
	}
	if _, err := svc.ListWebhookDeliveries(ctx, "", false, -1); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("negative limit error = %v, want ErrInvalid", err)
	}
	if got, err := other.ListWebhookDeliveries(ctx, "", false, 20); err != nil || len(got) != 1 || got[0].LastError != "other" {
		t.Errorf("other project = %+v, err %v", got, err)
	}
	none, err := svc.ListWebhookDeliveries(ctx, "audit", false, 20)
	if err != nil || len(none) != 1 {
		t.Errorf("audit = %+v, err %v, want its one delivery", none, err)
	}
}
