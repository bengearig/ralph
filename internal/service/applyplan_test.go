package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

var (
	planCreated = planfile.Time{Time: time.Date(2020, 1, 2, 3, 4, 5, 6, time.UTC)}
	planLater   = planfile.Time{Time: time.Date(2021, 2, 3, 4, 5, 6, 7, time.UTC)}
)

func planSID(t *testing.T) string {
	t.Helper()
	id, err := domain.NewStableID()
	mustCreate(t, err)
	return id
}

func planInitiative(t *testing.T, slug string) planfile.Initiative {
	t.Helper()
	return planfile.Initiative{StableID: planSID(t), Slug: slug, Title: "Initiative " + slug, Brief: "brief", CreatedAt: planCreated}
}

func planMilestone(t *testing.T, initiative planfile.Initiative, slug string) planfile.Milestone {
	t.Helper()
	return planfile.Milestone{
		StableID: planSID(t), Initiative: initiative.StableID, Slug: slug, Title: "Milestone " + slug,
		Position: 1, Description: "description", CreatedAt: planCreated,
	}
}

func planTask(t *testing.T, milestone planfile.Milestone, title string) planfile.Task {
	t.Helper()
	return planfile.Task{
		StableID: planSID(t), Milestone: milestone.StableID, Title: title, Status: domain.StatusTodo, Position: 1,
		Description: "description", AcceptanceCriteria: "criteria", CreatedAt: planCreated,
	}
}

func planNote(t *testing.T, task planfile.Task) planfile.Note {
	t.Helper()
	return planfile.Note{StableID: planSID(t), Task: task.StableID, NoteKind: domain.NoteGeneral, Text: "a note", CreatedAt: planCreated}
}

func planDocument(t *testing.T, initiative, slug string) planfile.Document {
	t.Helper()
	return planfile.Document{
		StableID: planSID(t), Initiative: initiative, DocKind: domain.DocDesign, Slug: slug,
		Title: "Document " + slug, Body: "document body", CreatedAt: planCreated,
	}
}

type planFixture struct {
	initiative planfile.Initiative
	milestone  planfile.Milestone
	task       planfile.Task
	note       planfile.Note
	document   planfile.Document
	source     planfile.Source
	card       planfile.Card
}

func newPlanFixture(t *testing.T) planFixture {
	t.Helper()
	var f planFixture
	f.initiative = planInitiative(t, "planned")
	f.milestone = planMilestone(t, f.initiative, "first")
	f.task = planTask(t, f.milestone, "Planned task")
	f.note = planNote(t, f.task)
	f.document = planDocument(t, f.initiative.StableID, "design")
	f.source = planfile.Source{
		Initiative: f.initiative.StableID, Provider: "github", Namespace: "acme", Repository: "widgets",
		IssueNumber: 7, URL: "https://example.test/7", SnapshotHash: "h1", Revision: "r1",
		CheckedAt: planCreated, CreatedAt: planCreated,
	}
	f.card = planfile.Card{CardKind: "task", Owner: f.task.StableID, Provider: "jira", CardKey: "RAL-1", URL: "u", ParentKey: "RAL-0"}
	return f
}

func (f planFixture) adds() []PlanResource {
	return []PlanResource{
		addOf(f.initiative), addOf(f.milestone), addOf(f.task), addOf(f.note), addOf(f.document), addOf(f.source), addOf(f.card),
	}
}

func addOf(r planfile.Record) PlanResource {
	return PlanResource{Kind: r.Kind(), StableID: r.Key(), Action: PlanAdd, Record: r}
}

func updateOf(r planfile.Record, fields ...string) PlanResource {
	return PlanResource{Kind: r.Kind(), StableID: r.Key(), Action: PlanUpdate, Record: r, Fields: fields}
}

func allFieldsOf(r planfile.Record) PlanResource {
	var names []string
	for _, f := range planfile.Fields(r) {
		names = append(names, f.Name)
	}
	return updateOf(r, names...)
}

func deleteOf(r planfile.Record) PlanResource {
	return PlanResource{Kind: r.Kind(), StableID: r.Key(), Action: PlanDelete}
}

func mustApply(t *testing.T, svc *Service, rs ...PlanResource) PlanApplyResult {
	t.Helper()
	res, err := svc.ApplyPlan(t.Context(), PlanApply{Resources: rs})
	if err != nil {
		t.Fatalf("ApplyPlan: %v", err)
	}
	return res
}

// planState is the stored rows of a project by stable ID.
type planState struct {
	initiatives map[string]domain.Initiative
	milestones  map[string]domain.Milestone
	tasks       map[string]domain.Task
	notes       map[string]domain.TaskNote
	documents   map[string]domain.Document
}

func stateOf(t *testing.T, st store.Store, projectID int64) planState {
	t.Helper()
	ctx := t.Context()
	s := planState{
		map[string]domain.Initiative{}, map[string]domain.Milestone{}, map[string]domain.Task{},
		map[string]domain.TaskNote{}, map[string]domain.Document{},
	}
	is, err := st.ListInitiatives(ctx, store.InitiativeFilter{ProjectID: projectID})
	mustCreate(t, err)
	for _, v := range is {
		s.initiatives[v.StableID] = v
	}
	ms, err := st.ListMilestones(ctx, store.MilestoneFilter{ProjectID: projectID})
	mustCreate(t, err)
	for _, v := range ms {
		s.milestones[v.StableID] = v
	}
	ts, err := st.ListTasks(ctx, store.TaskFilter{ProjectID: projectID})
	mustCreate(t, err)
	for _, v := range ts {
		s.tasks[v.StableID] = v
		notes, err := st.ListTaskNotes(ctx, v.ID)
		mustCreate(t, err)
		for _, n := range notes {
			s.notes[n.StableID] = n
		}
	}
	ds, err := st.ListDocuments(ctx, store.DocumentFilter{ProjectID: projectID})
	mustCreate(t, err)
	for _, v := range ds {
		s.documents[v.StableID] = v
	}
	return s
}

func refOf(res PlanApplyResult, stableID string) (string, bool) {
	for _, a := range res.Applied {
		if a.StableID == stableID {
			return a.Ref, true
		}
	}
	return "", false
}

func requireNoPlaceholder(t *testing.T, es []event.Event, res PlanApplyResult) {
	t.Helper()
	for _, e := range es {
		if strings.Contains(string(e.Payload), "tmp-") {
			t.Errorf("%s shows a placeholder: %s", e.Type, e.Payload)
		}
	}
	for _, r := range res.Renamed {
		if strings.HasPrefix(r.From, "tmp-") || strings.HasPrefix(r.To, "tmp-") {
			t.Errorf("rename shows a placeholder: %+v", r)
		}
	}
}

func TestApplyPlanAddsEveryKind(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	ctx := t.Context()
	_, ms := taskMilestone(t, svc)
	readyTask(t, svc, ms, "Local")
	newDocument(t, svc, DocumentInput{Kind: domain.DocNote, Title: "Local"})
	for _, name := range []string{"main", "other"} {
		_, err := svc.AddRepository(ctx, RepositoryInput{Name: name})
		mustCreate(t, err)
	}

	f := newPlanFixture(t)
	second := planMilestone(t, f.initiative, "second")
	second.Repository, second.DependsOn = "other", []string{f.milestone.StableID}
	second.CreatedAt = planLater
	res := mustApply(t, svc, append(f.adds(), addOf(second))...)

	s := stateOf(t, st, p.ID)
	i, m, task := s.initiatives[f.initiative.StableID], s.milestones[f.milestone.StableID], s.tasks[f.task.StableID]
	n, d := s.notes[f.note.StableID], s.documents[f.document.StableID]
	for _, c := range []struct {
		stableID, want string
		created        time.Time
	}{
		{f.initiative.StableID, "I-2", i.CreatedAt},
		{f.milestone.StableID, "M-2", m.CreatedAt},
		{f.task.StableID, "T-2", task.CreatedAt},
		{f.note.StableID, "N-1", n.CreatedAt},
		{f.document.StableID, "D-2", d.CreatedAt},
	} {
		if got, ok := refOf(res, c.stableID); !ok || got != c.want {
			t.Errorf("ref = %q (applied %v), want %q", got, ok, c.want)
		}
		if !c.created.Equal(planCreated.Time) {
			t.Errorf("%s created at %v, want %v", c.want, c.created, planCreated)
		}
	}
	m2 := s.milestones[second.StableID]
	if m.InitiativeID != i.ID || task.MilestoneID != m.ID || n.TaskID != task.ID || d.InitiativeID == nil || *d.InitiativeID != i.ID {
		t.Errorf("references not resolved: %+v %+v %+v %+v", m, task, n, d)
	}
	repos, err := st.ListRepositories(ctx, p.ID)
	mustCreate(t, err)
	other := slices.IndexFunc(repos, func(r domain.Repository) bool { return r.Name == "other" })
	if m.RepositoryID != nil || m2.RepositoryID == nil || *m2.RepositoryID != repos[other].ID {
		t.Errorf("repositories = %v, %v, want other of %+v", m.RepositoryID, m2.RepositoryID, repos)
	}
	deps, err := st.ListMilestoneDependencies(ctx, p.ID, 0)
	mustCreate(t, err)
	if !slices.Equal(deps[m2.ID], []int64{m.ID}) {
		t.Errorf("dependencies = %v", deps)
	}
	src, err := st.GetInitiativeSource(ctx, i.ID)
	mustCreate(t, err)
	if src.IssueNumber != 7 || !src.CreatedAt.Equal(planCreated.Time) {
		t.Errorf("source = %+v", src)
	}
	card, err := st.GetCard(ctx, domain.KindTask, task.ID, "jira")
	mustCreate(t, err)
	want := taskmanager.Record{Kind: domain.KindTask, EntityID: task.ID, Provider: "jira", Key: "RAL-1", URL: "u", ParentKey: "RAL-0"}
	if card != want {
		t.Errorf("card = %+v, want %+v", card, want)
	}
	if len(res.Renamed) != 0 || len(res.Refused) != 0 {
		t.Errorf("result = %+v", res)
	}
}

func TestApplyPlanRecordsEvents(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	f := newPlanFixture(t)
	f.milestone.MergedAt = planLater
	f.milestone.PullRequest = planfile.PullRequest{Provider: "github", Namespace: "acme", Repository: "widgets", Number: 3}
	mustApply(t, svc, f.adds()...)
	es := eventsOf(t, st, p.ID)
	requireTypes(t, es,
		event.InitiativeCreated, event.MilestoneCreated, event.TaskCreated, event.MilestoneStatusChanged,
		event.MilestoneMerged, event.PullRequestRecorded, event.DocumentCreated, event.InitiativeSourceLinked)

	base := len(es)
	f.task.Status = domain.StatusDone
	f.milestone.PullRequest = planfile.PullRequest{}
	f.source.Revision = "r2"
	f.document.ArchivedAt = planLater
	f.initiative.ArchivedAt = planLater
	f.note.Text = "edited"
	f.card.CardKey = "RAL-2"
	mustApply(t, svc,
		updateOf(f.task, "status"), updateOf(f.milestone, "pull_request"), updateOf(f.source, "revision"),
		updateOf(f.document, "archived_at"), updateOf(f.initiative, "archived_at"), updateOf(f.note, "text"),
		updateOf(f.card, "card_key"))
	es = eventsAfter(t, st, p.ID, base)
	requireTypes(t, es,
		event.InitiativeArchived, event.TaskStatusChanged, event.MilestoneStatusChanged, event.PullRequestCleared,
		event.DocumentArchived, event.InitiativeSourceUpdated)
	if pl := decodeEvent(t, es[1]); pl.From != "TODO" || pl.To != "DONE" {
		t.Errorf("status change = %q to %q", pl.From, pl.To)
	}

	base = len(eventsOf(t, st, p.ID))
	f.source.CheckedAt = planLater
	f.document.ArchivedAt = planfile.Time{}
	f.initiative.ArchivedAt = planfile.Time{}
	f.task.Title = "Renamed"
	mustApply(t, svc,
		updateOf(f.source, "checked_at"), updateOf(f.document, "archived_at"),
		updateOf(f.initiative, "archived_at"), updateOf(f.task, "title"))
	es = eventsAfter(t, st, p.ID, base)
	requireTypes(t, es, event.InitiativeUnarchived, event.TaskUpdated, event.DocumentUnarchived)
	if pl := decodeEvent(t, es[1]); pl.PreviousTitle != "Planned task" {
		t.Errorf("previous title = %q", pl.PreviousTitle)
	}

	base = len(eventsOf(t, st, p.ID))
	mustApply(t, svc, deleteOf(f.note), deleteOf(f.document))
	requireTypes(t, eventsAfter(t, st, p.ID, base), event.DocumentDeleted)
}

func TestApplyPlanUpdateChangesOnlyNamedFields(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	ctx := t.Context()
	f := newPlanFixture(t)
	mustApply(t, svc, f.adds()...)
	s := stateOf(t, st, p.ID)
	_, err := svc.UpdateTask(ctx, s.tasks[f.task.StableID].ID, TaskPatch{Title: strPtr("Local title")})
	mustCreate(t, err)
	_, err = svc.UpdateInitiative(ctx, s.initiatives[f.initiative.StableID].ID, InitiativePatch{Title: strPtr("Local initiative")})
	mustCreate(t, err)

	f.task.Title, f.task.Description = "Incoming title", "incoming description"
	f.initiative.Title, f.initiative.Brief = "Incoming initiative", "incoming brief"
	f.document.Title, f.document.Body, f.document.Slug = "Incoming document", "incoming body", "incoming-slug"
	f.card.CardKey, f.card.URL = "RAL-9", "incoming"
	mustApply(t, svc, updateOf(f.task, "description"), updateOf(f.initiative, "brief"), updateOf(f.document, "body"), updateOf(f.card, "url"))

	s = stateOf(t, st, p.ID)
	task, i, d := s.tasks[f.task.StableID], s.initiatives[f.initiative.StableID], s.documents[f.document.StableID]
	if task.Title != "Local title" || task.Description != "incoming description" {
		t.Errorf("task = %+v", task)
	}
	if i.Title != "Local initiative" || i.Brief != "incoming brief" {
		t.Errorf("initiative = %+v", i)
	}
	if d.Title != "Document design" || d.Body != "incoming body" || d.Slug != "design" {
		t.Errorf("document = %+v", d)
	}
	card, err := st.GetCard(ctx, domain.KindTask, task.ID, "jira")
	mustCreate(t, err)
	if card.Key != "RAL-1" || card.URL != "incoming" {
		t.Errorf("card = %+v", card)
	}
}

func TestApplyPlanKeepsRecordedBranches(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	ctx := t.Context()
	f := newPlanFixture(t)
	mustApply(t, svc, f.adds()...)
	s := stateOf(t, st, p.ID)
	iGit := domain.InitiativeGit{Branch: "ralph/initiative/planned", BaseCommit: hashOf('a')}
	mGit := domain.MilestoneGit{Branch: "ralph/first", BaseCommit: hashOf('b'), HeadCommit: hashOf('c')}
	mustCreate(t, svc.RecordInitiativeGit(ctx, s.initiatives[f.initiative.StableID].ID, iGit))
	mustCreate(t, svc.RecordMilestoneGit(ctx, s.milestones[f.milestone.StableID].ID, mGit))

	i, m := f.initiative, f.milestone
	i.Slug, i.Title, i.Brief, i.ArchivedAt = "renamed", "Incoming initiative", "incoming brief", planLater
	m.Title = "Incoming milestone"
	mustApply(t, svc, allFieldsOf(i), allFieldsOf(m))

	s = stateOf(t, st, p.ID)
	gi, gm := s.initiatives[i.StableID], s.milestones[m.StableID]
	if gi.Title != i.Title || gi.Git != iGit {
		t.Errorf("initiative = %+v, want the title applied and git %+v", gi, iGit)
	}
	if gm.Title != m.Title || gm.Git != mGit {
		t.Errorf("milestone = %+v, want the title applied and git %+v", gm, mGit)
	}
}

func TestApplyPlanWritesEveryField(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	ctx := t.Context()
	for _, name := range []string{"main", "other"} {
		_, err := svc.AddRepository(ctx, RepositoryInput{Name: name})
		mustCreate(t, err)
	}
	f := newPlanFixture(t)
	f.milestone.MergedAt = planCreated
	other := planInitiative(t, "other")
	target := planMilestone(t, other, "target")
	targetTask := planTask(t, target, "Target")
	mustApply(t, svc, append(f.adds(), addOf(other), addOf(target), addOf(targetTask))...)

	i := planfile.Initiative{
		StableID: f.initiative.StableID, Slug: "new-slug", Title: "New title", ParentCard: "RAL-5", Sprint: "Sprint 2",
		CreatedAt: planLater, ArchivedAt: planLater, Brief: "new brief",
	}
	m := planfile.Milestone{
		StableID: f.milestone.StableID, Initiative: other.StableID, Repository: "other", Slug: "new-milestone",
		Title: "New milestone", Position: 4, DependsOn: []string{target.StableID},
		PullRequest: planfile.PullRequest{Provider: "github", Namespace: "a", Repository: "b", Number: 9},
		MergedAt:    planLater, CreatedAt: planLater, Description: "new description",
	}
	task := planfile.Task{
		StableID: f.task.StableID, Milestone: target.StableID, Title: "New task", Status: domain.StatusBlocked,
		Position: 5, FailureCount: 2, BlockedReason: "waiting", CreatedAt: planLater,
		Description: "new task description", AcceptanceCriteria: "new criteria",
	}
	note := planfile.Note{
		StableID: f.note.StableID, Task: targetTask.StableID, NoteKind: domain.NoteKickback, CreatedAt: planLater, Text: "new text",
	}
	doc := planfile.Document{
		StableID: f.document.StableID, OriginInitiative: f.initiative.StableID, DocKind: domain.DocDecision,
		Slug: "new-document", Title: "New document", ArchivedAt: planLater, CreatedAt: planLater, Body: "new body",
	}
	src := planfile.Source{
		Initiative: f.initiative.StableID, Provider: "gitlab", Namespace: "n", Repository: "r", IssueNumber: 11,
		URL: "https://example.test/11", SnapshotHash: "h2", Revision: "r2", CheckedAt: planLater,
		DriftFlaggedAt: planLater, CreatedAt: planLater,
	}
	card := f.card
	card.CardKey, card.URL, card.ParentKey = "RAL-3", "new-url", "RAL-4"
	res := mustApply(t, svc, allFieldsOf(i), allFieldsOf(m), allFieldsOf(task), allFieldsOf(note),
		allFieldsOf(doc), allFieldsOf(src), allFieldsOf(card))
	if len(res.Applied) != 7 || len(res.Renamed) != 0 {
		t.Errorf("result = %+v", res)
	}

	s := stateOf(t, st, p.ID)
	gi, gm, gt := s.initiatives[i.StableID], s.milestones[m.StableID], s.tasks[task.StableID]
	gn, gd := s.notes[note.StableID], s.documents[doc.StableID]
	at := planLater.Time
	if gi.Slug != i.Slug || gi.Title != i.Title || gi.ParentCard != i.ParentCard || gi.Sprint != i.Sprint ||
		gi.Brief != i.Brief || !gi.CreatedAt.Equal(at) || !gi.ArchivedAt.Equal(at) {
		t.Errorf("initiative = %+v", gi)
	}
	wantPR := domain.PullRequestRecord{Provider: "github", Namespace: "a", Repository: "b", Number: 9}
	if gm.InitiativeID != s.initiatives[other.StableID].ID || gm.RepositoryID == nil || gm.Slug != m.Slug ||
		gm.Title != m.Title || gm.Position != 4 || gm.PullRequest != wantPR || !gm.MergedAt.Equal(at) ||
		!gm.CreatedAt.Equal(at) || gm.Description != m.Description {
		t.Errorf("milestone = %+v", gm)
	}
	deps, err := st.ListMilestoneDependencies(ctx, p.ID, 0)
	mustCreate(t, err)
	if !slices.Equal(deps[gm.ID], []int64{s.milestones[target.StableID].ID}) {
		t.Errorf("dependencies = %v", deps)
	}
	if gt.MilestoneID != s.milestones[target.StableID].ID || gt.Title != task.Title || gt.Status != task.Status ||
		gt.Position != 5 || gt.FailureCount != 2 || gt.BlockedReason != "waiting" || !gt.CreatedAt.Equal(at) ||
		gt.Description != task.Description || gt.AcceptanceCriteria != task.AcceptanceCriteria {
		t.Errorf("task = %+v", gt)
	}
	if gn.TaskID != s.tasks[targetTask.StableID].ID || gn.Kind != note.NoteKind || !gn.CreatedAt.Equal(at) || gn.Body != note.Text {
		t.Errorf("note = %+v", gn)
	}
	if gd.InitiativeID != nil || gd.OriginInitiativeID == nil || *gd.OriginInitiativeID != gi.ID || gd.Kind != doc.DocKind ||
		gd.Slug != doc.Slug || gd.Title != doc.Title || !gd.ArchivedAt.Equal(at) || !gd.CreatedAt.Equal(at) || gd.Body != doc.Body {
		t.Errorf("document = %+v", gd)
	}
	gs, err := st.GetInitiativeSource(ctx, gi.ID)
	mustCreate(t, err)
	gs.UpdatedAt = time.Time{}
	wantSource := domain.InitiativeSource{
		InitiativeID: gi.ID, Provider: "gitlab", Namespace: "n", Repository: "r", IssueNumber: 11,
		URL: src.URL, SnapshotHash: "h2", Revision: "r2", CheckedAt: at, DriftFlaggedAt: at, CreatedAt: at,
	}
	if gs != wantSource {
		t.Errorf("source = %+v, want %+v", gs, wantSource)
	}
	gc, err := st.GetCard(ctx, domain.KindTask, gt.ID, "jira")
	mustCreate(t, err)
	if gc.Key != "RAL-3" || gc.URL != "new-url" || gc.ParentKey != "RAL-4" {
		t.Errorf("card = %+v", gc)
	}

	m.MergedAt, m.PullRequest, m.DependsOn, m.Repository = planfile.Time{}, planfile.PullRequest{}, nil, ""
	mustApply(t, svc, updateOf(m, "merged_at", "pull_request", "depends_on", "repository"))
	gm = stateOf(t, st, p.ID).milestones[m.StableID]
	deps, err = st.ListMilestoneDependencies(ctx, p.ID, 0)
	mustCreate(t, err)
	if !gm.MergedAt.IsZero() || !gm.PullRequest.IsZero() || gm.RepositoryID != nil || len(deps) != 0 {
		t.Errorf("cleared milestone = %+v, deps %v", gm, deps)
	}
}

func TestApplyPlanTaskStatusSetDirectly(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	f := newPlanFixture(t)
	mustApply(t, svc, addOf(f.initiative), addOf(f.milestone), addOf(f.task))
	id := stateOf(t, st, p.ID).tasks[f.task.StableID].ID
	if _, err := svc.SetTaskStatus(t.Context(), id, domain.StatusDone, ""); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("SetTaskStatus = %v, want ErrInvalidTransition", err)
	}
	f.task.Status = domain.StatusDone
	mustApply(t, svc, updateOf(f.task, "status"))
	if got := stateOf(t, st, p.ID).tasks[f.task.StableID].Status; got != domain.StatusDone {
		t.Errorf("status = %s", got)
	}
}

func TestApplyPlanSlugTaken(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	long := strings.Repeat("a", domain.MaxSlugLen)
	a, b, c := planInitiative(t, "alpha"), planInitiative(t, "beta"), planInitiative(t, long)
	mustApply(t, svc, addOf(a), addOf(b), addOf(c))

	added := planInitiative(t, "alpha")
	res := mustApply(t, svc, addOf(added))
	if want := []Rename{{planfile.KindInitiative, added.StableID, "alpha", "alpha-2"}}; !slices.Equal(res.Renamed, want) {
		t.Errorf("renamed on add = %+v, want %+v", res.Renamed, want)
	}

	base := len(eventsOf(t, st, p.ID))
	b.Slug = "alpha"
	res = mustApply(t, svc, updateOf(b, "slug"))
	if want := []Rename{{planfile.KindInitiative, b.StableID, "alpha", "alpha-3"}}; !slices.Equal(res.Renamed, want) {
		t.Errorf("renamed on update = %+v, want %+v", res.Renamed, want)
	}
	requireTypes(t, eventsAfter(t, st, p.ID, base), event.InitiativeUpdated)

	twin := planInitiative(t, long)
	res = mustApply(t, svc, addOf(twin))
	s := stateOf(t, st, p.ID)
	if got, want := s.initiatives[twin.StableID].Slug, long[:domain.MaxSlugLen-2]+"-2"; got != want || len(res.Renamed) != 1 {
		t.Errorf("long slug = %q, want %q; renamed %+v", got, want, res.Renamed)
	}
	if s.initiatives[added.StableID].Slug != "alpha-2" || s.initiatives[b.StableID].Slug != "alpha-3" {
		t.Errorf("slugs = %+v", s.initiatives)
	}
}

func TestApplyPlanSlugFreedByRenameOrDelete(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	a, b := planInitiative(t, "alpha"), planInitiative(t, "beta")
	d := planDocument(t, "", "doc")
	mustApply(t, svc, addOf(a), addOf(b), addOf(d))

	a.Slug = "gamma"
	newAlpha, newBeta, newDoc := planInitiative(t, "alpha"), planInitiative(t, "beta"), planDocument(t, "", "doc")
	base := len(eventsOf(t, st, p.ID))
	res := mustApply(t, svc, updateOf(a, "slug"), addOf(newAlpha), deleteOf(b), addOf(newBeta), deleteOf(d), addOf(newDoc))
	if len(res.Renamed) != 0 || len(res.Refused) != 0 {
		t.Errorf("result = %+v", res)
	}
	s := stateOf(t, st, p.ID)
	if s.initiatives[newAlpha.StableID].Slug != "alpha" || s.initiatives[newBeta.StableID].Slug != "beta" ||
		s.documents[newDoc.StableID].Slug != "doc" || len(s.initiatives) != 3 || len(s.documents) != 1 {
		t.Errorf("state = %+v", s)
	}
	es := eventsAfter(t, st, p.ID, base)
	requireNoPlaceholder(t, es, res)
	for _, e := range es {
		if e.Type == event.InitiativeDeleted && resourceField(t, decodeEvent(t, e), "slug") != "beta" {
			t.Errorf("deleted event payload = %s", e.Payload)
		}
	}
}

func TestApplyPlanSlugSwap(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	a, b := planInitiative(t, "alpha"), planInitiative(t, "beta")
	m1, m2 := planMilestone(t, a, "one"), planMilestone(t, a, "two")
	d1, d2 := planDocument(t, "", "left"), planDocument(t, "", "right")
	mustApply(t, svc, addOf(a), addOf(b), addOf(m1), addOf(m2), addOf(d1), addOf(d2))

	a.Slug, b.Slug = b.Slug, a.Slug
	m1.Slug, m2.Slug = m2.Slug, m1.Slug
	d1.Slug, d2.Slug = d2.Slug, d1.Slug
	base := len(eventsOf(t, st, p.ID))
	res := mustApply(t, svc, updateOf(a, "slug"), updateOf(b, "slug"), updateOf(m1, "slug"), updateOf(m2, "slug"),
		updateOf(d1, "slug"), updateOf(d2, "slug"))
	if len(res.Renamed) != 0 {
		t.Errorf("renamed = %+v", res.Renamed)
	}
	s := stateOf(t, st, p.ID)
	if s.initiatives[a.StableID].Slug != "beta" || s.initiatives[b.StableID].Slug != "alpha" ||
		s.milestones[m1.StableID].Slug != "two" || s.milestones[m2.StableID].Slug != "one" ||
		s.documents[d1.StableID].Slug != "right" || s.documents[d2.StableID].Slug != "left" {
		t.Errorf("state = %+v", s)
	}
	es := eventsAfter(t, st, p.ID, base)
	requireNoPlaceholder(t, es, res)
	if len(es) != 6 {
		t.Errorf("events = %v", typesOf(es))
	}
}

func TestApplyPlanSlugKeptByRefusedDelete(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	i := planInitiative(t, "init")
	kept := planMilestone(t, i, "kept")
	task := planTask(t, kept, "Task")
	mustApply(t, svc, addOf(i), addOf(kept), addOf(task))

	base := len(eventsOf(t, st, p.ID))
	more := planTask(t, kept, "More")
	more.Status, more.Position = domain.StatusProposed, 2
	res := mustApply(t, svc, deleteOf(kept), addOf(more))
	if len(res.Refused) != 1 || len(res.Renamed) != 0 {
		t.Fatalf("result = %+v", res)
	}
	if got := stateOf(t, st, p.ID).milestones[kept.StableID].Slug; got != "kept" {
		t.Errorf("slug = %q", got)
	}
	requireNoPlaceholder(t, eventsAfter(t, st, p.ID, base), res)

	base = len(eventsOf(t, st, p.ID))
	claim := planMilestone(t, i, "kept")
	res = mustApply(t, svc, deleteOf(kept), addOf(claim))
	if want := []Rename{{planfile.KindMilestone, kept.StableID, "kept", "kept-2"}}; !slices.Equal(res.Renamed, want) {
		t.Errorf("renamed = %+v, want %+v", res.Renamed, want)
	}
	s := stateOf(t, st, p.ID)
	if s.milestones[claim.StableID].Slug != "kept" || s.milestones[kept.StableID].Slug != "kept-2" {
		t.Errorf("slugs = %+v", s.milestones)
	}
	es := eventsAfter(t, st, p.ID, base)
	requireNoPlaceholder(t, es, res)
	requireTypes(t, es, event.MilestoneCreated, event.MilestoneUpdated)
}

func TestApplyPlanUnresolvedReferenceRollsBackEverything(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	i := planInitiative(t, "init")
	m := planMilestone(t, i, "m")
	lost := planTask(t, planfile.Milestone{StableID: planSID(t)}, "Lost")
	_, err := svc.ApplyPlan(t.Context(), PlanApply{Resources: []PlanResource{addOf(i), addOf(m), addOf(lost)}})
	if !errors.Is(err, store.ErrNotFound) || !strings.Contains(err.Error(), "tasks/"+lost.StableID+".md") {
		t.Fatalf("ApplyPlan = %v, want an unresolved reference naming the file", err)
	}
	if s := stateOf(t, st, p.ID); len(s.initiatives)+len(s.milestones)+len(s.tasks) != 0 {
		t.Errorf("state = %+v", s)
	}
	requireTypes(t, eventsOf(t, st, p.ID))
}

func TestApplyPlanDeleteGuards(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	i := planInitiative(t, "init")
	busy, idle := planMilestone(t, i, "busy"), planMilestone(t, i, "idle")
	running := planTask(t, busy, "Running")
	running.Status = domain.StatusInProgress
	waiting := planTask(t, idle, "Waiting")
	note := planNote(t, running)
	empty := planInitiative(t, "empty")
	mustApply(t, svc, addOf(i), addOf(busy), addOf(idle), addOf(running), addOf(waiting), addOf(note), addOf(empty))

	i.Title = "Changed"
	res := mustApply(t, svc, updateOf(i, "title"), deleteOf(note), deleteOf(running), deleteOf(busy),
		deleteOf(waiting), deleteOf(idle), deleteOf(empty))
	var refused []string
	for _, r := range res.Refused {
		refused = append(refused, r.StableID)
		if r.Reason == "" || r.Ref == "" {
			t.Errorf("refusal = %+v", r)
		}
	}
	if want := []string{note.StableID, running.StableID, busy.StableID}; !slices.Equal(refused, want) {
		t.Errorf("refused = %+v", res.Refused)
	}
	s := stateOf(t, st, p.ID)
	if len(s.tasks) != 1 || len(s.milestones) != 1 || len(s.initiatives) != 1 || len(s.notes) != 1 ||
		s.initiatives[i.StableID].Title != "Changed" {
		t.Errorf("state = %+v", s)
	}
}

func TestApplyPlanDeletesDependentsFirst(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	i := planInitiative(t, "init")
	base := planMilestone(t, i, "base")
	top := planMilestone(t, i, "top")
	top.DependsOn, top.CreatedAt = []string{base.StableID}, planLater
	mustApply(t, svc, addOf(i), addOf(base), addOf(top))

	res := mustApply(t, svc, deleteOf(base), deleteOf(top), deleteOf(i))
	if len(res.Refused) != 0 || len(res.Applied) != 3 {
		t.Errorf("result = %+v", res)
	}
	if s := stateOf(t, st, p.ID); len(s.initiatives)+len(s.milestones) != 0 {
		t.Errorf("state = %+v", s)
	}
}

func TestApplyPlanSourceAndCardDeletes(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	ctx := t.Context()
	f := newPlanFixture(t)
	mustApply(t, svc, f.adds()...)

	res := mustApply(t, svc, deleteOf(f.source), deleteOf(f.card))
	if len(res.Refused) != 1 || res.Refused[0].Kind != planfile.KindSource || res.Refused[0].Ref != "I-1" {
		t.Errorf("refused = %+v", res.Refused)
	}
	id := stateOf(t, st, p.ID).tasks[f.task.StableID].ID
	if _, err := st.GetCard(ctx, domain.KindTask, id, "jira"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GetCard = %v, want ErrNotFound", err)
	}

	mustApply(t, svc, addOf(f.card))
	res = mustApply(t, svc, deleteOf(f.card), deleteOf(f.note), deleteOf(f.task))
	if len(res.Refused) != 0 {
		t.Errorf("refused = %+v", res.Refused)
	}
	if _, err := st.GetCard(ctx, domain.KindTask, id, "jira"); err != nil {
		t.Errorf("the card record of a deleted task is gone: %v", err)
	}

	missing := f.card
	missing.Owner = planSID(t)
	if res := mustApply(t, svc, addOf(missing)); len(res.Applied) != 0 {
		t.Errorf("a card of no resource was applied: %+v", res.Applied)
	}
}

func TestApplyPlanReversedDependency(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	i := planInitiative(t, "init")
	a, b := planMilestone(t, i, "a"), planMilestone(t, i, "b")
	a.DependsOn = []string{b.StableID}
	mustApply(t, svc, addOf(i), addOf(a), addOf(b))

	base := len(eventsOf(t, st, p.ID))
	a.DependsOn, b.DependsOn = nil, []string{a.StableID}
	mustApply(t, svc, updateOf(a, "depends_on"), updateOf(b, "depends_on"))
	s := stateOf(t, st, p.ID)
	deps, err := st.ListMilestoneDependencies(t.Context(), p.ID, 0)
	mustCreate(t, err)
	if len(deps) != 1 || !slices.Equal(deps[s.milestones[b.StableID].ID], []int64{s.milestones[a.StableID].ID}) {
		t.Errorf("dependencies = %v", deps)
	}
	es := eventsAfter(t, st, p.ID, base)
	requireTypes(t, es, event.MilestoneUpdated, event.MilestoneUpdated)
	if es[0].ResourceID == es[1].ResourceID {
		t.Error("both events are of one milestone")
	}
}

func TestApplyPlanDependencyCycleRollsBack(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	i := planInitiative(t, "init")
	a, b := planMilestone(t, i, "a"), planMilestone(t, i, "b")
	mustApply(t, svc, addOf(i), addOf(a), addOf(b))

	base := len(eventsOf(t, st, p.ID))
	i.Title = "Changed"
	a.DependsOn, b.DependsOn = []string{b.StableID}, []string{a.StableID}
	_, err := svc.ApplyPlan(t.Context(), PlanApply{Resources: []PlanResource{
		updateOf(i, "title"), updateOf(a, "depends_on"), updateOf(b, "depends_on"),
	}})
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("ApplyPlan = %v, want a dependency cycle", err)
	}
	deps, err := st.ListMilestoneDependencies(t.Context(), p.ID, 0)
	mustCreate(t, err)
	if len(deps) != 0 || stateOf(t, st, p.ID).initiatives[i.StableID].Title != "Initiative init" {
		t.Errorf("not rolled back: %v", deps)
	}
	requireTypes(t, eventsAfter(t, st, p.ID, base))
}

func TestApplyPlanUnderArchived(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	ctx := t.Context()
	f := newPlanFixture(t)
	wide := planDocument(t, "", "wide")
	mustApply(t, svc, addOf(f.initiative), addOf(f.milestone), addOf(f.task), addOf(wide))
	s := stateOf(t, st, p.ID)
	iid, tid, did := s.initiatives[f.initiative.StableID].ID, s.tasks[f.task.StableID].ID, s.documents[wide.StableID].ID
	_, err := svc.ArchiveInitiative(ctx, iid, DocumentChoice{None: true})
	mustCreate(t, err)
	_, err = svc.ArchiveDocument(ctx, did)
	mustCreate(t, err)

	f.task.Title, wide.Body = "Edited", "edited body"
	mustApply(t, svc, updateOf(f.task, "title"), addOf(f.note), updateOf(wide, "body"))
	s = stateOf(t, st, p.ID)
	if s.tasks[f.task.StableID].Title != "Edited" || len(s.notes) != 1 || s.documents[wide.StableID].Body != "edited body" ||
		s.documents[wide.StableID].ArchivedAt.IsZero() || s.initiatives[f.initiative.StableID].ArchivedAt.IsZero() {
		t.Errorf("state = %+v", s)
	}
	if _, err := svc.UpdateTask(ctx, tid, TaskPatch{Title: strPtr("x")}); !errors.Is(err, ErrArchived) {
		t.Errorf("UpdateTask = %v, want ErrArchived", err)
	}
	if _, err := svc.UpdateDocument(ctx, did, DocumentPatch{Title: strPtr("x")}); !errors.Is(err, ErrArchived) {
		t.Errorf("UpdateDocument = %v, want ErrArchived", err)
	}

	f.initiative.ArchivedAt, f.initiative.Title = planfile.Time{}, "Back"
	mustApply(t, svc, updateOf(f.initiative, "archived_at", "title"))
	got := stateOf(t, st, p.ID).initiatives[f.initiative.StableID]
	if !got.ArchivedAt.IsZero() || got.Title != "Back" {
		t.Errorf("initiative = %+v", got)
	}
}

// oneOffPlan is the records of a one-off: its hidden parents and its task.
func oneOffPlan(t *testing.T) (planfile.Initiative, planfile.Milestone, planfile.Task) {
	t.Helper()
	i := planInitiative(t, "fix")
	i.Implicit = true
	m := planMilestone(t, i, "fix")
	return i, m, planTask(t, m, "Fix it")
}

func TestApplyPlanOneOff(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	i, m, task := oneOffPlan(t)
	task.Status = domain.StatusInProgress
	m.MergedAt = planLater
	src := newPlanFixture(t).source
	src.Initiative = i.StableID
	res := mustApply(t, svc, addOf(i), addOf(m), addOf(task), addOf(src))
	for _, sid := range []string{i.StableID, m.StableID} {
		if ref, ok := refOf(res, sid); !ok || ref != "" {
			t.Errorf("hidden ref = %q, applied %v", ref, ok)
		}
	}
	if ref, _ := refOf(res, task.StableID); ref != "T-1" {
		t.Errorf("task ref = %q", ref)
	}
	es := eventsOf(t, st, p.ID)
	requireTypes(t, es, event.TaskCreated, event.TaskMerged, event.TaskUpdated)
	for _, e := range es {
		pl := decodeEvent(t, e)
		if resourceField(t, pl, "one_off") != true || resourceField(t, pl, "milestone_id") != nil {
			t.Errorf("%s payload = %s", e.Type, pl.Resource)
		}
	}

	res = mustApply(t, svc, deleteOf(i), deleteOf(m), deleteOf(task))
	if len(res.Refused) != 3 {
		t.Fatalf("refused = %+v", res.Refused)
	}
	for _, r := range res.Refused {
		if r.StableID != task.StableID && (r.Ref != "" || strings.Contains(r.Reason, "M-") || strings.Contains(r.Reason, "I-")) {
			t.Errorf("a refusal names a hidden resource: %+v", r)
		}
	}

	task.Status = domain.StatusTodo
	mustApply(t, svc, updateOf(task, "status"))
	base := len(eventsOf(t, st, p.ID))
	res = mustApply(t, svc, deleteOf(i), deleteOf(m), deleteOf(task), deleteOf(src))
	if len(res.Refused) != 0 || len(res.Applied) != 4 {
		t.Errorf("result = %+v", res)
	}
	for _, a := range res.Applied {
		if a.StableID != task.StableID && a.Ref != "" {
			t.Errorf("a hidden resource has a ref: %+v", a)
		}
	}
	requireTypes(t, eventsAfter(t, st, p.ID, base), event.TaskDeleted)
	if s := stateOf(t, st, p.ID); len(s.initiatives)+len(s.milestones)+len(s.tasks) != 0 {
		t.Errorf("state = %+v", s)
	}
}

func TestApplyPlanImplicitMarker(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	i, m, task := oneOffPlan(t)
	mustApply(t, svc, addOf(i), addOf(m), addOf(task))

	base := len(eventsOf(t, st, p.ID))
	i.Implicit, i.Title = false, "Ordinary"
	m.Title = "Ordinary milestone"
	res := mustApply(t, svc, updateOf(i, "implicit", "title"), updateOf(m, "title"))
	if ref, _ := refOf(res, i.StableID); ref != "I-1" {
		t.Errorf("ref = %q", ref)
	}
	requireTypes(t, eventsAfter(t, st, p.ID, base), event.InitiativeCreated, event.MilestoneCreated, event.TaskUpdated)
	if stateOf(t, st, p.ID).initiatives[i.StableID].Implicit {
		t.Error("still implicit")
	}

	base = len(eventsOf(t, st, p.ID))
	i.Implicit = true
	res = mustApply(t, svc, updateOf(i, "implicit"))
	if ref, _ := refOf(res, i.StableID); ref != "" {
		t.Errorf("ref = %q", ref)
	}
	requireTypes(t, eventsAfter(t, st, p.ID, base), event.MilestoneDeleted, event.InitiativeDeleted)
	if !stateOf(t, st, p.ID).initiatives[i.StableID].Implicit {
		t.Error("not implicit")
	}
}

func TestApplyPlanIndexesNewDocuments(t *testing.T) {
	t.Parallel()
	env := newIndexedService(t)
	d := planDocument(t, "", "zebra")
	d.Body = "quokka habitats"
	res := mustApply(t, env.svc, addOf(d))
	env.drain(t)
	found, err := env.svc.Search(t.Context(), SearchInput{Query: "quokka habitats"})
	mustCreate(t, err)
	ref, _ := refOf(res, d.StableID)
	if len(found.Hits) == 0 || found.Hits[0].ID != ref {
		t.Errorf("search = %+v, want %s", found.Hits, ref)
	}
}

func TestApplyPlanIndexesUpdates(t *testing.T) {
	t.Parallel()
	env := newIndexedService(t)
	i := planInitiative(t, "init")
	d := planDocument(t, "", "doc")
	mustApply(t, env.svc, addOf(i), addOf(d))
	env.drain(t)

	i.Brief, d.Body = "narwhal migration", "axolotl care"
	res := mustApply(t, env.svc, updateOf(i, "brief"), updateOf(d, "body"))
	env.drain(t)
	for query, sid := range map[string]string{i.Brief: i.StableID, d.Body: d.StableID} {
		found, err := env.svc.Search(t.Context(), SearchInput{Query: query})
		mustCreate(t, err)
		ref, _ := refOf(res, sid)
		if len(found.Hits) == 0 || found.Hits[0].ID != ref {
			t.Errorf("search %q = %+v, want %s", query, found.Hits, ref)
		}
	}
}

// failSaveCard performs the card write, the last one of the adds, then fails.
type failSaveCard struct{ store.Store }

func (f failSaveCard) InTx(ctx context.Context, fn func(store.Store) error) error {
	return f.Store.InTx(ctx, func(inner store.Store) error { return fn(failSaveCard{inner}) })
}

func (f failSaveCard) SaveCard(ctx context.Context, r taskmanager.Record) error {
	return errors.Join(f.Store.SaveCard(ctx, r), errInjected)
}

func TestApplyPlanAtomic(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	failing := newService(t, failSaveCard{st}, p.ID)
	f := newPlanFixture(t)
	if _, err := failing.ApplyPlan(t.Context(), PlanApply{Resources: f.adds()}); !errors.Is(err, errInjected) {
		t.Fatalf("ApplyPlan = %v, want the injected failure", err)
	}
	s := stateOf(t, st, svc.projectID)
	if len(s.initiatives)+len(s.milestones)+len(s.tasks)+len(s.notes)+len(s.documents) != 0 {
		t.Errorf("state = %+v", s)
	}
	requireTypes(t, eventsOf(t, st, p.ID))
}
