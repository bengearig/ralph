package service

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
)

func TestDependencyRules(t *testing.T) {
	t.Parallel()
	svc, st, _ := projectService(t)
	ctx := t.Context()
	in := newInitiative(t, svc, "One")
	other := newInitiative(t, svc, "Other")

	m1 := newMilestone(t, svc, MilestoneInput{InitiativeID: in, Title: "One"})
	m2 := newMilestone(t, svc, MilestoneInput{InitiativeID: in, Title: "Two", DependsOn: []int64{milestoneID(t, m1)}})
	m3 := newMilestone(t, svc, MilestoneInput{InitiativeID: in, Title: "Three", DependsOn: []int64{milestoneID(t, m2)}})
	id1, id2, id3 := milestoneID(t, m1), milestoneID(t, m2), milestoneID(t, m3)
	foreign := domain.Project{Slug: "other", Name: "Project B"}
	mustCreate(t, st.CreateProject(ctx, &foreign))
	foreignWorld := seedWorld(t, st, foreign)

	deps := func(ids ...int64) *[]int64 { return &ids }
	cases := []struct {
		name string
		id   int64
		deps []int64
		msg  string
	}{
		{"self", id1, []int64{id1}, "a milestone cannot depend on itself"},
		{"duplicate", id3, []int64{id1, id1}, "M-1 is listed more than once"},
		{"missing", id1, []int64{999}, "M-999 does not exist"},
		{"other project", id1, []int64{foreignWorld.milestone.ID}, "does not exist"},
		{"two-step cycle", id1, []int64{id2}, "dependency cycle M-1 -> M-2 -> M-1"},
		{"three-step cycle", id1, []int64{id3}, "dependency cycle M-1 -> M-3 -> M-2 -> M-1"},
	}
	for _, c := range cases {
		_, err := svc.UpdateMilestone(ctx, c.id, MilestonePatch{DependsOn: deps(c.deps...)})
		if !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", c.name, err)
			continue
		}
		if !strings.Contains(err.Error(), c.msg) {
			t.Errorf("%s: message %q lacks %q", c.name, err, c.msg)
		}
	}

	if _, err := svc.CreateMilestone(ctx, MilestoneInput{InitiativeID: in, Title: "Bad", DependsOn: []int64{999}}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("create with missing dependency: err = %v", err)
	}
	if ms, _ := svc.ListMilestones(ctx, in, ListOptions{}); len(ms) != 3 {
		t.Errorf("failed create left %d milestones, want 3", len(ms))
	}

	cross := newMilestone(t, svc, MilestoneInput{InitiativeID: other, Title: "Cross", DependsOn: []int64{id3, id1}})
	if want := []string{m1.ID, m3.ID}; !reflect.DeepEqual(cross.DependsOn, want) {
		t.Errorf("cross-initiative dependencies = %v, want %v", cross.DependsOn, want)
	}
	got, err := svc.GetMilestone(ctx, milestoneID(t, cross))
	if err != nil || !reflect.DeepEqual(got.DependsOn, cross.DependsOn) {
		t.Errorf("stored dependencies = %v, %v", got.DependsOn, err)
	}
}
