package service

import (
	"errors"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/store"
)

// hiddenRefusal is the reason given for a one-off's hidden resources, whose own
// guards would name them.
const hiddenRefusal = "the one-off task it holds was not deleted"

// refusal reports whether a delete guard, and not a failure, stopped a delete.
func refusal(err error) bool {
	var guard guardRefusal
	return errors.Is(err, ErrNeedsForce) || errors.As(err, &guard)
}

func gone(err error) (bool, error) {
	if errors.Is(err, store.ErrNotFound) {
		return true, nil
	}
	return false, err
}

// deleteGuarded deletes through the guards of a delete without force, and
// returns the guard's message when one refuses.
func (a *planApplier) deleteGuarded(kind domain.Kind, id int64) (string, error) {
	_, err := a.tx.checkDelete(a.ctx, kind, id, false)
	switch {
	case refusal(err):
		return err.Error(), nil
	case err != nil:
		return "", err
	}
	return "", a.tx.deleteRow(a.ctx, kind, id)
}

// deletion tries one delete: it returns the ID to show and, when refused, why.
type deletion func(e *planEntry) (ref, reason string, err error)

// deleteEach runs try over the deletes of the kind, again while any succeeds,
// since a delete can lift the refusal of another. It returns the refused ones.
func (a *planApplier) deleteEach(kind planfile.Kind, try deletion) ([]*planEntry, error) {
	pending := a.deletes[kind]
	for {
		var left []*planEntry
		var refused []Refusal
		for _, e := range pending {
			ref, reason, err := try(e)
			switch {
			case err != nil:
				return nil, e.fail(err)
			case reason == "":
				a.applied(e, ref)
			default:
				left = append(left, e)
				refused = append(refused, Refusal{Kind: e.Kind, StableID: e.StableID, Ref: ref, Reason: reason})
			}
		}
		if len(left) == 0 || len(left) == len(pending) {
			a.res.Refused = append(a.res.Refused, refused...)
			return left, nil
		}
		pending = left
	}
}

// applyDeletes deletes children before parents.
func (a *planApplier) applyDeletes() error {
	var refused []*planEntry
	for _, step := range []struct {
		kind planfile.Kind
		try  deletion
	}{
		{planfile.KindNote, a.deleteNote},
		{planfile.KindDocument, a.deleteDocument},
		{planfile.KindTask, a.deleteTask},
		{planfile.KindMilestone, a.deleteMilestone},
		{planfile.KindInitiative, a.deleteInitiative},
	} {
		left, err := a.deleteEach(step.kind, step.try)
		if err != nil {
			return err
		}
		refused = append(refused, left...)
	}
	if err := a.restoreSlugs(refused); err != nil {
		return err
	}
	for _, e := range a.deletes[planfile.KindSource] {
		if err := a.deleteSource(e); err != nil {
			return e.fail(err)
		}
	}
	for _, e := range a.deletes[planfile.KindCard] {
		if err := a.deleteCard(e); err != nil {
			return e.fail(err)
		}
	}
	return nil
}

// deleteNote keeps the note of a task whose own delete will be refused.
func (a *planApplier) deleteNote(e *planEntry) (string, string, error) {
	n, ok := a.notes[e.StableID]
	if !ok {
		return "", "", nil
	}
	_, err := a.tx.store.GetTaskNote(a.ctx, n.ID)
	if missing, err := gone(err); missing || err != nil {
		return "", "", err
	}
	ref := domain.FormatID(domain.KindNote, n.ID)
	for _, d := range a.deletes[planfile.KindTask] {
		if t, ok := a.tasks[d.StableID]; ok && t.ID == n.TaskID {
			_, err := a.tx.checkDelete(a.ctx, domain.KindTask, t.ID, false)
			if refusal(err) {
				return ref, err.Error(), nil
			}
			if err != nil {
				return "", "", err
			}
		}
	}
	reason, err := a.deleteGuarded(domain.KindNote, n.ID)
	return ref, reason, err
}

func (a *planApplier) deleteDocument(e *planEntry) (string, string, error) {
	d, ok := a.documents[e.StableID]
	if !ok {
		return "", "", nil
	}
	reason, err := a.deleteGuarded(domain.KindDocument, d.ID)
	return domain.FormatID(domain.KindDocument, d.ID), reason, err
}

func (a *planApplier) deleteTask(e *planEntry) (string, string, error) {
	t, ok := a.tasks[e.StableID]
	if !ok {
		return "", "", nil
	}
	reason, err := a.deleteGuarded(domain.KindTask, t.ID)
	return domain.FormatID(domain.KindTask, t.ID), reason, err
}

// deleteMilestone and deleteInitiative find a one-off's hidden resources
// already gone with its task.
func (a *planApplier) deleteMilestone(e *planEntry) (string, string, error) {
	m, ok := a.milestones[e.StableID]
	if !ok {
		return "", "", nil
	}
	_, err := a.tx.store.GetMilestone(a.ctx, m.ID)
	if missing, err := gone(err); missing || err != nil {
		return "", "", err
	}
	if !a.hidden[m.InitiativeID] {
		reason, err := a.deleteGuarded(domain.KindMilestone, m.ID)
		return a.milestoneDisplay(m), reason, err
	}
	tasks, err := a.tx.store.ListTasks(a.ctx, store.TaskFilter{ProjectID: a.tx.projectID, MilestoneID: m.ID})
	if err != nil || len(tasks) > 0 {
		return "", hiddenRefusal, err
	}
	return "", "", a.tx.deleteRow(a.ctx, domain.KindMilestone, m.ID)
}

func (a *planApplier) deleteInitiative(e *planEntry) (string, string, error) {
	i, ok := a.initiatives[e.StableID]
	if !ok {
		return "", "", nil
	}
	_, err := a.tx.store.GetInitiative(a.ctx, i.ID)
	if missing, err := gone(err); missing || err != nil {
		return "", "", err
	}
	if !a.hidden[i.ID] {
		reason, err := a.deleteGuarded(domain.KindInitiative, i.ID)
		return a.initiativeDisplay(i), reason, err
	}
	ms, err := a.tx.store.ListMilestones(a.ctx, store.MilestoneFilter{ProjectID: a.tx.projectID, InitiativeID: i.ID})
	if err != nil || len(ms) > 0 {
		return "", hiddenRefusal, err
	}
	return "", "", a.tx.deleteRow(a.ctx, domain.KindInitiative, i.ID)
}

// deleting reports whether the plan deletes the resource.
func (a *planApplier) deleting(kind planfile.Kind, stableID string) bool {
	for _, e := range a.deletes[kind] {
		if e.StableID == stableID {
			return true
		}
	}
	return false
}

// deleteSource has nothing to do for a link that went with its initiative. No
// operation removes a link from an initiative that stays.
func (a *planApplier) deleteSource(e *planEntry) error {
	i, ok := a.initiatives[e.StableID]
	if !ok {
		a.applied(e, "")
		return nil
	}
	_, err := a.tx.store.GetInitiativeSource(a.ctx, i.ID)
	missing, err := gone(err)
	switch {
	case err != nil:
		return err
	case missing:
		a.applied(e, "")
	case !a.deleting(planfile.KindInitiative, e.StableID):
		a.res.Refused = append(a.res.Refused, Refusal{
			Kind: e.Kind, StableID: e.StableID, Ref: a.initiativeDisplay(i),
			Reason: "a source link cannot be removed from its initiative",
		})
	}
	return nil
}

// deleteCard leaves the card record of a deleted resource, as a delete does,
// and of one whose delete was refused.
func (a *planApplier) deleteCard(e *planEntry) error {
	// The file key is kind-owner-provider, the owner a stable ID.
	kindName, rest, _ := strings.Cut(e.StableID, "-")
	const ownerLen = 36
	if len(rest) < ownerLen+2 || rest[ownerLen] != '-' {
		return fmt.Errorf("%w: %q is not a card key", domain.ErrInvalid, e.StableID)
	}
	owner, provider := rest[:ownerLen], rest[ownerLen+1:]
	kind, id, ok := a.cardOwner(kindName, owner)
	if !ok {
		a.applied(e, "")
		return nil
	}
	if a.deleting(planfile.Kind(kindName), owner) {
		var err error
		switch kind {
		case domain.KindInitiative:
			_, err = a.tx.store.GetInitiative(a.ctx, id)
		case domain.KindMilestone:
			_, err = a.tx.store.GetMilestone(a.ctx, id)
		case domain.KindTask:
			_, err = a.tx.store.GetTask(a.ctx, id)
		}
		missing, err := gone(err)
		if missing {
			a.applied(e, "")
		}
		return err
	}
	if err := a.tx.store.DeleteCard(a.ctx, kind, id, provider); err != nil {
		return err
	}
	a.applied(e, "")
	return nil
}
