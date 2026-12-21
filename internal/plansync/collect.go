package plansync

import (
	"context"
	"errors"
	"fmt"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/store"
)

// ErrUnresolved marks a stored row that refers to a row that does not exist.
var ErrUnresolved = errors.New("unresolved reference")

// Collect returns the plan files of the project, sorted, with the ID file of
// this clone. It reads inside one read transaction. Local state is left out:
// git records, task commits, import records, events, chunks, card delivery
// state and the sync base. A card record without a key is a reservation that
// made no card, and is left out too.
func Collect(ctx context.Context, st store.Store, projectID int64) (planfile.Plan, error) {
	var plan planfile.Plan
	err := st.InTx(ctx, func(tx store.Store) error {
		storeID, err := store.StoreID(ctx, tx)
		if err != nil {
			return fmt.Errorf("this store has no identifier to name its ID file: %w", err)
		}
		c := &collector{ctx: ctx, st: tx, projectID: projectID}
		if err := c.collect(); err != nil {
			return err
		}
		if err := c.add(planfile.IDFile{Store: storeID, Entries: c.entries}, "ID file"); err != nil {
			return err
		}
		c.plan.Sort()
		plan = c.plan
		return nil
	})
	if err != nil {
		return planfile.Plan{}, err
	}
	return plan, nil
}

type collector struct {
	ctx       context.Context
	st        store.Store
	projectID int64

	plan    planfile.Plan
	entries []planfile.IDEntry

	initiatives map[int64]string
	milestones  map[int64]string
	tasks       map[int64]string
}

// collect adds the resource files and gathers the entries of the ID file.
func (c *collector) collect() error {
	steps := []func() error{
		c.initiativeFiles,
		c.milestoneFiles,
		c.taskFiles,
		c.documentFiles,
		c.sourceFiles,
		c.cardFiles,
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

func (c *collector) add(r planfile.Record, what string) error {
	if err := c.plan.Add(r); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

func (c *collector) entry(kind planfile.Kind, k domain.Kind, id int64, stableID string) {
	c.entries = append(c.entries, planfile.IDEntry{Kind: kind, Display: domain.FormatID(k, id), StableID: stableID})
}

func unresolved(what, field string, k domain.Kind, id int64) error {
	return fmt.Errorf("%w: %s refers to %s %s, which is not in the project", ErrUnresolved, what, field, domain.FormatID(k, id))
}

func (c *collector) initiativeFiles() error {
	list, err := c.st.ListInitiatives(c.ctx, store.InitiativeFilter{ProjectID: c.projectID, Implicit: store.ImplicitAny})
	if err != nil {
		return err
	}
	c.initiatives = make(map[int64]string, len(list))
	for _, i := range list {
		c.initiatives[i.ID] = i.StableID
		c.entry(planfile.KindInitiative, domain.KindInitiative, i.ID, i.StableID)
		err := c.add(planfile.Initiative{
			StableID:   i.StableID,
			Slug:       i.Slug,
			Title:      i.Title,
			ParentCard: i.ParentCard,
			Sprint:     i.Sprint,
			Implicit:   i.Implicit,
			CreatedAt:  planfile.Time{Time: i.CreatedAt},
			ArchivedAt: planfile.Time{Time: i.ArchivedAt},
			Brief:      i.Brief,
		}, domain.FormatID(domain.KindInitiative, i.ID))
		if err != nil {
			return err
		}
	}
	return nil
}

func (c *collector) milestoneFiles() error {
	repos, err := c.st.ListRepositories(c.ctx, c.projectID)
	if err != nil {
		return err
	}
	repoNames := make(map[int64]string, len(repos))
	for _, r := range repos {
		repoNames[r.ID] = r.Name
		if r.Primary {
			repoNames[r.ID] = ""
		}
	}
	list, err := c.st.ListMilestones(c.ctx, store.MilestoneFilter{ProjectID: c.projectID, Implicit: store.ImplicitAny})
	if err != nil {
		return err
	}
	deps, err := c.st.ListMilestoneDependencies(c.ctx, c.projectID, 0)
	if err != nil {
		return err
	}
	c.milestones = make(map[int64]string, len(list))
	for _, m := range list {
		c.milestones[m.ID] = m.StableID
	}
	for _, m := range list {
		what := domain.FormatID(domain.KindMilestone, m.ID)
		c.entry(planfile.KindMilestone, domain.KindMilestone, m.ID, m.StableID)
		initiative, ok := c.initiatives[m.InitiativeID]
		if !ok {
			return unresolved(what, "initiative", domain.KindInitiative, m.InitiativeID)
		}
		repo := ""
		if m.RepositoryID != nil {
			if repo, ok = repoNames[*m.RepositoryID]; !ok {
				return unresolved(what, "repository", domain.KindRepository, *m.RepositoryID)
			}
		}
		var dependsOn []string
		for _, d := range deps[m.ID] {
			stable, ok := c.milestones[d]
			if !ok {
				return unresolved(what, "dependency", domain.KindMilestone, d)
			}
			dependsOn = append(dependsOn, stable)
		}
		err := c.add(planfile.Milestone{
			StableID:   m.StableID,
			Initiative: initiative,
			Repository: repo,
			Slug:       m.Slug,
			Title:      m.Title,
			Position:   m.Position,
			DependsOn:  dependsOn,
			PullRequest: planfile.PullRequest{
				Provider:   m.PullRequest.Provider,
				Namespace:  m.PullRequest.Namespace,
				Repository: m.PullRequest.Repository,
				Number:     m.PullRequest.Number,
			},
			MergedAt:    planfile.Time{Time: m.MergedAt},
			CreatedAt:   planfile.Time{Time: m.CreatedAt},
			Description: m.Description,
		}, what)
		if err != nil {
			return err
		}
	}
	return nil
}

func (c *collector) taskFiles() error {
	list, err := c.st.ListTasks(c.ctx, store.TaskFilter{ProjectID: c.projectID, Implicit: store.ImplicitAny})
	if err != nil {
		return err
	}
	c.tasks = make(map[int64]string, len(list))
	for _, t := range list {
		c.tasks[t.ID] = t.StableID
	}
	for _, t := range list {
		what := domain.FormatID(domain.KindTask, t.ID)
		milestone, ok := c.milestones[t.MilestoneID]
		if !ok {
			return unresolved(what, "milestone", domain.KindMilestone, t.MilestoneID)
		}
		c.entry(planfile.KindTask, domain.KindTask, t.ID, t.StableID)
		err := c.add(planfile.Task{
			StableID:           t.StableID,
			Milestone:          milestone,
			Title:              t.Title,
			Status:             t.Status,
			Position:           t.Position,
			FailureCount:       t.FailureCount,
			BlockedReason:      t.BlockedReason,
			CreatedAt:          planfile.Time{Time: t.CreatedAt},
			Description:        t.Description,
			AcceptanceCriteria: t.AcceptanceCriteria,
		}, what)
		if err != nil {
			return err
		}
		notes, err := c.st.ListTaskNotes(c.ctx, t.ID)
		if err != nil {
			return err
		}
		for _, n := range notes {
			c.entry(planfile.KindNote, domain.KindNote, n.ID, n.StableID)
			err := c.add(planfile.Note{
				StableID:  n.StableID,
				Task:      t.StableID,
				NoteKind:  n.Kind,
				CreatedAt: planfile.Time{Time: n.CreatedAt},
				Text:      n.Body,
			}, domain.FormatID(domain.KindNote, n.ID))
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *collector) documentFiles() error {
	list, err := c.st.ListDocuments(c.ctx, store.DocumentFilter{ProjectID: c.projectID})
	if err != nil {
		return err
	}
	for _, d := range list {
		what := domain.FormatID(domain.KindDocument, d.ID)
		initiative, err := c.optionalInitiative(what, "initiative", d.InitiativeID)
		if err != nil {
			return err
		}
		origin, err := c.optionalInitiative(what, "origin initiative", d.OriginInitiativeID)
		if err != nil {
			return err
		}
		c.entry(planfile.KindDocument, domain.KindDocument, d.ID, d.StableID)
		err = c.add(planfile.Document{
			StableID:         d.StableID,
			Initiative:       initiative,
			OriginInitiative: origin,
			DocKind:          d.Kind,
			Slug:             d.Slug,
			Title:            d.Title,
			ArchivedAt:       planfile.Time{Time: d.ArchivedAt},
			CreatedAt:        planfile.Time{Time: d.CreatedAt},
			Body:             d.Body,
		}, what)
		if err != nil {
			return err
		}
	}
	return nil
}

func (c *collector) optionalInitiative(what, field string, id *int64) (string, error) {
	if id == nil {
		return "", nil
	}
	stable, ok := c.initiatives[*id]
	if !ok {
		return "", unresolved(what, field, domain.KindInitiative, *id)
	}
	return stable, nil
}

func (c *collector) sourceFiles() error {
	list, err := c.st.ListInitiativeSources(c.ctx, c.projectID)
	if err != nil {
		return err
	}
	for _, s := range list {
		what := "source of " + domain.FormatID(domain.KindInitiative, s.InitiativeID)
		initiative, ok := c.initiatives[s.InitiativeID]
		if !ok {
			return unresolved(what, "initiative", domain.KindInitiative, s.InitiativeID)
		}
		err := c.add(planfile.Source{
			Initiative:     initiative,
			Provider:       s.Provider,
			Namespace:      s.Namespace,
			Repository:     s.Repository,
			IssueNumber:    s.IssueNumber,
			URL:            s.URL,
			SnapshotHash:   s.SnapshotHash,
			Revision:       s.Revision,
			CheckedAt:      planfile.Time{Time: s.CheckedAt},
			DriftFlaggedAt: planfile.Time{Time: s.DriftFlaggedAt},
			CreatedAt:      planfile.Time{Time: s.CreatedAt},
		}, what)
		if err != nil {
			return err
		}
	}
	return nil
}

func (c *collector) cardFiles() error {
	list, err := c.st.ListProjectCards(c.ctx, c.projectID)
	if err != nil {
		return err
	}
	for _, r := range list {
		if r.Key == "" {
			continue
		}
		what := fmt.Sprintf("%s card of %s at %s", r.Kind, domain.FormatID(r.Kind, r.EntityID), r.Provider)
		var owners map[int64]string
		switch r.Kind {
		case domain.KindInitiative:
			owners = c.initiatives
		case domain.KindMilestone:
			owners = c.milestones
		case domain.KindTask:
			owners = c.tasks
		default:
			return fmt.Errorf("%s: cards of %s are not exported", what, r.Kind)
		}
		owner, ok := owners[r.EntityID]
		if !ok {
			return unresolved(what, "owner", r.Kind, r.EntityID)
		}
		err := c.add(planfile.Card{
			CardKind:  string(r.Kind),
			Owner:     owner,
			Provider:  r.Provider,
			CardKey:   r.Key,
			URL:       r.URL,
			ParentKey: r.ParentKey,
		}, what)
		if err != nil {
			return err
		}
	}
	return nil
}
