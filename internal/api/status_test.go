package api

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

const statusPath = "/v1/projects/alpha/status"

func TestStatus(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	empty := decoded[service.StatusView](t, f.do(http.MethodGet, statusPath, ""), http.StatusOK)
	if empty.Initiatives == nil || empty.OneOffTasks == nil || len(empty.Initiatives)+len(empty.OneOffTasks) != 0 {
		t.Errorf("an empty project: %+v", empty)
	}

	shop := f.initiative("alpha", "Shop").ID
	old := f.initiative("alpha", "Old").ID
	a := f.createMilestone("alpha", shop, "A").ID
	b := f.createMilestone("alpha", shop, "B").ID
	f.createMilestone("alpha", old, "C")
	f.task(a, "Add")
	f.task(a, "Pay")
	f.document(shop, "Design", domain.DocDesign)
	f.document(old, "Scratch", domain.DocNote)
	decoded[service.MilestoneView](t,
		f.do(http.MethodPatch, milestonesPath+"/"+b, `{"depends_on":["`+a+`"]}`), http.StatusOK)
	decoded[service.InitiativeView](t,
		f.do(http.MethodPost, initiativesPath+"/"+old+"/archive", `{"promote":"none"}`), http.StatusOK)
	task, hiddenInitiative, hiddenMilestone := f.hiddenOneOff()
	f.createMilestone("beta", f.initiative("beta", "Elsewhere").ID, "E")

	id := func(display string) int64 {
		t.Helper()
		n, err := domain.ParseID(domain.KindInitiative, display)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	for name, tt := range map[string]struct {
		query      string
		initiative int64
		archived   bool
		listed     []string
		oneOffs    []string
	}{
		"all":           {"", 0, false, []string{shop}, []string{task.ID}},
		"with archived": {"?include_archived=true", 0, true, []string{shop, old}, []string{task.ID}},
		"one":           {"?initiative_id=" + strings.ToLower(shop), id(shop), false, []string{shop}, nil},
		"an archived":   {"?initiative_id=" + old, id(old), false, nil, nil},
		"an archived, asked for": {
			"?include_archived=true&initiative_id=" + old, id(old), true, []string{old}, nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := f.do(http.MethodGet, statusPath+tt.query, "")
			got := decoded[service.StatusView](t, w, http.StatusOK)
			want, err := f.svc(f.alpha).Status(t.Context(), tt.initiative,
				service.ListOptions{IncludeArchived: tt.archived})
			if err != nil {
				t.Fatal(err)
			}
			if body := w.Body.String(); body != asJSON(t, want) {
				t.Errorf("status = %s, the service says %s", body, asJSON(t, want))
			}
			var listed, oneOffs []string
			for _, i := range got.Initiatives {
				listed = append(listed, i.ID)
			}
			for _, o := range got.OneOffTasks {
				oneOffs = append(oneOffs, o.ID)
				if !o.OneOff || o.MilestoneID != "" {
					t.Errorf("one-off = %+v", o)
				}
			}
			if !slices.Equal(listed, tt.listed) || !slices.Equal(oneOffs, tt.oneOffs) {
				t.Errorf("listed %v and one-offs %v, want %v and %v", listed, oneOffs, tt.listed, tt.oneOffs)
			}
			for _, hidden := range []string{hiddenInitiative, hiddenMilestone} {
				if strings.Contains(w.Body.String(), `"`+hidden+`"`) {
					t.Errorf("the status shows %s: %s", hidden, w.Body)
				}
			}
			if w.Header().Get("ETag") != "" {
				t.Errorf("ETag = %q", w.Header().Get("ETag"))
			}
		})
	}

	got := decoded[service.StatusView](t, f.do(http.MethodGet, statusPath, ""), http.StatusOK)
	first := got.Initiatives[0]
	if first.Documents != 1 || len(first.Milestones) != 2 || first.TaskCounts[string(domain.StatusProposed)] != 2 ||
		!slices.Equal(first.Milestones[1].DependsOn, []string{a}) {
		t.Errorf("the initiative's status: %+v", first)
	}
}
