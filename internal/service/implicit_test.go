package service

import (
	"context"
	"errors"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

type implicitWorld struct {
	env       indexedEnv
	normalI   domain.Initiative
	normalM   domain.Milestone
	normalT   domain.Task
	implicitI domain.Initiative
	implicitM domain.Milestone
	implicitT domain.Task
}

func newImplicitWorld(t *testing.T) implicitWorld {
	t.Helper()
	ctx := t.Context()
	env := newIndexedService(t)
	st := env.st
	pid := env.svc.projectID
	w := implicitWorld{env: env}
	seed := func(slug string, implicit bool) (domain.Initiative, domain.Milestone, domain.Task) {
		i := domain.Initiative{ProjectID: pid, Slug: slug, Title: slug, Implicit: implicit}
		mustCreate(t, st.CreateInitiative(ctx, &i))
		m := domain.Milestone{InitiativeID: i.ID, Slug: slug + "-ms", Title: slug + " milestone", Position: 1}
		mustCreate(t, st.CreateMilestone(ctx, &m))
		tk := domain.Task{MilestoneID: m.ID, Title: slug + " task", Status: domain.StatusProposed, Position: 1}
		mustCreate(t, st.CreateTask(ctx, &tk))
		return i, m, tk
	}
	w.normalI, w.normalM, w.normalT = seed("normal", false)
	w.implicitI, w.implicitM, w.implicitT = seed("oneoff", true)
	return w
}

func TestImplicitParentsAreNotFound(t *testing.T) {
	t.Parallel()
	title := "Changed"
	cases := []struct {
		name string
		run  func(ctx context.Context, s *Service, i domain.Initiative, m domain.Milestone) error
	}{
		{"GetInitiative", func(ctx context.Context, s *Service, i domain.Initiative, _ domain.Milestone) error {
			_, err := s.GetInitiative(ctx, i.ID)
			return err
		}},
		{"UpdateInitiative", func(ctx context.Context, s *Service, i domain.Initiative, _ domain.Milestone) error {
			_, err := s.UpdateInitiative(ctx, i.ID, InitiativePatch{Title: &title})
			return err
		}},
		{"ArchiveInitiative", func(ctx context.Context, s *Service, i domain.Initiative, _ domain.Milestone) error {
			_, err := s.ArchiveInitiative(ctx, i.ID, DocumentChoice{None: true})
			return err
		}},
		{"UnarchiveInitiative", func(ctx context.Context, s *Service, i domain.Initiative, _ domain.Milestone) error {
			_, err := s.UnarchiveInitiative(ctx, i.ID)
			return err
		}},
		{"DeleteInitiative", func(ctx context.Context, s *Service, i domain.Initiative, _ domain.Milestone) error {
			_, err := s.DeleteInitiative(ctx, i.ID, true)
			return err
		}},
		{"DeleteMilestone", func(ctx context.Context, s *Service, _ domain.Initiative, m domain.Milestone) error {
			_, err := s.DeleteMilestone(ctx, m.ID, true)
			return err
		}},
		{"CreateMilestone", func(ctx context.Context, s *Service, i domain.Initiative, _ domain.Milestone) error {
			_, err := s.CreateMilestone(ctx, MilestoneInput{InitiativeID: i.ID, Title: "New", Slug: "new"})
			return err
		}},
		{"GetMilestone", func(ctx context.Context, s *Service, _ domain.Initiative, m domain.Milestone) error {
			_, err := s.GetMilestone(ctx, m.ID)
			return err
		}},
		{"UpdateMilestone", func(ctx context.Context, s *Service, _ domain.Initiative, m domain.Milestone) error {
			_, err := s.UpdateMilestone(ctx, m.ID, MilestonePatch{Title: &title})
			return err
		}},
		{"ListMilestones", func(ctx context.Context, s *Service, i domain.Initiative, _ domain.Milestone) error {
			_, err := s.ListMilestones(ctx, i.ID, ListOptions{})
			return err
		}},
		{"CreateTask", func(ctx context.Context, s *Service, _ domain.Initiative, m domain.Milestone) error {
			_, err := s.CreateTask(ctx, TaskInput{MilestoneID: m.ID, Title: "New"})
			return err
		}},
		{"ImportTask", func(ctx context.Context, s *Service, _ domain.Initiative, m domain.Milestone) error {
			_, err := s.ImportTask(ctx, ImportTaskInput{MilestoneID: m.ID, Title: "New", Status: domain.StatusDone, Reason: "imported"})
			return err
		}},
		{"ListTasks by initiative", func(ctx context.Context, s *Service, i domain.Initiative, _ domain.Milestone) error {
			_, err := s.ListTasks(ctx, TaskFilter{InitiativeID: i.ID})
			return err
		}},
		{"ListTasks by milestone", func(ctx context.Context, s *Service, _ domain.Initiative, m domain.Milestone) error {
			_, err := s.ListTasks(ctx, TaskFilter{MilestoneID: m.ID})
			return err
		}},
		{"CreateDocument", func(ctx context.Context, s *Service, i domain.Initiative, _ domain.Milestone) error {
			_, err := s.CreateDocument(ctx, DocumentInput{InitiativeID: i.ID, Kind: domain.DocDesign, Title: "Doc", Body: "body"})
			return err
		}},
		{"ListDocuments", func(ctx context.Context, s *Service, i domain.Initiative, _ domain.Milestone) error {
			_, err := s.ListDocuments(ctx, DocumentFilter{InitiativeID: i.ID})
			return err
		}},
		{"Status", func(ctx context.Context, s *Service, i domain.Initiative, _ domain.Milestone) error {
			_, err := s.Status(ctx, i.ID, ListOptions{})
			return err
		}},
		{"Search", func(ctx context.Context, s *Service, i domain.Initiative, _ domain.Milestone) error {
			_, err := s.Search(ctx, SearchInput{Query: "task", InitiativeID: i.ID})
			return err
		}},
		{"CheckInitiativeWritable", func(ctx context.Context, s *Service, i domain.Initiative, _ domain.Milestone) error {
			return s.CheckInitiativeWritable(ctx, i.ID)
		}},
		{"CheckMilestoneWritable", func(ctx context.Context, s *Service, _ domain.Initiative, m domain.Milestone) error {
			return s.CheckMilestoneWritable(ctx, m.ID)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newImplicitWorld(t)
			ctx := t.Context()
			if err := tc.run(ctx, w.env.svc, w.normalI, w.normalM); err != nil {
				t.Errorf("normal parent: %v", err)
			}
			if err := tc.run(ctx, w.env.svc, w.implicitI, w.implicitM); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("implicit parent: error = %v, want store.ErrNotFound", err)
			}
		})
	}
}

func TestImplicitMilestoneIsNotADependency(t *testing.T) {
	t.Parallel()
	w := newImplicitWorld(t)
	ctx := t.Context()
	svc := w.env.svc
	_, err := svc.CreateMilestone(ctx, MilestoneInput{InitiativeID: w.normalI.ID, Title: "Dependent", Slug: "dependent", DependsOn: []int64{w.normalM.ID}})
	if err != nil {
		t.Fatalf("normal dependency: %v", err)
	}
	_, err = svc.CreateMilestone(ctx, MilestoneInput{InitiativeID: w.normalI.ID, Title: "Other", Slug: "other", DependsOn: []int64{w.implicitM.ID}})
	if !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("CreateMilestone depending on an implicit milestone: error = %v, want domain.ErrInvalid", err)
	}
	deps := []int64{w.implicitM.ID}
	if _, err := svc.UpdateMilestone(ctx, w.normalM.ID, MilestonePatch{DependsOn: &deps}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("UpdateMilestone depending on an implicit milestone: error = %v, want domain.ErrInvalid", err)
	}
}

func TestListsSkipImplicitParents(t *testing.T) {
	t.Parallel()
	for _, archived := range []bool{false, true} {
		t.Run(map[bool]string{false: "default", true: "include archived"}[archived], func(t *testing.T) {
			t.Parallel()
			w := newImplicitWorld(t)
			ctx := t.Context()
			svc := w.env.svc
			opts := ListOptions{IncludeArchived: archived}

			is, err := svc.ListInitiatives(ctx, opts)
			if err != nil {
				t.Fatal(err)
			}
			if len(is) != 1 || is[0].ID != domain.FormatID(domain.KindInitiative, w.normalI.ID) {
				t.Errorf("ListInitiatives = %+v, want only the normal initiative", is)
			}

			ms, err := svc.ListMilestones(ctx, 0, opts)
			if err != nil {
				t.Fatal(err)
			}
			if len(ms) != 1 || ms[0].ID != domain.FormatID(domain.KindMilestone, w.normalM.ID) {
				t.Errorf("ListMilestones(0) = %+v, want only the normal milestone", ms)
			}

			sv, err := svc.Status(ctx, 0, opts)
			if err != nil {
				t.Fatal(err)
			}
			if len(sv.Initiatives) != 1 || sv.Initiatives[0].ID != domain.FormatID(domain.KindInitiative, w.normalI.ID) {
				t.Fatalf("Status initiatives = %+v, want only the normal initiative", sv.Initiatives)
			}
			if got := len(sv.Initiatives[0].Milestones); got != 1 {
				t.Errorf("Status milestones = %d, want 1", got)
			}

			ts, err := svc.ListTasks(ctx, TaskFilter{IncludeArchived: archived})
			if err != nil {
				t.Fatal(err)
			}
			want := domain.FormatID(domain.KindTask, w.implicitT.ID)
			found := false
			for _, tv := range ts {
				found = found || tv.ID == want
			}
			if !found || len(ts) != 2 {
				t.Errorf("ListTasks = %d tasks, found one-off task %v; want 2 including %s", len(ts), found, want)
			}
		})
	}
}

func TestTaskOfImplicitMilestoneStillWorks(t *testing.T) {
	t.Parallel()
	w := newImplicitWorld(t)
	ctx := t.Context()
	svc := w.env.svc
	id := w.implicitT.ID

	if _, err := svc.GetTask(ctx, id); err != nil {
		t.Errorf("GetTask: %v", err)
	}
	title := "Renamed"
	if _, err := svc.UpdateTask(ctx, id, TaskPatch{Title: &title}); err != nil {
		t.Errorf("UpdateTask: %v", err)
	}
	if _, err := svc.AddTaskNote(ctx, id, domain.NoteGeneral, "a note"); err != nil {
		t.Errorf("AddTaskNote: %v", err)
	}
	desc, ac := "Do it", "It is done"
	if _, err := svc.UpdateTask(ctx, id, TaskPatch{Description: &desc, AcceptanceCriteria: &ac}); err != nil {
		t.Errorf("UpdateTask description: %v", err)
	}
	for _, to := range []domain.Status{domain.StatusTodo, domain.StatusInProgress, domain.StatusDone} {
		if _, err := svc.SetTaskStatus(ctx, id, to, "moving on"); err != nil {
			t.Errorf("SetTaskStatus %s: %v", to, err)
		}
	}
	if _, err := svc.DeleteTask(ctx, id, true); err != nil {
		t.Errorf("DeleteTask: %v", err)
	}
	if _, err := svc.GetTask(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GetTask after delete: error = %v, want store.ErrNotFound", err)
	}
}

func TestWithImplicitSeesParents(t *testing.T) {
	t.Parallel()
	w := newImplicitWorld(t)
	ctx := t.Context()
	svc := w.env.svc
	wide := svc.WithImplicit()
	title := "Renamed"

	check := func(t *testing.T, s *Service) {
		t.Helper()
		if _, err := s.GetInitiative(ctx, w.implicitI.ID); err != nil {
			t.Errorf("GetInitiative: %v", err)
		}
		if _, err := s.UpdateInitiative(ctx, w.implicitI.ID, InitiativePatch{Title: &title}); err != nil {
			t.Errorf("UpdateInitiative: %v", err)
		}
		if _, err := s.GetMilestone(ctx, w.implicitM.ID); err != nil {
			t.Errorf("GetMilestone: %v", err)
		}
		if _, err := s.UpdateMilestone(ctx, w.implicitM.ID, MilestonePatch{Title: &title}); err != nil {
			t.Errorf("UpdateMilestone: %v", err)
		}
		is, err := s.ListInitiatives(ctx, ListOptions{})
		if err != nil || len(is) != 2 {
			t.Errorf("ListInitiatives = %d, %v; want 2", len(is), err)
		}
		ms, err := s.ListMilestones(ctx, 0, ListOptions{})
		if err != nil || len(ms) != 2 {
			t.Errorf("ListMilestones(0) = %d, %v; want 2", len(ms), err)
		}
		ms, err = s.ListMilestones(ctx, w.implicitI.ID, ListOptions{})
		if err != nil || len(ms) != 1 {
			t.Errorf("ListMilestones(implicit) = %d, %v; want 1", len(ms), err)
		}
	}
	check(t, wide)

	if _, err := svc.GetInitiative(ctx, w.implicitI.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("default service GetInitiative: error = %v, want store.ErrNotFound", err)
	}
	if _, err := svc.GetMilestone(ctx, w.implicitM.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("default service GetMilestone: error = %v, want store.ErrNotFound", err)
	}
	if is, err := svc.ListInitiatives(ctx, ListOptions{}); err != nil || len(is) != 1 {
		t.Errorf("default service ListInitiatives = %d, %v; want 1", len(is), err)
	}

	err := wide.InTx(ctx, func(tx *Service) error {
		check(t, tx)
		return nil
	})
	if err != nil {
		t.Fatalf("InTx: %v", err)
	}
	err = svc.InTx(ctx, func(tx *Service) error {
		if _, err := tx.GetInitiative(ctx, w.implicitI.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("default InTx GetInitiative: error = %v, want store.ErrNotFound", err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("InTx default: %v", err)
	}
}
