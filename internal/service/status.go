package service

import (
	"context"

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

	view := StatusView{Initiatives: make([]InitiativeStatus, 0, len(is))}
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
		v.DependsOn = formatDependsOn(deps[m.ID])
		st := &view.Initiatives[pos]
		st.Milestones = append(st.Milestones, v)
		for status, n := range v.TaskCounts {
			st.TaskCounts[status] += n
		}
	}
	return view, nil
}
