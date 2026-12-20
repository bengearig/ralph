package service

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/names"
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

// embedQueue collects the owners chunked during one outermost operation.
type embedQueue struct {
	mu     sync.Mutex
	owners []store.Owner
}

func (q *embedQueue) add(o store.Owner) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, have := range q.owners {
		if have == o {
			return
		}
	}
	q.owners = append(q.owners, o)
}

// embedRetry is how long a failed embedding waits before the inbox offers it
// again.
const embedRetry = 30 * time.Second

// chunk replaces the item's chunks in the current transaction, queues the
// owner in the index inbox in the same transaction when some chunk still needs
// an embedding, and queues it for embedding once the outermost transaction
// commits.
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
	s.embeds.add(it.Owner)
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

// embedQueued embeds each queued owner after the write has committed. A failure
// never fails the write: it is logged and returned as a warning by owner.
func (s *Service) embedQueued(ctx context.Context, q *embedQueue) map[store.Owner]string {
	if s.index == nil {
		return nil
	}
	warns := map[store.Owner]string{}
	for _, o := range q.owners {
		_, err := s.index.EmbedOwner(ctx, s.store, o)
		if err == nil {
			s.settleInbox(o, s.store.CompleteIndexOwner(ctx, o))
			continue
		}
		s.log.Warn("embedding failed", "owner", domain.FormatID(o.Kind, o.ID), "err", err)
		s.settleInbox(o, s.store.FailIndexOwner(ctx, o, err.Error(), s.now().Add(embedRetry)))
		warns[o] = s.embedWarning(ctx, o, err)
	}
	return warns
}

// settleInbox logs a failure to update the owner's inbox row; the row is only
// bookkeeping, so it never fails the write.
func (s *Service) settleInbox(o store.Owner, err error) {
	if err != nil {
		s.log.Warn("updating the index inbox failed", "owner", domain.FormatID(o.Kind, o.ID), "err", err)
	}
}

func (s *Service) embedWarning(ctx context.Context, o store.Owner, cause error) string {
	stale := 0
	model := s.index.Model()
	if chunks, err := s.store.OwnerChunks(ctx, o); err == nil {
		for _, c := range chunks {
			if c.Embedding == nil || c.Model != model {
				stale++
			}
		}
	}
	return fmt.Sprintf("saved, but %d chunk(s) could not be embedded; %s search will not find them until \"%s index\" succeeds: %v",
		stale, names.Binary, names.Binary, cause)
}
