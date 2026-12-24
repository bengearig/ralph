package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/gitnaming"
	"github.com/bengearig/ralph/internal/store"
)

// WorkRef names an initiative or milestone as branches, commit subjects and
// messages show it.
type WorkRef struct {
	ID, Slug, Title string
}

// Work is what a loop, pull request or merge command operates on: a milestone,
// or a one-off task through its hidden milestone. DisplayID is the ID to show a
// person, the task ID for a one-off.
type Work struct {
	MilestoneID, TaskID   int64
	OneOff                bool
	DisplayID             string
	Initiative, Milestone WorkRef
}

// NamingRefs returns the initiative and milestone refs branch and commit
// templates receive.
func (w Work) NamingRefs() (initiative, milestone gitnaming.Ref) {
	return gitnaming.Ref{ID: w.Initiative.ID, Slug: w.Initiative.Slug, Title: w.Initiative.Title},
		gitnaming.Ref{ID: w.Milestone.ID, Slug: w.Milestone.Slug, Title: w.Milestone.Title}
}

// ResolveWork turns "M-n" or "T-n" into the work to operate on. A hidden
// milestone is store.ErrNotFound, and a task of a real milestone is refused
// with the milestone to use instead.
func (s *Service) ResolveWork(ctx context.Context, id string) (Work, error) {
	id = strings.TrimSpace(id)
	prefix, _, _ := strings.Cut(id, "-")
	switch {
	case strings.EqualFold(prefix, domain.KindMilestone.Prefix()):
		mid, err := domain.ParseID(domain.KindMilestone, id)
		if err != nil {
			return Work{}, err
		}
		m, i, err := s.ownMilestone(ctx, mid)
		if err != nil {
			return Work{}, err
		}
		return s.workOfRows(ctx, m, i)
	case strings.EqualFold(prefix, domain.KindTask.Prefix()):
		tid, err := domain.ParseID(domain.KindTask, id)
		if err != nil {
			return Work{}, err
		}
		t, m, i, err := s.ownTask(ctx, tid)
		if err != nil {
			return Work{}, err
		}
		if !i.Implicit {
			return Work{}, fmt.Errorf("%w: %s belongs to milestone %s; use --milestone %s", domain.ErrInvalid,
				domain.FormatID(domain.KindTask, t.ID), domain.FormatID(domain.KindMilestone, m.ID), domain.FormatID(domain.KindMilestone, m.ID))
		}
		return oneOffWork(t, m), nil
	}
	return Work{}, fmt.Errorf("%w: %q is not a milestone or task ID (want M-<number> or T-<number>)", domain.ErrInvalid, id)
}

// WorkOf returns the work of a milestone ID the caller already holds. It sees
// implicit rows itself.
func (s *Service) WorkOf(ctx context.Context, milestoneID int64) (Work, error) {
	m, i, err := s.WithImplicit().ownMilestone(ctx, milestoneID)
	if err != nil {
		return Work{}, err
	}
	return s.workOfRows(ctx, m, i)
}

// WorkMilestone is GetMilestone for a milestone of any work, a one-off's hidden
// one included.
func (s *Service) WorkMilestone(ctx context.Context, id int64) (MilestoneView, error) {
	return s.WithImplicit().GetMilestone(ctx, id)
}

// WorkMilestones is ListMilestones with the hidden milestones of one-offs.
func (s *Service) WorkMilestones(ctx context.Context, initiativeID int64, opts ListOptions) ([]MilestoneView, error) {
	return s.WithImplicit().ListMilestones(ctx, initiativeID, opts)
}

// WorkTasks is ListTasks, also accepting a one-off's hidden milestone.
func (s *Service) WorkTasks(ctx context.Context, f TaskFilter) ([]TaskView, error) {
	return s.WithImplicit().ListTasks(ctx, f)
}

func (s *Service) workOfRows(ctx context.Context, m domain.Milestone, i domain.Initiative) (Work, error) {
	if !i.Implicit {
		mid := domain.FormatID(domain.KindMilestone, m.ID)
		return Work{
			MilestoneID: m.ID,
			DisplayID:   mid,
			Initiative:  WorkRef{ID: domain.FormatID(domain.KindInitiative, i.ID), Slug: i.Slug, Title: i.Title},
			Milestone:   WorkRef{ID: mid, Slug: m.Slug, Title: m.Title},
		}, nil
	}
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{ProjectID: s.projectID, MilestoneID: m.ID})
	if err != nil {
		return Work{}, err
	}
	if len(tasks) != 1 {
		return Work{}, fmt.Errorf("one-off milestone %d has %d tasks, want 1", m.ID, len(tasks))
	}
	return oneOffWork(tasks[0], m), nil
}

func oneOffWork(t domain.Task, m domain.Milestone) Work {
	tid := domain.FormatID(domain.KindTask, t.ID)
	slug := strings.ToLower(tid)
	if ts := domain.Slugify(t.Title); ts != "" {
		slug += "-" + ts
	}
	ref := WorkRef{ID: tid, Slug: slug, Title: t.Title}
	return Work{MilestoneID: m.ID, OneOff: true, TaskID: t.ID, DisplayID: tid, Initiative: ref, Milestone: ref}
}
