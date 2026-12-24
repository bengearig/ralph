package service

import (
	"context"
	"sort"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

// Status returns the progress of the project's initiatives in ascending ID
// order. A non-zero initiativeID restricts it to that initiative, which must
// be in the project (store.ErrNotFound otherwise). Archived initiatives, and
// archived documents in the document counts, are included only with
// opts.IncludeArchived.
func (s *Service) Status(ctx context.Context, initiativeID int64, opts ListOptions) (StatusView, error) {
	if initiativeID != 0 {
		if _, err := s.ownInitiative(ctx, initiativeID); err != nil {
			return StatusView{}, err
		}
	}
	exclude := !opts.IncludeArchived
	is, err := s.store.ListInitiatives(ctx, store.InitiativeFilter{ProjectID: s.projectID, ExcludeArchived: exclude, Implicit: s.implicitMode()})
	if err != nil {
		return StatusView{}, err
	}
	ms, err := s.store.ListMilestones(ctx, store.MilestoneFilter{ProjectID: s.projectID, InitiativeID: initiativeID, ExcludeArchived: exclude, Implicit: s.implicitMode()})
	if err != nil {
		return StatusView{}, err
	}
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{ProjectID: s.projectID, InitiativeID: initiativeID, ExcludeArchived: exclude, Implicit: s.implicitMode()})
	if err != nil {
		return StatusView{}, err
	}
	docs, err := s.store.ListDocuments(ctx, store.DocumentFilter{ProjectID: s.projectID, InitiativeID: initiativeID, ExcludeArchived: exclude})
	if err != nil {
		return StatusView{}, err
	}
	deps, err := s.store.ListMilestoneDependencies(ctx, s.projectID, initiativeID)
	if err != nil {
		return StatusView{}, err
	}

	tasksOf := map[int64][]domain.Task{}
	for _, t := range tasks {
		tasksOf[t.MilestoneID] = append(tasksOf[t.MilestoneID], t)
	}
	docCount := map[int64]int{}
	for _, d := range docs {
		if d.InitiativeID != nil {
			docCount[*d.InitiativeID]++
		}
	}

	view := StatusView{Initiatives: make([]InitiativeStatus, 0, len(is)), OneOffTasks: []TaskView{}}
	if initiativeID == 0 {
		oneOff, err := s.oneOffTasks(ctx, exclude)
		if err != nil {
			return StatusView{}, err
		}
		view.OneOffTasks = oneOff
	}
	index := map[int64]int{}
	archived := map[int64]bool{}
	implicit := map[int64]bool{}
	for _, i := range is {
		archived[i.ID] = !i.ArchivedAt.IsZero()
		implicit[i.ID] = i.Implicit
		if initiativeID != 0 && i.ID != initiativeID {
			continue
		}
		index[i.ID] = len(view.Initiatives)
		view.Initiatives = append(view.Initiatives, InitiativeStatus{
			ID:         domain.FormatID(domain.KindInitiative, i.ID),
			Title:      i.Title,
			TaskCounts: map[string]int{},
			Milestones: []MilestoneView{},
			Documents:  docCount[i.ID],
		})
	}
	for _, m := range ms {
		pos, ok := index[m.InitiativeID]
		if !ok {
			continue
		}
		mt := tasksOf[m.ID]
		v := milestoneView(m, mt, archived[m.InitiativeID], implicit[m.InitiativeID])
		if v.Repository, err = s.repositoryName(ctx, m.RepositoryID); err != nil {
			return StatusView{}, err
		}
		v.DependsOn = formatDependsOn(deps[m.ID])
		st := &view.Initiatives[pos]
		st.Milestones = append(st.Milestones, v)
		for status, n := range v.TaskCounts {
			st.TaskCounts[status] += n
		}
	}
	return view, nil
}

// ListOneOffTasks returns the one-off tasks, without notes, in ID order. Those
// of archived initiatives are listed only with opts.IncludeArchived.
func (s *Service) ListOneOffTasks(ctx context.Context, opts ListOptions) ([]TaskView, error) {
	views, err := s.oneOffTasks(ctx, !opts.IncludeArchived)
	if err != nil {
		return nil, err
	}
	cards := s.newCardReader(true)
	for i := range views {
		id, err := domain.ParseID(domain.KindTask, views[i].ID)
		if err != nil {
			return nil, err
		}
		if views[i].Card, err = cards.view(ctx, domain.KindTask, id); err != nil {
			return nil, err
		}
	}
	return views, nil
}

// oneOffTasks lists the one-off tasks, without notes, in ID order.
func (s *Service) oneOffTasks(ctx context.Context, excludeArchived bool) ([]TaskView, error) {
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{ProjectID: s.projectID, ExcludeArchived: excludeArchived, Implicit: store.ImplicitOnly})
	if err != nil {
		return nil, err
	}
	archived, err := s.archivedMilestones(ctx)
	if err != nil {
		return nil, err
	}
	sort.Slice(tasks, func(a, b int) bool { return tasks[a].ID < tasks[b].ID })
	views := make([]TaskView, 0, len(tasks))
	for _, t := range tasks {
		v := taskView(t, nil, archived[t.MilestoneID], true)
		if err := s.fillOneOff(ctx, &v, t); err != nil {
			return nil, err
		}
		views = append(views, v)
	}
	return views, nil
}
