package service

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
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
