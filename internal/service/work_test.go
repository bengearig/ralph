package service

import (
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

type workFixture struct {
	env        indexedEnv
	initiative workRefs
	milestone  string
	task       string
}

// workRefs holds the real initiative's ID, slug and title.
type workRefs struct{ ID, Slug, Title string }

func newWorkFixture(t *testing.T) workFixture {
	t.Helper()
	env := newIndexedService(t)
	ctx := t.Context()
	i, err := env.svc.CreateInitiative(ctx, InitiativeInput{Title: "Real Initiative"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := env.svc.CreateMilestone(ctx, MilestoneInput{InitiativeID: mustID(t, domain.KindInitiative, i.ID), Title: "Real Milestone"})
	if err != nil {
		t.Fatal(err)
	}
	tv, err := env.svc.CreateTask(ctx, TaskInput{MilestoneID: mustID(t, domain.KindMilestone, m.ID), Title: "Real task"})
	if err != nil {
		t.Fatal(err)
	}
	return workFixture{env: env, initiative: workRefs{i.ID, i.Slug, i.Title}, milestone: m.ID, task: tv.ID}
}

func mustID(t *testing.T, k domain.Kind, s string) int64 {
	t.Helper()
	id, err := domain.ParseID(k, s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func oneOff(t *testing.T, env indexedEnv, title string) int64 {
	t.Helper()
	v, err := env.svc.CreateOneOff(t.Context(), OneOffInput{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	return taskIDOf(t, v)
}

func TestResolveWorkMilestone(t *testing.T) {
	t.Parallel()
	f := newWorkFixture(t)

	w, err := f.env.svc.ResolveWork(t.Context(), f.milestone)
	if err != nil {
		t.Fatal(err)
	}
	want := Work{
		MilestoneID: mustID(t, domain.KindMilestone, f.milestone),
		DisplayID:   f.milestone,
		Initiative:  WorkRef{ID: f.initiative.ID, Slug: f.initiative.Slug, Title: "Real Initiative"},
		Milestone:   WorkRef{ID: f.milestone, Slug: "real-milestone", Title: "Real Milestone"},
	}
	if w != want {
		t.Errorf("work = %+v, want %+v", w, want)
	}
}

func TestResolveWorkOneOff(t *testing.T) {
	t.Parallel()
	env := newIndexedService(t)
	tid := oneOff(t, env, "Fix login bug")
	_, ms := implicitRows(t, env.st, env.svc.projectID)

	w, err := env.svc.ResolveWork(t.Context(), domain.FormatID(domain.KindTask, tid))
	if err != nil {
		t.Fatal(err)
	}
	id := domain.FormatID(domain.KindTask, tid)
	ref := WorkRef{ID: id, Slug: strings.ToLower(id) + "-fix-login-bug", Title: "Fix login bug"}
	want := Work{MilestoneID: ms[0].ID, OneOff: true, TaskID: tid, DisplayID: id, Initiative: ref, Milestone: ref}
	if w != want {
		t.Errorf("work = %+v, want %+v", w, want)
	}
	if err := domain.ValidateSlug(w.Milestone.Slug); err != nil {
		t.Error(err)
	}
}

func TestResolveWorkOneOffSlugWithoutTitleSlug(t *testing.T) {
	t.Parallel()
	env := newIndexedService(t)
	tid := oneOff(t, env, "!!! ???")

	w, err := env.svc.ResolveWork(t.Context(), domain.FormatID(domain.KindTask, tid))
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.ToLower(domain.FormatID(domain.KindTask, tid)); w.Milestone.Slug != want || w.Initiative.Slug != want {
		t.Errorf("slugs = %q, %q, want %q", w.Initiative.Slug, w.Milestone.Slug, want)
	}
	if err := domain.ValidateSlug(w.Milestone.Slug); err != nil {
		t.Error(err)
	}
}

func TestResolveWorkTaskOfRealMilestone(t *testing.T) {
	t.Parallel()
	f := newWorkFixture(t)

	_, err := f.env.svc.ResolveWork(t.Context(), f.task)
	if !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
	want := f.task + " belongs to milestone " + f.milestone + "; use --milestone " + f.milestone
	if !strings.Contains(err.Error(), want) {
		t.Errorf("err = %q, want it to contain %q", err, want)
	}
}

func TestResolveWorkHiddenMilestoneIsNotFound(t *testing.T) {
	t.Parallel()
	env := newIndexedService(t)
	oneOff(t, env, "Hidden")
	_, ms := implicitRows(t, env.st, env.svc.projectID)

	_, err := env.svc.ResolveWork(t.Context(), domain.FormatID(domain.KindMilestone, ms[0].ID))
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestResolveWorkBadForms(t *testing.T) {
	t.Parallel()
	env := newIndexedService(t)
	for _, id := range []string{"X-1", "", "I-1", "M-x", "T-0"} {
		if _, err := env.svc.ResolveWork(t.Context(), id); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("ResolveWork(%q) err = %v, want ErrInvalid", id, err)
		}
	}
	if _, err := env.svc.ResolveWork(t.Context(), "T-999"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown task err = %v, want ErrNotFound", err)
	}
}

func TestWorkOf(t *testing.T) {
	t.Parallel()
	f := newWorkFixture(t)
	ctx := t.Context()

	mid := mustID(t, domain.KindMilestone, f.milestone)
	w, err := f.env.svc.WorkOf(ctx, mid)
	if err != nil {
		t.Fatal(err)
	}
	if w.OneOff || w.MilestoneID != mid || w.DisplayID != f.milestone || w.Milestone.Slug != "real-milestone" || w.Initiative.ID != f.initiative.ID {
		t.Errorf("real work = %+v", w)
	}

	tid := oneOff(t, f.env, "Fix login bug")
	_, ms := implicitRows(t, f.env.st, f.env.svc.projectID)
	w, err = f.env.svc.WorkOf(ctx, ms[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	want, err := f.env.svc.ResolveWork(ctx, domain.FormatID(domain.KindTask, tid))
	if err != nil {
		t.Fatal(err)
	}
	if w != want || !w.OneOff {
		t.Errorf("one-off work = %+v, want %+v", w, want)
	}

	if _, err := f.env.svc.WorkOf(ctx, 9999); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown milestone err = %v, want ErrNotFound", err)
	}
}
