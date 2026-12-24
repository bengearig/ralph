package service

import (
	"errors"
	"fmt"
	"slices"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// write runs add or update for every entry of the kind.
func (a *planApplier) write(kind planfile.Kind, add, update func(*planEntry) error) error {
	for _, e := range a.writes[kind] {
		apply := update
		if e.Action == PlanAdd {
			apply = add
		}
		if err := apply(e); err != nil {
			return e.fail(err)
		}
	}
	return nil
}

// stored returns the slug a resource had before its placeholder.
func (a *planApplier) stored(slug string) (string, bool) {
	if was, ok := a.tx.shownSlugs[slug]; ok {
		return was, true
	}
	return slug, false
}

func sameID(x, y *int64) bool {
	if x == nil || y == nil {
		return x == y
	}
	return *x == *y
}

func (a *planApplier) applyInitiatives() error {
	return a.write(planfile.KindInitiative, a.addInitiative, a.updateInitiative)
}

func (a *planApplier) addInitiative(e *planEntry) error {
	r := e.Record.(planfile.Initiative)
	if err := domain.RequireText("title", r.Title); err != nil {
		return err
	}
	parentCard, err := cleanParentCard(r.ParentCard)
	if err != nil {
		return err
	}
	sprint, err := cleanSprint(r.Sprint)
	if err != nil {
		return err
	}
	i := domain.Initiative{
		StableID: r.StableID, ProjectID: a.tx.projectID, Title: r.Title, Brief: r.Brief,
		ParentCard: parentCard, Sprint: sprint, Implicit: r.Implicit,
		CreatedAt: r.CreatedAt.Time, ArchivedAt: r.ArchivedAt.Time,
	}
	if err := a.tx.insertInitiative(a.ctx, &i, a.slugs[e.StableID]); err != nil {
		return err
	}
	a.initiatives[e.StableID] = i
	a.hidden[i.ID] = i.Implicit
	a.applied(e, a.initiativeDisplay(i))
	if i.ArchivedAt.IsZero() {
		return nil
	}
	return a.tx.record(a.ctx, event.InitiativeArchived, domain.KindInitiative, i.ID, initiativeView(i), event.Change{})
}

func (a *planApplier) updateInitiative(e *planEntry) error {
	r := e.Record.(planfile.Initiative)
	before := a.initiatives[e.StableID]
	var held bool
	before.Slug, held = a.stored(before.Slug)
	i := before
	var err error
	if e.changes("title") {
		if err := domain.RequireText("title", r.Title); err != nil {
			return err
		}
		i.Title = r.Title
	}
	if e.changes("brief") {
		i.Brief = r.Brief
	}
	if e.changes("parent_card") {
		if i.ParentCard, err = cleanParentCard(r.ParentCard); err != nil {
			return err
		}
	}
	if e.changes("sprint") {
		if i.Sprint, err = cleanSprint(r.Sprint); err != nil {
			return err
		}
	}
	if slug, ok := a.slugs[e.StableID]; ok {
		i.Slug = slug
	}
	edited := i != before
	if held || edited {
		if err := a.tx.store.UpdateInitiative(a.ctx, &i); err != nil {
			return err
		}
	}
	if !i.Implicit && (i.Title != before.Title || i.Brief != before.Brief) {
		if err := a.tx.chunk(a.ctx, initiativeItem(i)); err != nil {
			return err
		}
	}
	if e.changes("created_at") && !i.CreatedAt.Equal(r.CreatedAt.Time) {
		if err := a.tx.store.SetCreatedAt(a.ctx, domain.KindInitiative, i.ID, r.CreatedAt.Time); err != nil {
			return err
		}
		i.CreatedAt, edited = r.CreatedAt.Time, true
	}
	archiveFlipped := false
	if at := r.ArchivedAt.Time; e.changes("archived_at") && !i.ArchivedAt.Equal(at) {
		if archiveFlipped = i.ArchivedAt.IsZero() != at.IsZero(); archiveFlipped {
			action := "unarchive"
			if !at.IsZero() {
				action = "archive"
			}
			if err := a.tx.guardLoop(a.ctx, action, i.ID); err != nil {
				return err
			}
		} else {
			edited = true
		}
		if err := a.tx.store.SetInitiativeArchived(a.ctx, i.ID, at); err != nil {
			return err
		}
		i.ArchivedAt = at
	}
	a.initiatives[e.StableID] = i

	switch {
	case e.changes("implicit") && before.Implicit && !r.Implicit:
		if err := a.makeOrdinary(e.StableID); err != nil {
			return err
		}
	case e.changes("implicit") && !before.Implicit && r.Implicit:
		if err := a.makeImplicit(e.StableID); err != nil {
			return err
		}
	case edited:
		if err := a.tx.record(a.ctx, event.InitiativeUpdated, domain.KindInitiative, i.ID, initiativeView(i), renamed(before.Title, i.Title)); err != nil {
			return err
		}
	}
	i = a.initiatives[e.StableID]
	a.applied(e, a.initiativeDisplay(i))
	if !archiveFlipped {
		return nil
	}
	typ := event.InitiativeUnarchived
	if !i.ArchivedAt.IsZero() {
		typ = event.InitiativeArchived
	}
	return a.tx.record(a.ctx, typ, domain.KindInitiative, i.ID, initiativeView(i), event.Change{})
}

// milestonesOf returns the stored milestones of the initiative.
func (a *planApplier) milestonesOf(initiativeID int64) []domain.Milestone {
	var out []domain.Milestone
	for _, m := range a.milestones {
		if m.InitiativeID == initiativeID {
			out = append(out, m)
		}
	}
	return out
}

func (a *planApplier) tasksOf(milestoneID int64) []domain.Task {
	var out []domain.Task
	for _, t := range a.tasks {
		if t.MilestoneID == milestoneID {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(x, y domain.Task) int { return int(x.ID - y.ID) })
	return out
}

// makeOrdinary does what converting a one-off does; its events wait for the
// tasks to be in place.
func (a *planApplier) makeOrdinary(stableID string) error {
	i := a.initiatives[stableID]
	for _, m := range a.milestonesOf(i.ID) {
		for _, t := range a.tasksOf(m.ID) {
			if a.tx.loopGuard != nil {
				if err := a.tx.loopGuard(a.ctx, a.tx.store, "convert", domain.FormatID(domain.KindTask, t.ID), []int64{m.ID}); err != nil {
					return err
				}
			}
			a.later = append(a.later, func() error {
				_, err := a.tx.recordConversion(a.ctx, i.ID, m.ID, t.ID)
				return err
			})
		}
		if err := a.tx.chunk(a.ctx, milestoneItem(m)); err != nil {
			return err
		}
	}
	if err := a.tx.store.ClearInitiativeImplicit(a.ctx, i.ID); err != nil {
		return err
	}
	i.Implicit = false
	a.initiatives[stableID] = i
	a.hidden[i.ID], a.converted[i.ID] = false, true
	// The events of the conversion are recorded later, by recordConversion.
	return a.tx.chunk(a.ctx, initiativeItem(i))
}

// makeImplicit hides an initiative and its milestones, which to anyone
// following events are then gone.
func (a *planApplier) makeImplicit(stableID string) error {
	i := a.initiatives[stableID]
	shown := initiativeView(i)
	for _, m := range a.milestonesOf(i.ID) {
		view, err := a.tx.milestoneViewOf(a.ctx, m, !i.ArchivedAt.IsZero(), false)
		if err != nil {
			return err
		}
		view.Slug, _ = a.stored(view.Slug)
		if err := a.tx.record(a.ctx, event.MilestoneDeleted, domain.KindMilestone, m.ID, view, event.Change{}); err != nil {
			return err
		}
		if err := a.tx.store.ReplaceChunks(a.ctx, store.Owner{Kind: domain.KindMilestone, ID: m.ID}, nil); err != nil {
			return err
		}
	}
	if err := a.tx.store.SetInitiativeImplicit(a.ctx, i.ID); err != nil {
		return err
	}
	if err := a.tx.store.ReplaceChunks(a.ctx, store.Owner{Kind: domain.KindInitiative, ID: i.ID}, nil); err != nil {
		return err
	}
	if err := a.tx.record(a.ctx, event.InitiativeDeleted, domain.KindInitiative, i.ID, shown, event.Change{}); err != nil {
		return err
	}
	i.Implicit = true
	a.initiatives[stableID] = i
	a.hidden[i.ID] = true
	return nil
}

// milestoneChange is a written milestone whose event waits for the
// dependencies.
type milestoneChange struct {
	e             *planEntry
	previousTitle string
	edited        bool
}

func (a *planApplier) applyMilestones() error {
	return a.write(planfile.KindMilestone, a.addMilestone, a.updateMilestone)
}

func pullRequestOf(p planfile.PullRequest) (domain.PullRequestRecord, error) {
	rec := domain.PullRequestRecord{Provider: p.Provider, Namespace: p.Namespace, Repository: p.Repository, Number: p.Number}
	if rec.IsZero() {
		return rec, nil
	}
	return cleanPullRequest(rec)
}

func (a *planApplier) addMilestone(e *planEntry) error {
	r := e.Record.(planfile.Milestone)
	parent, err := a.initiativeRef("initiative", r.Initiative)
	if err != nil {
		return err
	}
	repo, err := a.repositoryRef(r.Repository)
	if err != nil {
		return err
	}
	if err := domain.RequireText("title", r.Title); err != nil {
		return err
	}
	pr, err := pullRequestOf(r.PullRequest)
	if err != nil {
		return err
	}
	m := domain.Milestone{
		StableID: r.StableID, InitiativeID: parent.ID, RepositoryID: repo, Title: r.Title,
		Description: r.Description, Position: r.Position, PullRequest: pr, CreatedAt: r.CreatedAt.Time,
	}
	if err := a.tx.insertMilestone(a.ctx, &m, a.slugs[e.StableID], parent.Implicit); err != nil {
		return err
	}
	if at := r.MergedAt.Time; !at.IsZero() {
		if err := a.tx.store.SetMilestoneMerged(a.ctx, m.ID, at); err != nil {
			return err
		}
		m.MergedAt = at
		a.recordLater(func() error { return a.tx.recordMerged(a.ctx, m.ID) })
	}
	if !pr.IsZero() {
		a.recordLater(func() error { return a.tx.recordPullRequest(a.ctx, event.PullRequestRecorded, m.ID) })
	}
	a.milestones[e.StableID] = m
	a.milestoneChanges = append(a.milestoneChanges, &milestoneChange{e: e})
	a.applied(e, a.milestoneDisplay(m))
	// milestone.created is recorded with the dependencies.
	return nil
}

func (a *planApplier) recordLater(record func() error) { a.later = append(a.later, record) }

func (a *planApplier) updateMilestone(e *planEntry) error {
	r := e.Record.(planfile.Milestone)
	before := a.milestones[e.StableID]
	var held bool
	before.Slug, held = a.stored(before.Slug)
	m := before
	if e.changes("initiative") {
		parent, err := a.initiativeRef("initiative", r.Initiative)
		if err != nil {
			return err
		}
		m.InitiativeID = parent.ID
	}
	if e.changes("repository") {
		repo, err := a.repositoryRef(r.Repository)
		if err != nil {
			return err
		}
		m.RepositoryID = repo
	}
	if e.changes("title") {
		if err := domain.RequireText("title", r.Title); err != nil {
			return err
		}
		m.Title = r.Title
	}
	if e.changes("description") {
		m.Description = r.Description
	}
	if e.changes("position") {
		m.Position = r.Position
	}
	if slug, ok := a.slugs[e.StableID]; ok {
		m.Slug = slug
	}
	moved := m.InitiativeID != before.InitiativeID
	text := m.Title != before.Title || m.Description != before.Description
	edited := moved || text || m.Slug != before.Slug || m.Position != before.Position ||
		!sameID(m.RepositoryID, before.RepositoryID)
	if moved {
		if err := a.tx.store.SetMilestoneInitiative(a.ctx, m.ID, m.InitiativeID); err != nil {
			return err
		}
	}
	if held || edited {
		if err := a.tx.store.UpdateMilestone(a.ctx, &m); err != nil {
			return err
		}
	}
	if e.changes("created_at") && !m.CreatedAt.Equal(r.CreatedAt.Time) {
		if err := a.tx.store.SetCreatedAt(a.ctx, domain.KindMilestone, m.ID, r.CreatedAt.Time); err != nil {
			return err
		}
		m.CreatedAt, edited = r.CreatedAt.Time, true
	}
	if e.changes("pull_request") {
		pr, err := pullRequestOf(r.PullRequest)
		if err != nil {
			return err
		}
		if pr != m.PullRequest {
			if err := a.tx.store.SetMilestonePullRequest(a.ctx, m.ID, pr); err != nil {
				return err
			}
			m.PullRequest = pr
			typ := event.PullRequestRecorded
			if pr.IsZero() {
				typ = event.PullRequestCleared
			}
			a.recordLater(func() error { return a.tx.recordPullRequest(a.ctx, typ, m.ID) })
		}
	}
	if at := r.MergedAt.Time; e.changes("merged_at") && !m.MergedAt.Equal(at) {
		if m.MergedAt.IsZero() {
			if err := a.tx.store.SetMilestoneMerged(a.ctx, m.ID, at); err != nil {
				return err
			}
			a.recordLater(func() error { return a.tx.recordMerged(a.ctx, m.ID) })
		} else {
			if err := a.tx.store.ReplaceMilestoneMerged(a.ctx, m.ID, at); err != nil {
				return err
			}
			edited = true
		}
		m.MergedAt = at
	}
	a.milestones[e.StableID] = m
	parent, err := a.tx.loadInitiative(a.ctx, m.InitiativeID)
	if err != nil {
		return err
	}
	if !parent.Implicit && (text || moved) {
		if err := a.tx.chunk(a.ctx, milestoneItem(m)); err != nil {
			return err
		}
	}
	if moved {
		for _, t := range a.tasksOf(m.ID) {
			if err := a.tx.chunk(a.ctx, taskItem(t, m.InitiativeID)); err != nil {
				return err
			}
		}
	}
	a.milestoneChanges = append(a.milestoneChanges, &milestoneChange{e: e, previousTitle: before.Title, edited: edited})
	a.applied(e, a.milestoneDisplay(m))
	// milestone.updated is recorded with the dependencies.
	return nil
}

// applyDependencies writes the final dependency sets as one graph: the edges
// that go are removed first, so that reversing one is not a cycle.
func (a *planApplier) applyDependencies() error {
	type set struct {
		change      *milestoneChange
		id          int64
		from, final []int64
	}
	var sets []set
	for _, c := range a.milestoneChanges {
		if !c.e.changes("depends_on") {
			continue
		}
		var final []int64
		for _, sid := range c.e.Record.(planfile.Milestone).DependsOn {
			dep, err := a.milestoneRef("depends_on", sid)
			if err != nil {
				return c.e.fail(err)
			}
			if a.hidden[dep.InitiativeID] {
				return c.e.fail(fmt.Errorf("%w: depends_on names a milestone that cannot be depended on", domain.ErrInvalid))
			}
			final = append(final, dep.ID)
		}
		id := a.milestones[c.e.StableID].ID
		from := a.dependencies[id]
		slices.Sort(final)
		if !slices.Equal(from, final) {
			sets = append(sets, set{change: c, id: id, from: from, final: final})
		}
	}
	for _, s := range sets {
		keep := slices.DeleteFunc(slices.Clone(s.from), func(id int64) bool { return !slices.Contains(s.final, id) })
		if len(keep) == len(s.from) {
			continue
		}
		if err := a.tx.store.SetMilestoneDependencies(a.ctx, s.id, keep); err != nil {
			return s.change.e.fail(err)
		}
	}
	for _, s := range sets {
		if err := a.plain.setDependencies(a.ctx, s.id, s.final); err != nil {
			return s.change.e.fail(err)
		}
		s.change.edited = true
	}
	for _, c := range a.milestoneChanges {
		var err error
		switch {
		case c.e.Action == PlanAdd:
			err = a.recordMilestone(event.MilestoneCreated, c.e.StableID, "")
		case c.edited && !a.converted[a.milestones[c.e.StableID].InitiativeID]:
			err = a.recordMilestone(event.MilestoneUpdated, c.e.StableID, c.previousTitle)
		}
		if err != nil {
			return c.e.fail(err)
		}
	}
	return nil
}

func (a *planApplier) recordMilestone(typ event.Type, stableID, previousTitle string) error {
	m := a.milestones[stableID]
	parent, err := a.tx.loadInitiative(a.ctx, m.InitiativeID)
	if err != nil {
		return err
	}
	view, err := a.tx.milestoneViewOf(a.ctx, m, !parent.ArchivedAt.IsZero(), parent.Implicit)
	if err != nil {
		return err
	}
	var change event.Change
	if previousTitle != "" {
		change = renamed(previousTitle, m.Title)
	}
	return a.tx.record(a.ctx, typ, domain.KindMilestone, m.ID, view, change)
}

func (a *planApplier) applyTasks() error {
	return a.write(planfile.KindTask, a.addTask, a.updateTask)
}

func (a *planApplier) addTask(e *planEntry) error {
	r := e.Record.(planfile.Task)
	m, err := a.milestoneRef("milestone", r.Milestone)
	if err != nil {
		return err
	}
	parent, err := a.tx.loadInitiative(a.ctx, m.InitiativeID)
	if err != nil {
		return err
	}
	if err := domain.RequireText("title", r.Title); err != nil {
		return err
	}
	t := domain.Task{
		StableID: r.StableID, MilestoneID: m.ID, Title: r.Title, Description: r.Description,
		AcceptanceCriteria: r.AcceptanceCriteria, Status: r.Status, Position: r.Position,
		FailureCount: r.FailureCount, BlockedReason: r.BlockedReason, CreatedAt: r.CreatedAt.Time,
	}
	if _, err := a.tx.insertTask(a.ctx, &t, parent); err != nil {
		return err
	}
	a.tasks[e.StableID] = t
	a.applied(e, domain.FormatID(domain.KindTask, t.ID))
	return nil
}

func (a *planApplier) updateTask(e *planEntry) error {
	r := e.Record.(planfile.Task)
	before := a.tasks[e.StableID]
	t := before
	if e.changes("milestone") {
		m, err := a.milestoneRef("milestone", r.Milestone)
		if err != nil {
			return err
		}
		t.MilestoneID = m.ID
	}
	if e.changes("title") {
		if err := domain.RequireText("title", r.Title); err != nil {
			return err
		}
		t.Title = r.Title
	}
	if e.changes("description") {
		t.Description = r.Description
	}
	if e.changes("acceptance_criteria") {
		t.AcceptanceCriteria = r.AcceptanceCriteria
	}
	if e.changes("status") {
		t.Status = r.Status
	}
	if e.changes("position") {
		t.Position = r.Position
	}
	if e.changes("failure_count") {
		t.FailureCount = r.FailureCount
	}
	if e.changes("blocked_reason") {
		t.BlockedReason = r.BlockedReason
	}
	blanked := t.Description == "" && before.Description != "" ||
		t.AcceptanceCriteria == "" && before.AcceptanceCriteria != ""
	if blanked && slices.Contains([]domain.Status{domain.StatusTodo, domain.StatusInProgress, domain.StatusBlocked}, t.Status) {
		return fmt.Errorf("%w: a %s task needs a description and acceptance criteria", domain.ErrInvalid, t.Status)
	}

	moved := t.MilestoneID != before.MilestoneID
	text := t.Title != before.Title || t.Description != before.Description || t.AcceptanceCriteria != before.AcceptanceCriteria
	statusChanged := t.Status != before.Status
	edited := moved || text || t.Position != before.Position ||
		!statusChanged && (t.FailureCount != before.FailureCount || t.BlockedReason != before.BlockedReason)
	statusBefore, err := a.tx.derivedStatus(a.ctx, t.MilestoneID)
	if err != nil {
		return err
	}
	var leftStatusBefore string
	if moved {
		if leftStatusBefore, err = a.tx.derivedStatus(a.ctx, before.MilestoneID); err != nil {
			return err
		}
		if err := a.tx.store.SetTaskMilestone(a.ctx, t.ID, t.MilestoneID); err != nil {
			return err
		}
	}
	if t != before {
		if err := a.tx.store.UpdateTask(a.ctx, &t); err != nil {
			return err
		}
	}
	if e.changes("created_at") && !t.CreatedAt.Equal(r.CreatedAt.Time) {
		if err := a.tx.store.SetCreatedAt(a.ctx, domain.KindTask, t.ID, r.CreatedAt.Time); err != nil {
			return err
		}
		t.CreatedAt, edited = r.CreatedAt.Time, true
	}
	a.tasks[e.StableID] = t
	_, parent, err := a.tx.loadMilestone(a.ctx, t.MilestoneID)
	if err != nil {
		return err
	}
	if text || moved {
		if err := a.tx.chunk(a.ctx, taskItem(t, parent.ID)); err != nil {
			return err
		}
	}
	if edited {
		if _, err := a.tx.recordTaskUpdated(a.ctx, t, parent, before.Title); err != nil {
			return err
		}
	}
	if statusChanged {
		if _, err := a.tx.recordTaskStatus(a.ctx, t.ID, before.Status, t.Status); err != nil {
			return err
		}
	}
	a.applied(e, domain.FormatID(domain.KindTask, t.ID))
	if moved {
		if err := a.tx.recordMilestoneStatus(a.ctx, before.MilestoneID, leftStatusBefore); err != nil {
			return err
		}
	}
	return a.tx.recordMilestoneStatus(a.ctx, t.MilestoneID, statusBefore)
}

func (a *planApplier) applyNotes() error {
	return a.write(planfile.KindNote, a.addNote, a.updateNote)
}

func (a *planApplier) addNote(e *planEntry) error {
	r := e.Record.(planfile.Note)
	t, err := a.taskRef("task", r.Task)
	if err != nil {
		return err
	}
	n := domain.TaskNote{StableID: r.StableID, TaskID: t.ID, Kind: r.NoteKind, Body: r.Text, CreatedAt: r.CreatedAt.Time}
	if err := a.tx.store.AddTaskNote(a.ctx, &n); err != nil {
		return err
	}
	a.notes[e.StableID] = n
	a.applied(e, domain.FormatID(domain.KindNote, n.ID))
	return nil
}

func (a *planApplier) updateNote(e *planEntry) error {
	r := e.Record.(planfile.Note)
	before := a.notes[e.StableID]
	n := before
	if e.changes("task") {
		t, err := a.taskRef("task", r.Task)
		if err != nil {
			return err
		}
		n.TaskID = t.ID
	}
	if e.changes("kind") {
		n.Kind = r.NoteKind
	}
	if e.changes("text") {
		n.Body = r.Text
	}
	if n != before {
		if err := a.tx.store.UpdateTaskNote(a.ctx, &n); err != nil {
			return err
		}
	}
	if e.changes("created_at") && !n.CreatedAt.Equal(r.CreatedAt.Time) {
		if err := a.tx.store.SetCreatedAt(a.ctx, domain.KindNote, n.ID, r.CreatedAt.Time); err != nil {
			return err
		}
		n.CreatedAt = r.CreatedAt.Time
	}
	a.notes[e.StableID] = n
	a.applied(e, domain.FormatID(domain.KindNote, n.ID))
	return nil
}

func (a *planApplier) applyDocuments() error {
	return a.write(planfile.KindDocument, a.addDocument, a.updateDocument)
}

func checkDocKind(k domain.DocKind) error {
	parsed, err := domain.ParseDocKind(string(k))
	if err == nil && parsed != k {
		err = fmt.Errorf("%w: unknown document kind %q", domain.ErrInvalid, k)
	}
	return err
}

func (a *planApplier) addDocument(e *planEntry) error {
	r := e.Record.(planfile.Document)
	initiative, err := a.optionalInitiativeRef("initiative", r.Initiative)
	if err != nil {
		return err
	}
	origin, err := a.optionalInitiativeRef("origin_initiative", r.OriginInitiative)
	if err != nil {
		return err
	}
	if err := errors.Join(domain.RequireText("title", r.Title), checkDocKind(r.DocKind)); err != nil {
		return err
	}
	d := domain.Document{
		StableID: r.StableID, ProjectID: a.tx.projectID, InitiativeID: initiative, OriginInitiativeID: origin,
		Kind: r.DocKind, Title: r.Title, Body: r.Body, CreatedAt: r.CreatedAt.Time, ArchivedAt: r.ArchivedAt.Time,
	}
	view, err := a.tx.insertDocument(a.ctx, &d, a.slugs[e.StableID])
	if err != nil {
		return err
	}
	a.documents[e.StableID] = d
	a.applied(e, view.ID)
	if d.ArchivedAt.IsZero() {
		return nil
	}
	return a.tx.record(a.ctx, event.DocumentArchived, domain.KindDocument, d.ID, view, event.Change{})
}

func (a *planApplier) updateDocument(e *planEntry) error {
	r := e.Record.(planfile.Document)
	before := a.documents[e.StableID]
	var held bool
	before.Slug, held = a.stored(before.Slug)
	d := before
	var err error
	if e.changes("initiative") {
		if d.InitiativeID, err = a.optionalInitiativeRef("initiative", r.Initiative); err != nil {
			return err
		}
	}
	if e.changes("origin_initiative") {
		if d.OriginInitiativeID, err = a.optionalInitiativeRef("origin_initiative", r.OriginInitiative); err != nil {
			return err
		}
	}
	if e.changes("kind") {
		if err := checkDocKind(r.DocKind); err != nil {
			return err
		}
		d.Kind = r.DocKind
	}
	if e.changes("title") {
		if err := domain.RequireText("title", r.Title); err != nil {
			return err
		}
		d.Title = r.Title
	}
	if e.changes("body") {
		d.Body = r.Body
	}
	if slug, ok := a.slugs[e.StableID]; ok {
		d.Slug = slug
	}
	rescoped := !sameID(d.InitiativeID, before.InitiativeID) || !sameID(d.OriginInitiativeID, before.OriginInitiativeID)
	text := d.Title != before.Title || d.Body != before.Body
	edited := rescoped || text || d.Kind != before.Kind || d.Slug != before.Slug
	if rescoped {
		if err := a.tx.store.SetDocumentScope(a.ctx, d.ID, d.InitiativeID, d.OriginInitiativeID, d.Slug); err != nil {
			return err
		}
	}
	if held || edited {
		if err := a.tx.store.UpdateDocument(a.ctx, &d); err != nil {
			return err
		}
	}
	if e.changes("created_at") && !d.CreatedAt.Equal(r.CreatedAt.Time) {
		if err := a.tx.store.SetCreatedAt(a.ctx, domain.KindDocument, d.ID, r.CreatedAt.Time); err != nil {
			return err
		}
		d.CreatedAt, edited = r.CreatedAt.Time, true
	}
	archiveFlipped := false
	if at := r.ArchivedAt.Time; e.changes("archived_at") && !d.ArchivedAt.Equal(at) {
		if archiveFlipped = d.ArchivedAt.IsZero() != at.IsZero(); !archiveFlipped {
			edited = true
		}
		if err := a.tx.store.SetDocumentArchived(a.ctx, d.ID, at); err != nil {
			return err
		}
		d.ArchivedAt = at
	}
	a.documents[e.StableID] = d
	if text || rescoped {
		if err := a.tx.chunk(a.ctx, documentItem(d)); err != nil {
			return err
		}
	}
	a.applied(e, domain.FormatID(domain.KindDocument, d.ID))
	if edited {
		if err := a.recordDocument(event.DocumentUpdated, d, before.Title); err != nil {
			return err
		}
	}
	if !archiveFlipped {
		return nil
	}
	typ := event.DocumentUnarchived
	if !d.ArchivedAt.IsZero() {
		typ = event.DocumentArchived
	}
	return a.recordDocument(typ, d, "")
}

func (a *planApplier) recordDocument(typ event.Type, d domain.Document, previousTitle string) error {
	view, err := a.tx.documentViewOf(a.ctx, d)
	if err != nil {
		return err
	}
	var change event.Change
	if previousTitle != "" {
		change = renamed(previousTitle, d.Title)
	}
	return a.tx.record(a.ctx, typ, domain.KindDocument, d.ID, view, change)
}

func (a *planApplier) applySources() error {
	return a.write(planfile.KindSource, a.addSource, a.updateSource)
}

func (a *planApplier) addSource(e *planEntry) error {
	r := e.Record.(planfile.Source)
	i, err := a.initiativeRef("initiative", r.Initiative)
	if err != nil {
		return err
	}
	_, err = a.tx.createSource(a.ctx, domain.InitiativeSource{
		InitiativeID: i.ID, Provider: r.Provider, Namespace: r.Namespace, Repository: r.Repository,
		IssueNumber: r.IssueNumber, URL: r.URL, SnapshotHash: r.SnapshotHash, Revision: r.Revision,
		CheckedAt: r.CheckedAt.Time, DriftFlaggedAt: r.DriftFlaggedAt.Time, CreatedAt: r.CreatedAt.Time,
	})
	if err != nil {
		return err
	}
	a.applied(e, "")
	return nil
}

func (a *planApplier) updateSource(e *planEntry) error {
	r := e.Record.(planfile.Source)
	i, err := a.initiativeRef("initiative", r.Initiative)
	if err != nil {
		return err
	}
	before, err := a.tx.store.GetInitiativeSource(a.ctx, i.ID)
	if err != nil {
		return err
	}
	src := before
	set := func(field string, apply func()) {
		if e.changes(field) {
			apply()
		}
	}
	set("provider", func() { src.Provider = r.Provider })
	set("namespace", func() { src.Namespace = r.Namespace })
	set("repository", func() { src.Repository = r.Repository })
	set("issue_number", func() { src.IssueNumber = r.IssueNumber })
	set("url", func() { src.URL = r.URL })
	set("snapshot_hash", func() { src.SnapshotHash = r.SnapshotHash })
	set("revision", func() { src.Revision = r.Revision })
	checked := before.CheckedAt
	set("checked_at", func() { checked = r.CheckedAt.Time })
	flagged := before.DriftFlaggedAt
	set("drift_flagged_at", func() { flagged = r.DriftFlaggedAt.Time })
	if at := r.CreatedAt.Time; e.changes("created_at") && !src.CreatedAt.Equal(at) {
		if err := a.tx.store.SetInitiativeSourceCreatedAt(a.ctx, i.ID, at); err != nil {
			return err
		}
		src.CreatedAt = at
	}
	reviewed := src.Provider != before.Provider || src.Namespace != before.Namespace ||
		src.Repository != before.Repository || src.IssueNumber != before.IssueNumber || src.URL != before.URL ||
		src.SnapshotHash != before.SnapshotHash || src.Revision != before.Revision || !flagged.Equal(before.DriftFlaggedAt)
	checkedChanged := !checked.Equal(before.CheckedAt)
	src.CheckedAt, src.DriftFlaggedAt = checked, flagged
	a.applied(e, "")
	switch {
	case reviewed:
		_, err = a.tx.saveSource(a.ctx, src)
	case checkedChanged:
		// As for a drift check, a new check time alone is not an event.
		err = a.tx.store.UpdateInitiativeSource(a.ctx, &src)
	}
	return err
}

func (a *planApplier) applyCards() error {
	return a.write(planfile.KindCard, a.saveCard, a.saveCard)
}

// cardOwner returns the local ID of the card's resource, if there is one.
func (a *planApplier) cardOwner(kind, stableID string) (domain.Kind, int64, bool) {
	var id int64
	var ok bool
	switch domain.Kind(kind) {
	case domain.KindInitiative:
		var i domain.Initiative
		i, ok = a.initiatives[stableID]
		id = i.ID
	case domain.KindMilestone:
		var m domain.Milestone
		m, ok = a.milestones[stableID]
		id = m.ID
	case domain.KindTask:
		var t domain.Task
		t, ok = a.tasks[stableID]
		id = t.ID
	}
	return domain.Kind(kind), id, ok
}

func (a *planApplier) saveCard(e *planEntry) error {
	r := e.Record.(planfile.Card)
	kind, id, ok := a.cardOwner(r.CardKind, r.Owner)
	if !ok {
		return nil
	}
	rec := taskmanager.Record{Kind: kind, EntityID: id, Provider: r.Provider, Key: r.CardKey, URL: r.URL, ParentKey: r.ParentKey}
	if e.Action == PlanUpdate {
		cur, err := a.tx.store.GetCard(a.ctx, kind, id, r.Provider)
		switch {
		case errors.Is(err, store.ErrNotFound):
		case err != nil:
			return err
		default:
			if !e.changes("card_key") {
				rec.Key = cur.Key
			}
			if !e.changes("url") {
				rec.URL = cur.URL
			}
			if !e.changes("parent_key") {
				rec.ParentKey = cur.ParentKey
			}
		}
	}
	if err := domain.RequireText("card_key", rec.Key); err != nil {
		return err
	}
	if err := a.tx.store.SaveCard(a.ctx, rec); err != nil {
		return err
	}
	a.applied(e, "")
	return nil
}
