package service

import (
	"context"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/store"
)

func initiativeItem(i domain.Initiative) search.Item {
	return search.Item{
		Owner:        store.Owner{Kind: domain.KindInitiative, ID: i.ID},
		InitiativeID: i.ID,
		Title:        i.Title,
		Body:         i.Brief,
	}
}

func milestoneItem(m domain.Milestone) search.Item {
	return search.Item{
		Owner:        store.Owner{Kind: domain.KindMilestone, ID: m.ID},
		InitiativeID: m.InitiativeID,
		Title:        m.Title,
		Body:         m.Description,
	}
}

func taskItem(t domain.Task, initiativeID int64) search.Item {
	body := t.Description
	if t.AcceptanceCriteria != "" {
		body += "\n\n## Acceptance criteria\n\n" + t.AcceptanceCriteria
	}
	return search.Item{
		Owner:        store.Owner{Kind: domain.KindTask, ID: t.ID},
		InitiativeID: initiativeID,
		Title:        t.Title,
		Body:         body,
	}
}

func documentItem(d domain.Document) search.Item {
	var initiative int64
	if d.InitiativeID != nil {
		initiative = *d.InitiativeID
	}
	return search.Item{
		Owner:        store.Owner{Kind: domain.KindDocument, ID: d.ID},
		InitiativeID: initiative,
		Title:        d.Title,
		Body:         d.Body,
	}
}

// chunk replaces the item's chunks in the current transaction, queues the
// owner in the index inbox in the same transaction when some chunk still needs
// an embedding. The processor does the embedding.
func (s *Service) chunk(ctx context.Context, it search.Item) error {
	if s.index == nil {
		return nil
	}
	if _, err := s.index.Chunk(ctx, s.store, it); err != nil {
		return err
	}
	if s.index.Embedder != nil {
		pending, err := s.needsEmbedding(ctx, it.Owner)
		if err != nil {
			return err
		}
		if pending {
			if err := s.store.EnqueueIndex(ctx, s.projectID, it.Owner, s.now()); err != nil {
				return err
			}
		}
	}
	return nil
}

// needsEmbedding reports whether any chunk of the owner lacks an embedding by
// the index's model, which is false when the write left the chunks unchanged.
func (s *Service) needsEmbedding(ctx context.Context, o store.Owner) (bool, error) {
	chunks, err := s.store.OwnerChunks(ctx, o)
	if err != nil {
		return false, err
	}
	model := s.index.Model()
	for _, c := range chunks {
		if c.Embedding == nil || c.Model != model {
			return true, nil
		}
	}
	return false, nil
}
