package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/taskmanager/fake"
)

const jiraProject = "processor:\n  auto: false\ntask_manager:\n  provider: jira\n  jira:\n    base_url: https://example.atlassian.net\n    project_key: PROJ\n"

func TestWireAppRegistersCards(t *testing.T) {
	t.Parallel()
	e := newProjectEnv(t, jiraProject)
	fk := fake.New()
	b := newBuilder(e.rt)
	b.cardProvider = func() (taskmanager.Provider, error) { return fk, nil }
	run := func(args ...string) string {
		t.Helper()
		if err := b.execute(t.Context(), args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return e.out.String()
	}

	run("process", "--once")
	run("initiative", "create", "Alpha")
	run("process", "--once")

	calls := fk.Calls()
	if len(calls) != 1 || calls[0].Op != fake.OpCreate || calls[0].Request.ID != "I-1" {
		t.Errorf("calls = %+v, want one create of I-1", calls)
	}
}

func TestWireAppSkipsCardsWithoutProvider(t *testing.T) {
	t.Parallel()
	e := newProjectEnv(t, "processor:\n  auto: false\n")
	b := newBuilder(e.rt)
	b.cardProvider = func() (taskmanager.Provider, error) {
		t.Error("the provider was built with task_manager.provider none")
		return nil, errors.New("unexpected")
	}
	for _, args := range [][]string{{"process", "--once"}, {"initiative", "create", "Alpha"}, {"process", "--once"}} {
		if err := b.execute(t.Context(), args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}

	a, err := openApp(t.Context(), e.rt, globalFlags(t, e.rt))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	list, err := a.notifierList()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range list {
		if n.Name() == "cards" {
			t.Error("the cards notifier is registered with provider none")
		}
	}
}

func TestCardFailureShowsInProcessStatus(t *testing.T) {
	t.Parallel()
	e := newProjectEnv(t, jiraProject)
	b := newBuilder(e.rt)
	b.cardProvider = func() (taskmanager.Provider, error) { return nil, errors.New("JIRA_TOKEN is not set") }
	run := func(args ...string) string {
		t.Helper()
		e.out.Reset()
		if err := b.execute(t.Context(), args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return e.out.String()
	}

	run("process", "--once")
	run("initiative", "create", "Alpha")
	run("process", "--once")

	out := run("process", "status")
	if !strings.Contains(out, "cards") || !strings.Contains(out, "JIRA_TOKEN is not set") {
		t.Errorf("process status = %q, want the cards failure", out)
	}
}

func TestCardsIDShowsSource(t *testing.T) {
	t.Parallel()
	type result struct {
		StoreID string `json:"store_id"`
		Source  string `json:"source"`
	}
	for _, tt := range []struct {
		name, yaml, stored string
		wantText           string
		want               result
	}{
		{"configured", "task_manager:\n  store_id: AB\n", "k7f", "ab (configured)\n", result{"ab", "config"}},
		{"stored", "", "k7f", "k7f (generated, kept in the store)\n", result{"k7f", "store"}},
		{"none", "", "", "none yet; one is generated when the first card is created\n", result{"", "none"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newProjectEnv(t, "processor:\n  auto: false\n"+tt.yaml)
			if tt.stored != "" {
				a, err := openApp(t.Context(), e.rt, globalFlags(t, e.rt))
				if err != nil {
					t.Fatal(err)
				}
				if _, err := a.st.SetMetaIfAbsent(t.Context(), store.StoreIDMetaKey, tt.stored); err != nil {
					t.Fatal(err)
				}
				if err := a.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if got := e.mustRun("cards", "id"); got != tt.wantText {
				t.Errorf("text = %q, want %q", got, tt.wantText)
			}
			var got result
			e.mustJSON(&got, "cards", "id")
			if got != tt.want {
				t.Errorf("json = %+v, want %+v", got, tt.want)
			}

			a, err := openApp(t.Context(), e.rt, globalFlags(t, e.rt))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = a.Close() })
			kept, err := a.st.GetMeta(t.Context(), store.StoreIDMetaKey)
			switch {
			case tt.stored == "" && !errors.Is(err, store.ErrNotFound):
				t.Errorf("store identifier = %q, %v; want none written", kept, err)
			case tt.stored != "" && (err != nil || kept != tt.stored):
				t.Errorf("store identifier = %q, %v; want %q", kept, err, tt.stored)
			}
		})
	}
}
