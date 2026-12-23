package service

import (
	"errors"
	"net/http"
	"net/http/httptest"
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
	if v.Name != "alerts" || v.URL != "https://example.com/***" || v.SecretEnv != "ALERT_SECRET" || !v.Active {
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

func TestAddWebhookRefusesSecretsInURL(t *testing.T) {
	t.Parallel()
	st, a, _ := twoWorlds(t)
	svc := newService(t, st, a.project.ID)
	ctx := t.Context()

	for label, url := range map[string]string{
		"password":       "https://zz-user:zz-pass@e.com/h",
		"user alone":     "https://zz-user@e.com/h",
		"empty user":     "https://@e.com/zz-path",
		"query":          "https://e.com/h?token=zz-query",
		"bare ?":         "https://e.com/zz-path?",
		"fragment":       "https://e.com/h#zz-frag",
		"bare #":         "https://e.com/zz-path#",
		"scheme":         "ftp://zz-user:zz-pass@e.com/h",
		"unparsable":     "https://zz-user:zz-pass@e.com:zz-port/h",
		"invalid escape": "https://e.com/zz-path%zz",
	} {
		// The second input gives the URL as the name too, as swapped arguments do.
		for _, name := range []string{"x", url} {
			_, err := svc.AddWebhook(ctx, AddWebhookInput{Name: name, URL: url, SecretEnv: "S"})
			if !errors.Is(err, domain.ErrInvalid) {
				t.Errorf("%s: error = %v, want ErrInvalid", label, err)
			} else if strings.Contains(err.Error(), "zz") || strings.Contains(err.Error(), "//e.com") {
				t.Errorf("%s: error repeats the URL: %v", label, err)
			}
		}
	}
	_, err := svc.AddWebhook(ctx, AddWebhookInput{Name: "x", URL: "https://e.com/?a=1", SecretEnv: "S"})
	for _, part := range []string{"user name", "password", "query", "fragment"} {
		if err == nil || !strings.Contains(err.Error(), part) {
			t.Errorf("error = %v, want it to name %q", err, part)
		}
	}
	if list, _ := svc.ListWebhooks(ctx); len(list) != 0 {
		t.Errorf("refused adds stored %+v", list)
	}

	if _, err := svc.AddWebhook(ctx, AddWebhookInput{Name: "x", URL: "https://e.com/services/a@b", SecretEnv: "S"}); err != nil {
		t.Errorf("a URL with a path: %v", err)
	}
	if w, err := svc.WebhookByName(ctx, "x"); err != nil || w.URL != "https://e.com/services/a@b" {
		t.Errorf("stored %q, %v, want the URL as given", w.URL, err)
	}
}

func TestWebhookViewMasksTheURL(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		"https://e.com":                        "https://e.com",
		"https://e.com/":                       "https://e.com",
		"http://localhost:8080":                "http://localhost:8080",
		"http://localhost:8080/x":              "http://localhost:8080/***",
		"http://[::1]:9/x":                     "http://[::1]:9/***",
		"https://e.com//":                      "https://e.com/***",
		"https://e.com/%2F":                    "https://e.com/***",
		"https://e.com?token=t":                "https://e.com/***",
		"https://e.com/?":                      "https://e.com/***",
		"https://e.com#f":                      "https://e.com/***",
		"https://e.com/#":                      "https://e.com/***",
		"https://user:password@e.com":          "https://e.com",
		"https://user:password@e.com:8443/h?t": "https://e.com:8443/***",
		"":                                     "***",
		"e.com/secret":                         "***",
		"mailto:user@e.com":                    "***",
		"https:///secret":                      "***",
		"https://:80/secret":                   "***",
		"https://user:pass@e.com:bad/secret":   "***",
	} {
		if got := webhookView(webhook.Subscription{URL: raw}).URL; got != want {
			t.Errorf("view of %q = %q, want %q", raw, got, want)
		}
	}
}

func TestStoredURLSecretsAreMaskedAndStillSent(t *testing.T) {
	t.Parallel()
	st, a, _ := twoWorlds(t)
	svc := newService(t, st, a.project.ID)
	ctx := t.Context()
	var user, password, uri string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, _ = r.BasicAuth()
		uri = r.RequestURI
	}))
	t.Cleanup(srv.Close)

	raw := strings.Replace(srv.URL, "http://", "http://user:password@", 1) + "/hook?token=abc"
	mustCreate(t, st.CreateWebhook(ctx, &webhook.Subscription{
		ProjectID: a.project.ID, Name: "old", URL: raw, SecretEnv: "S", Active: true,
	}))
	want := srv.URL + "/***"
	list, err := svc.ListWebhooks(ctx)
	if err != nil || len(list) != 1 || list[0].URL != want {
		t.Fatalf("list = %+v, %v, want %q", list, err, want)
	}
	for _, active := range []bool{false, true} {
		if v, err := svc.SetWebhookActive(ctx, "old", active); err != nil || v.URL != want {
			t.Errorf("set active %v = %+v, %v", active, v, err)
		}
	}
	res, err := svc.PingWebhook(ctx, "old", webhook.NewSender(), func(string) (string, bool) { return "s", true })
	if err != nil || res.Err != nil {
		t.Fatalf("ping = %+v, %v", res, err)
	}
	if user != "user" || password != "password" || uri != "/hook?token=abc" {
		t.Errorf("sent %q %q %q", user, password, uri)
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
