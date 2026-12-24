package cli

import (
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// seedCards creates I-1, M-1 and T-1 and returns the app's store handle for
// writing card records.
func seedCards(t *testing.T, e *planEnv) *app {
	t.Helper()
	e.mustRun("initiative", "create", "Alpha")
	e.mustRun("milestone", "create", "I-1", "First")
	e.mustRun("task", "create", "M-1", "Do it")
	a, err := openApp(t.Context(), e.rt, globalFlags(t, e.rt))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	return a
}

func saveRecord(t *testing.T, a *app, kind domain.Kind, key, lastError string) {
	t.Helper()
	rec := taskmanager.Record{Kind: kind, EntityID: 1, Provider: "jira", Key: key, LastError: lastError}
	if key != "" {
		rec.URL = "https://example.atlassian.net/browse/" + key
	}
	if err := a.local.st.SaveCard(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
}

func TestShowPrintsCardLine(t *testing.T) {
	t.Parallel()
	e := newProjectEnv(t, jiraProject+"  card_kinds: [initiative, milestone, task]\n")
	a := seedCards(t, e)
	url := "https://example.atlassian.net/browse/"
	cases := []struct {
		kind domain.Kind
		show []string
	}{
		{domain.KindInitiative, []string{"initiative", "show", "I-1"}},
		{domain.KindMilestone, []string{"milestone", "show", "M-1"}},
		{domain.KindTask, []string{"task", "show", "T-1"}},
	}
	for _, c := range cases {
		t.Run(string(c.kind), func(t *testing.T) {
			saveRecord(t, a, c.kind, "PROJ-7", "")
			if out := e.mustRun(c.show...); !strings.Contains(out, "card: PROJ-7 "+url+"PROJ-7 (pending update)\n") {
				t.Errorf("pending update: %q", out)
			}
			saveRecord(t, a, c.kind, "PROJ-7", "jira said no\nsecond line")
			if out := e.mustRun(c.show...); !strings.Contains(out, "(pending update)\n  jira said no\n  second line\n") {
				t.Errorf("last error: %q", out)
			}
			saveRecord(t, a, c.kind, "", "")
			if out := e.mustRun(c.show...); !strings.Contains(out, "card: (none yet) (pending create)\n") {
				t.Errorf("keyless: %q", out)
			}
		})
	}
}

func TestShowPrintsNothingWithoutCard(t *testing.T) {
	t.Parallel()
	for name, yaml := range map[string]string{"no provider": "processor:\n  auto: false\n", "no record": jiraProject} {
		t.Run(name, func(t *testing.T) {
			e := newProjectEnv(t, yaml)
			seedCards(t, e)
			for _, show := range [][]string{{"initiative", "show", "I-1"}, {"milestone", "show", "M-1"}, {"task", "show", "T-1"}} {
				if out := e.mustRun(show...); strings.Contains(out, "card:") {
					t.Errorf("%v printed a card: %q", show, out)
				}
			}
		})
	}
}

func TestListHasCardColumnOnlyWithProvider(t *testing.T) {
	t.Parallel()
	lists := [][]string{{"initiative", "list"}, {"milestone", "list"}, {"task", "list"}}

	with := newProjectEnv(t, jiraProject)
	a := seedCards(t, with)
	saveRecord(t, a, domain.KindInitiative, "PROJ-7", "")
	for _, list := range lists {
		out := with.mustRun(list...)
		header, rows, _ := strings.Cut(out, "\n")
		if !strings.Contains(header, "CARD") {
			t.Errorf("%v header %q lacks CARD", list, header)
		}
		wantCell := "-"
		if list[0] == "initiative" {
			wantCell = "PROJ-7"
		}
		if !strings.Contains(rows, " "+wantCell+" ") {
			t.Errorf("%v rows %q lack card cell %q", list, rows, wantCell)
		}
	}

	without := newProjectEnv(t, "processor:\n  auto: false\n")
	seedCards(t, without)
	for _, list := range lists {
		if out := without.mustRun(list...); strings.Contains(out, "CARD") {
			t.Errorf("%v shows CARD without a provider: %q", list, out)
		}
	}
}

func TestJSONCarriesCard(t *testing.T) {
	t.Parallel()
	e := newProjectEnv(t, jiraProject)
	a := seedCards(t, e)
	saveRecord(t, a, domain.KindInitiative, "PROJ-7", "")
	saveRecord(t, a, domain.KindMilestone, "", "boom")
	saveRecord(t, a, domain.KindTask, "PROJ-9", "")

	var i service.InitiativeView
	e.mustJSON(&i, "initiative", "show", "I-1")
	if i.Card == nil || i.Card.Key != "PROJ-7" || i.Card.Pending != "update" {
		t.Errorf("initiative card = %+v", i.Card)
	}
	var ms []service.MilestoneView
	e.mustJSON(&ms, "milestone", "list")
	if len(ms) != 1 || ms[0].Card == nil || ms[0].Card.Pending != "create" || ms[0].Card.LastError != "boom" {
		t.Errorf("milestone list = %+v", ms)
	}
	var ts []service.TaskView
	e.mustJSON(&ts, "task", "list")
	if len(ts) != 1 || ts[0].Card == nil || ts[0].Card.Key != "PROJ-9" {
		t.Errorf("task list = %+v", ts)
	}
	if out := e.mustRun("task", "show", "T-1", "--json"); !strings.Contains(out, `"card"`) {
		t.Errorf("task json lacks card: %q", out)
	}
}
