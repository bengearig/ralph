package service

import (
	"context"
	"fmt"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

// ArchiveInitiative archives an initiative, making it and everything under it
// read-only. It is idempotent and refused while the loop guard refuses.
func (s *Service) ArchiveInitiative(ctx context.Context, id int64, choice DocumentChoice) (InitiativeView, error) {
	return s.setInitiativeArchived(ctx, id, true, choice)
}

// UnarchiveInitiative reverses ArchiveInitiative, under the same loop guard.
func (s *Service) UnarchiveInitiative(ctx context.Context, id int64) (InitiativeView, error) {
	return s.setInitiativeArchived(ctx, id, false, DocumentChoice{})
}

func (s *Service) setInitiativeArchived(ctx context.Context, id int64, archive bool, choice DocumentChoice) (InitiativeView, error) {
	var out InitiativeView
	err := s.InTx(ctx, func(tx *Service) error {
		i, err := tx.ownInitiative(ctx, id)
		if err != nil {
			return err
		}
		if archive != i.ArchivedAt.IsZero() {
			out = initiativeView(i)
			return nil
		}
		action := "unarchive"
		var at time.Time
		if archive {
			action, at = "archive", time.Now().UTC()
		}
		if err := tx.guardLoop(ctx, action, id); err != nil {
			return err
		}
		var promoted []string
		if archive {
			if promoted, err = tx.promoteForArchive(ctx, i, choice); err != nil {
				return err
			}
		}
		if err := tx.store.SetInitiativeArchived(ctx, id, at); err != nil {
			return err
		}
		if i, err = tx.store.GetInitiative(ctx, id); err != nil {
			return err
		}
		out = initiativeView(i)
		out.PromotedDocuments = promoted
		typ := event.InitiativeUnarchived
		if archive {
			typ = event.InitiativeArchived
		}
		return tx.record(ctx, typ, domain.KindInitiative, id, initiativeView(i), event.Change{})
	})
	return out, err
}

// guardLoop asks Options.LoopGuard, when set, whether the action may touch the
// initiative's milestones.
func (s *Service) guardLoop(ctx context.Context, action string, id int64) error {
	if s.loopGuard == nil {
		return nil
	}
	ms, err := s.store.ListMilestones(ctx, store.MilestoneFilter{ProjectID: s.projectID, InitiativeID: id})
	if err != nil {
		return err
	}
	ids := make([]int64, len(ms))
	for n, m := range ms {
		ids[n] = m.ID
	}
	return s.loopGuard(ctx, s.store, action, domain.FormatID(domain.KindInitiative, id), ids)
}

// promoteForArchive validates the choice against the initiative's candidate
// documents and promotes the chosen ones, returning their IDs.
func (s *Service) promoteForArchive(ctx context.Context, i domain.Initiative, choice DocumentChoice) ([]string, error) {
	docs, err := s.store.ListDocuments(ctx, store.DocumentFilter{ProjectID: s.projectID, InitiativeID: i.ID, ExcludeArchived: true})
	if err != nil {
		return nil, err
	}
	var candidates []domain.Document
	for _, d := range docs {
		if d.InitiativeID != nil && *d.InitiativeID == i.ID && d.ArchivedAt.IsZero() {
			candidates = append(candidates, d)
		}
	}
	if len(candidates) > 0 && !choice.chosen() {
		return nil, newDocumentChoiceError(i, candidates)
	}
	byID := make(map[int64]domain.Document, len(candidates))
	for _, d := range candidates {
		byID[d.ID] = d
	}
	var pick []domain.Document
	switch {
	case choice.All:
		pick = candidates
	case len(choice.IDs) > 0:
		seen := map[int64]bool{}
		for _, id := range choice.IDs {
			d, ok := byID[id]
			if !ok {
				return nil, fmt.Errorf("%w: %s is not an initiative-scoped, unarchived document of %s",
					domain.ErrInvalid, domain.FormatID(domain.KindDocument, id), domain.FormatID(domain.KindInitiative, i.ID))
			}
			if !seen[id] {
				seen[id] = true
				pick = append(pick, d)
			}
		}
	}
	var promoted []string
	for _, d := range pick {
		what := domain.FormatID(domain.KindDocument, d.ID)
		if err := s.requireFreeDocumentSlug(ctx, d, nil, d.Slug); err != nil {
			return nil, fmt.Errorf("%w: cannot promote %s: another project-wide document already uses the slug %q; promote %s on its own with a new slug, then archive again",
				store.ErrConflict, what, d.Slug, what)
		}
		if _, err := s.PromoteDocument(ctx, d.ID, ""); err != nil {
			return nil, err
		}
		promoted = append(promoted, what)
	}
	return promoted, nil
}

// ArchiveDocument archives a document. It is idempotent.
func (s *Service) ArchiveDocument(ctx context.Context, id int64) (DocumentView, error) {
	return s.setDocumentArchived(ctx, id, true)
}

// UnarchiveDocument clears a document's own archive flag. A document in an
// archived initiative stays effectively archived, and its view says so.
func (s *Service) UnarchiveDocument(ctx context.Context, id int64) (DocumentView, error) {
	return s.setDocumentArchived(ctx, id, false)
}

func (s *Service) setDocumentArchived(ctx context.Context, id int64, archive bool) (DocumentView, error) {
	var out DocumentView
	err := s.InTx(ctx, func(tx *Service) error {
		d, err := tx.ownDocument(ctx, id)
		if err != nil {
			return err
		}
		changed := archive == d.ArchivedAt.IsZero()
		if changed {
			var at time.Time
			if archive {
				at = time.Now().UTC()
			}
			if err := tx.store.SetDocumentArchived(ctx, id, at); err != nil {
				return err
			}
			if d, err = tx.store.GetDocument(ctx, id); err != nil {
				return err
			}
		}
		if out, err = tx.documentViewOf(ctx, d); err != nil || !changed {
			return err
		}
		typ := event.DocumentUnarchived
		if archive {
			typ = event.DocumentArchived
		}
		return tx.record(ctx, typ, domain.KindDocument, id, out, event.Change{})
	})
	return out, err
}
