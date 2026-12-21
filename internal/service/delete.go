package service

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

// PreviewDelete applies every check of the matching delete and returns what it
// would remove, or the error it would refuse with, without deleting anything.
func (s *Service) PreviewDelete(ctx context.Context, kind domain.Kind, id int64, force bool) (DeleteView, error) {
	var v DeleteView
	err := s.InTx(ctx, func(tx *Service) error {
		var err error
		v, err = tx.checkDelete(ctx, kind, id, force)
		return err
	})
	if err != nil {
		return DeleteView{}, err
	}
	return v, nil
}

// DeleteInitiative deletes an initiative with its milestones, tasks, notes and
// initiative documents; without force it refuses when it has milestones or
// documents.
func (s *Service) DeleteInitiative(ctx context.Context, id int64, force bool) (DeleteView, error) {
	return s.runDelete(ctx, domain.KindInitiative, id, force)
}

// DeleteMilestone deletes a milestone with its tasks and notes; without force
// it refuses when it has tasks.
func (s *Service) DeleteMilestone(ctx context.Context, id int64, force bool) (DeleteView, error) {
	return s.runDelete(ctx, domain.KindMilestone, id, force)
}

// DeleteTask deletes a task with its notes; without force it refuses an
// IN_PROGRESS or DONE task.
func (s *Service) DeleteTask(ctx context.Context, id int64, force bool) (DeleteView, error) {
	return s.runDelete(ctx, domain.KindTask, id, force)
}

// DeleteDocument deletes one document.
func (s *Service) DeleteDocument(ctx context.Context, id int64) (DeleteView, error) {
	return s.runDelete(ctx, domain.KindDocument, id, false)
}

// DeleteNote deletes one task note.
func (s *Service) DeleteNote(ctx context.Context, id int64) (DeleteView, error) {
	return s.runDelete(ctx, domain.KindNote, id, false)
}

// runDelete checks and deletes in one transaction, so both see the same state.
func (s *Service) runDelete(ctx context.Context, kind domain.Kind, id int64, force bool) (DeleteView, error) {
	var v DeleteView
	err := s.InTx(ctx, func(tx *Service) error {
		var err error
		if v, err = tx.checkDelete(ctx, kind, id, force); err != nil {
			return err
		}
		return tx.deleteRow(ctx, kind, id)
	})
	if err != nil {
		return DeleteView{}, err
	}
	return v, nil
}

// deletedResource is the last snapshot of a resource a delete removes.
type deletedResource struct {
	typ      event.Type
	kind     domain.Kind
	id       int64
	resource any
}

func (s *Service) deleteRow(ctx context.Context, kind domain.Kind, id int64) error {
	if kind == domain.KindNote {
		return s.store.DeleteTaskNote(ctx, id)
	}
	gone, err := s.deletedResources(ctx, kind, id)
	if err != nil {
		return err
	}
	var milestoneID, oneOffInitiative int64
	var before string
	if kind == domain.KindTask {
		t, _, parent, err := s.ownTask(ctx, id)
		if err != nil {
			return err
		}
		milestoneID = t.MilestoneID
		if parent.Implicit {
			oneOffInitiative = parent.ID
		}
		if before, err = s.derivedStatus(ctx, milestoneID); err != nil {
			return err
		}
	}
	switch kind {
	case domain.KindInitiative:
		err = s.store.DeleteInitiative(ctx, id)
	case domain.KindMilestone:
		err = s.store.DeleteMilestone(ctx, id)
	case domain.KindTask:
		err = s.store.DeleteTask(ctx, id)
	case domain.KindDocument:
		err = s.store.DeleteDocument(ctx, id)
	default:
		err = fmt.Errorf("%w: cannot delete a %s", domain.ErrInvalid, kind)
	}
	if err != nil {
		return err
	}
	for _, g := range gone {
		if err := s.record(ctx, g.typ, g.kind, g.id, g.resource, event.Change{}); err != nil {
			return err
		}
	}
	if oneOffInitiative != 0 {
		return s.store.DeleteInitiative(ctx, oneOffInitiative)
	}
	if milestoneID != 0 {
		return s.recordMilestoneStatus(ctx, milestoneID, before)
	}
	return nil
}

// deletedResources snapshots what deleting the resource removes, children
// before parents: tasks, then milestones, then documents, then the resource.
func (s *Service) deletedResources(ctx context.Context, kind domain.Kind, id int64) ([]deletedResource, error) {
	var out []deletedResource
	oneOff, err := s.oneOffMilestones(ctx)
	if err != nil {
		return nil, err
	}
	addTasks := func(f store.TaskFilter) error {
		ts, err := s.store.ListTasks(ctx, f)
		if err != nil {
			return err
		}
		for _, t := range ts {
			v := taskView(t, nil, false, oneOff[t.MilestoneID])
			if v.Source, err = s.oneOffSource(ctx, t, v.OneOff); err != nil {
				return err
			}
			out = append(out, deletedResource{event.TaskDeleted, domain.KindTask, t.ID, v})
		}
		return nil
	}
	switch kind {
	case domain.KindTask:
		t, _, _, err := s.ownTask(ctx, id)
		if err != nil {
			return nil, err
		}
		v := taskView(t, nil, false, oneOff[t.MilestoneID])
		if v.Source, err = s.oneOffSource(ctx, t, v.OneOff); err != nil {
			return nil, err
		}
		out = append(out, deletedResource{event.TaskDeleted, domain.KindTask, id, v})
	case domain.KindMilestone:
		m, parent, err := s.ownMilestone(ctx, id)
		if err != nil {
			return nil, err
		}
		if err := addTasks(store.TaskFilter{ProjectID: s.projectID, MilestoneID: id}); err != nil {
			return nil, err
		}
		view, err := s.milestoneViewOf(ctx, m, false, parent.Implicit)
		if err != nil {
			return nil, err
		}
		out = append(out, deletedResource{event.MilestoneDeleted, domain.KindMilestone, id, view})
	case domain.KindDocument:
		d, err := s.ownDocument(ctx, id)
		if err != nil {
			return nil, err
		}
		view, err := s.documentViewOf(ctx, d)
		if err != nil {
			return nil, err
		}
		out = append(out, deletedResource{event.DocumentDeleted, domain.KindDocument, id, view})
	case domain.KindInitiative:
		i, err := s.ownInitiative(ctx, id)
		if err != nil {
			return nil, err
		}
		if err := addTasks(store.TaskFilter{ProjectID: s.projectID, InitiativeID: id}); err != nil {
			return nil, err
		}
		ms, err := s.store.ListMilestones(ctx, store.MilestoneFilter{ProjectID: s.projectID, InitiativeID: id})
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			view, err := s.milestoneViewOf(ctx, m, false, i.Implicit)
			if err != nil {
				return nil, err
			}
			out = append(out, deletedResource{event.MilestoneDeleted, domain.KindMilestone, m.ID, view})
		}
		docs, err := s.store.ListDocuments(ctx, store.DocumentFilter{ProjectID: s.projectID, InitiativeID: id})
		if err != nil {
			return nil, err
		}
		for _, d := range docs {
			if d.InitiativeID == nil || *d.InitiativeID != id {
				continue
			}
			view, err := s.documentViewOf(ctx, d)
			if err != nil {
				return nil, err
			}
			out = append(out, deletedResource{event.DocumentDeleted, domain.KindDocument, d.ID, view})
		}
		out = append(out, deletedResource{event.InitiativeDeleted, domain.KindInitiative, id, initiativeView(i)})
	}
	return out, nil
}

// checkDelete applies the ownership check, the loop guard, the force rules and
// the dependents rule, and returns the view of what the delete removes.
func (s *Service) checkDelete(ctx context.Context, kind domain.Kind, id int64, force bool) (DeleteView, error) {
	what := domain.FormatID(kind, id)
	var (
		counts    map[string]int
		milestone []int64
		refusal   string
	)
	switch kind {
	case domain.KindInitiative:
		if _, err := s.ownInitiative(ctx, id); err != nil {
			return DeleteView{}, err
		}
		ms, err := s.store.ListMilestones(ctx, store.MilestoneFilter{ProjectID: s.projectID, InitiativeID: id})
		if err != nil {
			return DeleteView{}, err
		}
		for _, m := range ms {
			milestone = append(milestone, m.ID)
		}
		docs, err := s.store.ListDocuments(ctx, store.DocumentFilter{ProjectID: s.projectID, InitiativeID: id})
		if err != nil {
			return DeleteView{}, err
		}
		nDocs := 0
		for _, d := range docs {
			if d.InitiativeID != nil && *d.InitiativeID == id {
				nDocs++
			}
		}
		tasks, notes, err := s.countTasks(ctx, store.TaskFilter{ProjectID: s.projectID, InitiativeID: id})
		if err != nil {
			return DeleteView{}, err
		}
		counts = map[string]int{"milestones": len(ms), "tasks": tasks, "notes": notes, "documents": nDocs}
		var parts []string
		if len(ms) > 0 {
			parts = append(parts, plural(len(ms), "milestone"))
		}
		if nDocs > 0 {
			parts = append(parts, plural(nDocs, "document"))
		}
		if len(parts) > 0 {
			refusal = fmt.Sprintf("%s has %s; pass force to delete them too", what, strings.Join(parts, " and "))
		}
	case domain.KindMilestone:
		if _, _, err := s.ownMilestone(ctx, id); err != nil {
			return DeleteView{}, err
		}
		milestone = []int64{id}
		tasks, notes, err := s.countTasks(ctx, store.TaskFilter{ProjectID: s.projectID, MilestoneID: id})
		if err != nil {
			return DeleteView{}, err
		}
		counts = map[string]int{"tasks": tasks, "notes": notes}
		if tasks > 0 {
			refusal = fmt.Sprintf("%s has %s; pass force to delete them too", what, plural(tasks, "task"))
		}
	case domain.KindTask:
		t, _, _, err := s.ownTask(ctx, id)
		if err != nil {
			return DeleteView{}, err
		}
		milestone = []int64{t.MilestoneID}
		notes, err := s.store.ListTaskNotes(ctx, id)
		if err != nil {
			return DeleteView{}, err
		}
		counts = map[string]int{"tasks": 1, "notes": len(notes)}
		if t.Status == domain.StatusInProgress || t.Status == domain.StatusDone {
			refusal = fmt.Sprintf("%s is %s; pass force to delete it", what, t.Status)
		}
	case domain.KindDocument:
		if _, err := s.ownDocument(ctx, id); err != nil {
			return DeleteView{}, err
		}
		counts = map[string]int{"documents": 1}
	case domain.KindNote:
		_, t, err := s.ownNote(ctx, id)
		if err != nil {
			return DeleteView{}, err
		}
		milestone = []int64{t.MilestoneID}
		counts = map[string]int{"notes": 1}
	default:
		return DeleteView{}, fmt.Errorf("%w: cannot delete a %s", domain.ErrInvalid, kind)
	}

	if s.loopGuard != nil {
		if err := s.loopGuard(ctx, "delete", what, milestone); err != nil {
			return DeleteView{}, guardRefusal{err}
		}
	}

	var dependents []string
	if kind == domain.KindInitiative || kind == domain.KindMilestone {
		var err error
		if dependents, err = s.deleteDependents(ctx, milestone); err != nil {
			return DeleteView{}, err
		}
	}
	if !force {
		switch {
		case refusal != "" && len(dependents) > 0:
			return DeleteView{}, fmt.Errorf("%w: %s; %s", ErrNeedsForce, refusal, strings.Join(dependents, ", "))
		case refusal != "":
			return DeleteView{}, fmt.Errorf("%w: %s", ErrNeedsForce, refusal)
		case len(dependents) > 0:
			return DeleteView{}, fmt.Errorf("%w: %s; pass force to drop these dependencies",
				ErrNeedsForce, strings.Join(dependents, ", "))
		}
	}

	deleted := map[string]int{}
	for k, n := range counts {
		if n > 0 {
			deleted[k] = n
		}
	}
	return DeleteView{ID: what, Kind: string(kind), Deleted: deleted, Dependents: dependents}, nil
}

// countTasks returns the number of tasks the filter selects and of their notes.
func (s *Service) countTasks(ctx context.Context, f store.TaskFilter) (tasks, notes int, err error) {
	ts, err := s.store.ListTasks(ctx, f)
	if err != nil {
		return 0, 0, err
	}
	for _, t := range ts {
		ns, err := s.store.ListTaskNotes(ctx, t.ID)
		if err != nil {
			return 0, 0, err
		}
		notes += len(ns)
	}
	return len(ts), notes, nil
}

// deleteDependents lists "M-5 depends on M-2" for each milestone outside the
// deleted ones that depends on one inside them.
func (s *Service) deleteDependents(ctx context.Context, deleted []int64) ([]string, error) {
	inside := map[int64]bool{}
	for _, id := range deleted {
		inside[id] = true
	}
	var out []string
	for _, id := range slices.Sorted(slices.Values(deleted)) {
		deps, err := s.store.ListDependents(ctx, id)
		if err != nil {
			return nil, err
		}
		for _, d := range slices.Sorted(slices.Values(deps)) {
			if !inside[d] {
				out = append(out, fmt.Sprintf("%s depends on %s", milestoneRef(d), milestoneRef(id)))
			}
		}
	}
	return out, nil
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
