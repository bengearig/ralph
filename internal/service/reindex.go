package service

import (
	"context"
	"errors"

	"github.com/bengearig/ralph/internal/processor"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/store"
)

const reindexBatch = 32

// IndexReport summarizes a reindex.
type IndexReport struct {
	Rechunked int    `json:"rechunked"`
	Embedded  int    `json:"embedded"`
	Remaining int    `json:"remaining"`
	Mode      string `json:"mode"`
}

// Reindex embeds the project's stale chunks. With rebuild it first rewrites
// the chunks of every owner, archived ones included, which picks up chunking
// changes and repairs a damaged index. The rebuild is atomic and embeds
// nothing; a backfill error is returned with the partial report.
func (s *Service) Reindex(ctx context.Context, rebuild bool, progress func(done, total int)) (IndexReport, error) {
	if s.index == nil {
		return IndexReport{}, errors.New("search index is not configured")
	}
	var rep IndexReport
	if rebuild {
		n, err := s.rechunkAll(ctx)
		if err != nil {
			return rep, err
		}
		rep.Rechunked = n
	}
	if s.index.Embedder == nil {
		rep.Mode = search.ModeKeyword
		return rep, nil
	}
	rep.Mode = search.ModeVector
	bf, err := s.index.Backfill(ctx, s.store, s.projectID, reindexBatch, progress)
	rep.Embedded, rep.Remaining = bf.Embedded, bf.Remaining
	if err != nil {
		return rep, err
	}
	return rep, s.drainInbox(ctx)
}

// drainInbox runs one processor pass over the index inbox, ignoring waits, so
// no row remains for an owner the backfill has fully embedded.
func (s *Service) drainInbox(ctx context.Context) error {
	p, err := processor.New(processor.Options{Store: s.store, ProjectID: s.projectID, Indexer: s.index, Clock: s.now})
	if err != nil {
		return err
	}
	_, err = p.Once(ctx, processor.PassOptions{RetryNow: true})
	return err
}

func (s *Service) rechunkAll(ctx context.Context) (int, error) {
	count := 0
	err := s.store.InTx(ctx, func(tx store.Store) error {
		count = 0
		items, err := s.allItems(ctx, tx)
		if err != nil {
			return err
		}
		for _, it := range items {
			if _, err := s.index.Chunk(ctx, tx, it); err != nil {
				return err
			}
			count++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return count, nil
}

func (s *Service) allItems(ctx context.Context, st store.Store) ([]search.Item, error) {
	var items []search.Item
	inits, err := st.ListInitiatives(ctx, store.InitiativeFilter{ProjectID: s.projectID, Implicit: store.ImplicitExclude})
	if err != nil {
		return nil, err
	}
	for _, i := range inits {
		items = append(items, initiativeItem(i))
	}
	ms, err := st.ListMilestones(ctx, store.MilestoneFilter{ProjectID: s.projectID})
	if err != nil {
		return nil, err
	}
	explicit, err := st.ListMilestones(ctx, store.MilestoneFilter{ProjectID: s.projectID, Implicit: store.ImplicitExclude})
	if err != nil {
		return nil, err
	}
	initiativeOf := make(map[int64]int64, len(ms))
	for _, m := range ms {
		initiativeOf[m.ID] = m.InitiativeID
	}
	for _, m := range explicit {
		items = append(items, milestoneItem(m))
	}
	tasks, err := st.ListTasks(ctx, store.TaskFilter{ProjectID: s.projectID})
	if err != nil {
		return nil, err
	}
	for _, t := range tasks {
		items = append(items, taskItem(t, initiativeOf[t.MilestoneID]))
	}
	docs, err := st.ListDocuments(ctx, store.DocumentFilter{ProjectID: s.projectID})
	if err != nil {
		return nil, err
	}
	for _, d := range docs {
		items = append(items, documentItem(d))
	}
	return items, nil
}
