package mcpserver

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// newCardService seeds I-1, M-1 and T-1, with a card record for each when
// provider is set.
func newCardService(t *testing.T, provider string) *service.Service {
	t.Helper()
	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "ralph.db"), sqlite.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	p, err := store.EnsureImplicitProject(t.Context(), st, "Project")
	if err != nil {
		t.Fatal(err)
	}
	svc, err := service.New(st, service.Options{ProjectID: p.Project.ID, CardProvider: provider, CardKinds: []string{"initiative", "milestone", "task"}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err := svc.CreateInitiative(ctx, service.InitiativeInput{Title: "Alpha"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: 1, Title: "First"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateTask(ctx, service.TaskInput{MilestoneID: 1, Title: "Do it"}); err != nil {
		t.Fatal(err)
	}
	for kind, key := range map[domain.Kind]string{domain.KindInitiative: "PROJ-1", domain.KindMilestone: "PROJ-2", domain.KindTask: "PROJ-3"} {
		rec := taskmanager.Record{Kind: kind, EntityID: 1, Provider: "jira", Key: key, URL: "https://example.atlassian.net/browse/" + key}
		if err := st.SaveCard(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	return svc
}

func TestToolsCarryCard(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		provider string
		want     bool
	}{{"with provider", "jira", true}, {"without provider", "", false}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cs := connect(t, newCardService(t, tc.provider), "dev", Options{})
			check := func(tool, wantKey string, card *service.CardView) {
				t.Helper()
				switch {
				case !tc.want && card != nil:
					t.Errorf("%s card = %+v, want none", tool, card)
				case tc.want && (card == nil || card.Key != wantKey || card.Pending != "update"):
					t.Errorf("%s card = %+v, want key %s pending update", tool, card, wantKey)
				}
			}
			i := decodeTool[service.InitiativeView](t, callTool(t, cs, "initiative_get", map[string]any{"id": "I-1"}))
			check("initiative_get", "PROJ-1", i.Card)
			m := decodeTool[service.MilestoneView](t, callTool(t, cs, "milestone_get", map[string]any{"id": "M-1"}))
			check("milestone_get", "PROJ-2", m.Card)
			task := decodeTool[service.TaskView](t, callTool(t, cs, "task_get", map[string]any{"id": "T-1"}))
			check("task_get", "PROJ-3", task.Card)
		})
	}
}

func TestCardsSyncIsNotAnMCPTool(t *testing.T) {
	t.Parallel()
	tl, err := connect(t, newTestService(t), "dev", Options{}).ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tl.Tools {
		if strings.Contains(tool.Name, "card") {
			t.Errorf("tool %q is a cards tool; card sync is CLI only", tool.Name)
		}
	}
}

func TestCardsReconcileIsNotAnMCPTool(t *testing.T) {
	t.Parallel()
	tl, err := connect(t, newTestService(t), "dev", Options{}).ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tl.Tools {
		if strings.Contains(tool.Name, "card") && strings.Contains(tool.Name, "reconcile") {
			t.Errorf("tool %q reconciles cards; card reconcile is CLI only", tool.Name)
		}
	}
}
