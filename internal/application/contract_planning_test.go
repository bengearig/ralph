package application_test

import (
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

func ptr[T any](v T) *T { return &v }

// plan is an initiative with a milestone and a task in it, the first of each.
func (s scenario) plan() {
	s.t.Helper()
	_, err := s.a.app.CreateInitiative(s.ctx(), service.InitiativeInput{Title: "Shop", Brief: "Sell things."})
	s.ok(err)
	_, err = s.a.app.CreateMilestone(s.ctx(), service.MilestoneInput{InitiativeID: 1, Title: "Basket", Description: "Hold things."})
	s.ok(err)
	_, err = s.a.app.CreateTask(s.ctx(), service.TaskInput{
		MilestoneID: 1, Title: "Add to basket", Description: "Add a thing.", AcceptanceCriteria: "It is there.",
	})
	s.ok(err)
}

func testInitiatives(s scenario) {
	app, ctx := s.a.app, s.ctx()

	_, err := app.ListInitiatives(ctx, service.ListOptions{})
	s.ok(err)
	v, err := app.CreateInitiative(ctx, service.InitiativeInput{
		Title: "Shop", Brief: "Sell things.", ParentCard: "PROJ-1", Sprint: "Sprint 4",
	})
	s.ok(err)
	s.check(v.ID == "I-1", "created %+v", v)
	_, err = app.CreateInitiative(ctx, service.InitiativeInput{Title: "Till", Slug: "till"})
	s.ok(err)
	_, err = app.CreateInitiative(ctx, service.InitiativeInput{Title: "Till", Slug: "till"})
	s.is(err, store.ErrConflict)
	for _, in := range []service.InitiativeInput{
		{}, {Title: "  "}, {Title: "x", ParentCard: "nonsense"}, {Title: "x", Slug: "Not A Slug"},
	} {
		_, err = app.CreateInitiative(ctx, in)
		s.is(err, domain.ErrInvalid)
	}

	_, err = app.GetInitiative(ctx, 1)
	s.ok(err)
	_, err = app.GetInitiative(ctx, 99)
	s.is(err, store.ErrNotFound)
	_, err = app.UpdateInitiative(ctx, 1, service.InitiativePatch{Brief: ptr("Sell more."), Sprint: ptr("")})
	s.ok(err)
	_, err = app.UpdateInitiative(ctx, 1, service.InitiativePatch{})
	s.ok(err)
	_, err = app.UpdateInitiative(ctx, 1, service.InitiativePatch{Title: ptr("")})
	s.is(err, domain.ErrInvalid)

	for _, title := range []string{"Design", "Research"} {
		kind := domain.DocDesign
		if title == "Research" {
			kind = domain.DocReference
		}
		_, err = app.CreateDocument(ctx, service.DocumentInput{InitiativeID: 1, Kind: kind, Title: title})
		s.ok(err)
	}
	_, err = app.ArchiveInitiative(ctx, 1, service.DocumentChoice{})
	s.is(err, service.ErrDocumentChoiceRequired)
	_, err = app.ArchiveInitiative(ctx, 1, service.DocumentChoice{IDs: []int64{99}})
	s.is(err, domain.ErrInvalid)
	s.ok(app.CheckInitiativeWritable(ctx, 1))
	_, err = app.ArchiveInitiative(ctx, 1, service.DocumentChoice{IDs: []int64{1}})
	s.ok(err)
	s.is(app.CheckInitiativeWritable(ctx, 1), service.ErrArchived)
	s.is(app.CheckInitiativeWritable(ctx, 99), store.ErrNotFound)
	_, err = app.UpdateInitiative(ctx, 1, service.InitiativePatch{Brief: ptr("x")})
	s.is(err, service.ErrArchived)
	_, err = app.ArchiveInitiative(ctx, 2, service.DocumentChoice{None: true})
	s.ok(err)
	listed, err := app.ListInitiatives(ctx, service.ListOptions{})
	s.ok(err)
	s.check(len(listed) == 0, "archived initiatives listed: %+v", listed)
	_, err = app.ListInitiatives(ctx, service.ListOptions{IncludeArchived: true})
	s.ok(err)
	_, err = app.UnarchiveInitiative(ctx, 1)
	s.ok(err)
	_, err = app.UnarchiveInitiative(ctx, 1)
	s.ok(err)
	_, err = app.UnarchiveInitiative(ctx, 99)
	s.is(err, store.ErrNotFound)
	_, err = app.UnarchiveInitiative(ctx, 2)
	s.ok(err)
	_, err = app.ArchiveInitiative(ctx, 2, service.DocumentChoice{All: true})
	s.ok(err)

	_, err = app.PreviewDelete(ctx, domain.KindInitiative, 1, false)
	s.is(err, service.ErrNeedsForce)
	_, err = app.PreviewDelete(ctx, domain.KindInitiative, 1, true)
	s.ok(err)
	_, err = app.DeleteInitiative(ctx, 1, false)
	s.is(err, service.ErrNeedsForce)
	_, err = app.DeleteInitiative(ctx, 1, true)
	s.ok(err)
	_, err = app.DeleteInitiative(ctx, 1, true)
	s.is(err, store.ErrNotFound)
}

func testMilestones(s scenario) {
	app, ctx := s.a.app, s.ctx()
	s.plan()

	_, err := app.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: 1, Title: "Pay", DependsOn: []int64{1}})
	s.ok(err)
	for _, in := range []service.MilestoneInput{
		{InitiativeID: 1}, {InitiativeID: 1, Title: "x", Position: -1},
		{InitiativeID: 1, Title: "x", Repository: "none"}, {InitiativeID: 1, Title: "x", DependsOn: []int64{99}},
		{InitiativeID: 1, Title: "x", DependsOn: []int64{1, 1}},
	} {
		_, err = app.CreateMilestone(ctx, in)
		s.is(err, domain.ErrInvalid)
	}
	_, err = app.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: 99, Title: "x"})
	s.is(err, store.ErrNotFound)
	_, err = app.CreateMilestone(ctx, service.MilestoneInput{Title: "x"})
	s.is(err, domain.ErrInvalid)

	_, err = app.GetMilestone(ctx, 2)
	s.ok(err)
	_, err = app.GetMilestone(ctx, 99)
	s.is(err, store.ErrNotFound)
	_, err = app.ListMilestones(ctx, 0, service.ListOptions{})
	s.ok(err)
	_, err = app.ListMilestones(ctx, 1, service.ListOptions{IncludeArchived: true})
	s.ok(err)
	_, err = app.ListMilestones(ctx, 99, service.ListOptions{})
	s.is(err, store.ErrNotFound)

	_, err = app.UpdateMilestone(ctx, 1, service.MilestonePatch{DependsOn: &[]int64{2}})
	s.is(err, domain.ErrInvalid)
	_, err = app.UpdateMilestone(ctx, 2, service.MilestonePatch{Title: ptr("Checkout"), Position: ptr(1)})
	s.ok(err)
	_, err = app.UpdateMilestone(ctx, 2, service.MilestonePatch{DependsOn: &[]int64{}})
	s.ok(err)
	var none []int64
	_, err = app.UpdateMilestone(ctx, 2, service.MilestonePatch{DependsOn: &none})
	s.ok(err)
	_, err = app.UpdateMilestone(ctx, 2, service.MilestonePatch{DependsOn: &[]int64{1}})
	s.ok(err)

	s.ok(app.CheckMilestoneWritable(ctx, 1))
	s.is(app.CheckMilestoneWritable(ctx, 99), store.ErrNotFound)
	_, err = app.DeleteMilestone(ctx, 1, false)
	s.is(err, service.ErrNeedsForce)
	_, err = app.PreviewDelete(ctx, domain.KindMilestone, 1, true)
	s.ok(err)
	_, err = app.DeleteMilestone(ctx, 1, true)
	s.ok(err)
	_, err = app.ArchiveInitiative(ctx, 1, service.DocumentChoice{})
	s.ok(err)
	s.is(app.CheckMilestoneWritable(ctx, 2), service.ErrArchived)
}

func testTasks(s scenario) {
	app, ctx := s.a.app, s.ctx()
	s.plan()

	_, err := app.CreateTask(ctx, service.TaskInput{MilestoneID: 1, Title: "Empty the basket"})
	s.ok(err)
	_, err = app.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: 1, Title: "Pay"})
	s.ok(err)
	for _, in := range []service.TaskInput{{MilestoneID: 1}, {MilestoneID: 1, Title: "x", Position: -1}, {Title: "x"}} {
		_, err = app.CreateTask(ctx, in)
		s.is(err, domain.ErrInvalid)
	}
	_, err = app.CreateTask(ctx, service.TaskInput{MilestoneID: 99, Title: "x"})
	s.is(err, store.ErrNotFound)

	_, err = app.GetTask(ctx, 1)
	s.ok(err)
	_, err = app.GetTask(ctx, 99)
	s.is(err, store.ErrNotFound)

	next, err := app.NextTask(ctx, 1)
	s.ok(err)
	s.check(next == nil, "a PROPOSED task is next: %+v", next)
	_, err = app.NextTask(ctx, 2)
	s.ok(err)
	_, err = app.NextTask(ctx, 99)
	s.is(err, store.ErrNotFound)

	_, err = app.SetTaskStatus(ctx, 2, domain.StatusTodo, "")
	s.is(err, domain.ErrMissingRequirement, domain.ErrInvalidTransition, domain.ErrInvalid)
	_, err = app.SetTaskStatus(ctx, 1, domain.StatusDone, "")
	s.is(err, domain.ErrInvalidTransition, domain.ErrInvalid)
	_, err = app.SetTaskStatus(ctx, 1, domain.StatusBlocked, "")
	s.is(err, domain.ErrInvalidTransition)
	_, err = app.SetTaskStatus(ctx, 1, "SOMEDAY", "")
	s.is(err, domain.ErrInvalid)
	_, err = app.SetTaskStatus(ctx, 1, "", "")
	s.is(err, domain.ErrInvalid)
	_, err = app.SetTaskStatus(ctx, 99, domain.StatusTodo, "")
	s.is(err, store.ErrNotFound)
	_, err = app.SetTaskStatus(ctx, 1, domain.StatusTodo, "articulated")
	s.ok(err)
	next, err = app.NextTask(ctx, 1)
	s.ok(err)
	s.check(next != nil && next.ID == "T-1", "next = %+v", next)
	_, err = app.SetTaskStatus(ctx, 1, domain.StatusInProgress, "")
	s.ok(err)
	_, err = app.SetTaskStatus(ctx, 1, domain.StatusBlocked, "")
	s.is(err, domain.ErrMissingRequirement)

	_, err = app.UpdateTask(ctx, 2, service.TaskPatch{
		Title: ptr("Empty it"), Description: ptr("All of it."), AcceptanceCriteria: ptr("Empty."), Position: ptr(1),
	})
	s.ok(err)
	_, err = app.UpdateTask(ctx, 2, service.TaskPatch{Title: ptr("")})
	s.is(err, domain.ErrInvalid)
	_, err = app.UpdateTask(ctx, 99, service.TaskPatch{Title: ptr("x")})
	s.is(err, store.ErrNotFound)

	_, err = app.AddTaskNote(ctx, 1, domain.NoteIteration, "tried once")
	s.ok(err)
	_, err = app.AddTaskNote(ctx, 1, domain.NoteGeneral, "  ")
	s.is(err, domain.ErrInvalid)
	_, err = app.AddTaskNote(ctx, 1, domain.NoteGeneral, "")
	s.is(err, domain.ErrInvalid)
	_, err = app.AddTaskNote(ctx, 1, "GOSSIP", "x")
	s.is(err, domain.ErrInvalid)
	_, err = app.AddTaskNote(ctx, 99, domain.NoteGeneral, "x")
	s.is(err, store.ErrNotFound)

	for _, f := range []service.TaskFilter{
		{}, {InitiativeID: 1}, {MilestoneID: 1, Statuses: []domain.Status{domain.StatusTodo, domain.StatusDone}},
		{MilestoneID: 2}, {IncludeArchived: true, WithOriginIDs: true},
	} {
		_, err = app.ListTasks(ctx, f)
		s.ok(err)
	}
	_, err = app.ListTasks(ctx, service.TaskFilter{MilestoneID: 99})
	s.is(err, store.ErrNotFound)
	for _, initiative := range []int64{0, 1} {
		_, err = app.Status(ctx, initiative, service.ListOptions{})
		s.ok(err)
	}
	_, err = app.Status(ctx, 99, service.ListOptions{IncludeArchived: true})
	s.is(err, store.ErrNotFound)

	_, err = app.PreviewDelete(ctx, domain.KindNote, 1, false)
	s.ok(err)
	_, err = app.DeleteNote(ctx, 1)
	s.ok(err)
	_, err = app.DeleteNote(ctx, 1)
	s.is(err, store.ErrNotFound)
	_, err = app.PreviewDelete(ctx, domain.KindTask, 2, false)
	s.ok(err)
	_, err = app.PreviewDelete(ctx, domain.KindRepository, 1, false)
	s.is(err, domain.ErrInvalid)
	_, err = app.DeleteTask(ctx, 2, false)
	s.ok(err)
	_, err = app.DeleteTask(ctx, 2, false)
	s.is(err, store.ErrNotFound)
}

func testOneOffs(s scenario) {
	app, implicit, ctx := s.a.app, s.a.implicit, s.ctx()

	_, err := app.CreateOneOff(ctx, service.OneOffInput{
		Title: "Fix the sign", Description: "It is crooked.", AcceptanceCriteria: "It is straight.",
	})
	s.ok(err)
	_, err = app.CreateOneOff(ctx, service.OneOffInput{Title: "Paint the door"})
	s.ok(err)
	for _, in := range []service.OneOffInput{
		{}, {Title: "x", Description: "only"}, {Title: "x", Repository: "none"},
	} {
		_, err = app.CreateOneOff(ctx, in)
		s.is(err, domain.ErrInvalid)
	}
	_, err = app.GetTask(ctx, 1)
	s.ok(err)

	// The hidden rows are not found in the plain view.
	_, err = app.GetMilestone(ctx, 1)
	s.is(err, store.ErrNotFound)
	_, err = app.GetInitiative(ctx, 1)
	s.is(err, store.ErrNotFound)
	_, err = app.ListMilestones(ctx, 0, service.ListOptions{})
	s.ok(err)
	_, err = app.ListTasks(ctx, service.TaskFilter{})
	s.ok(err)
	s.is(app.CheckMilestoneWritable(ctx, 1), store.ErrNotFound)

	_, err = implicit.GetMilestone(ctx, 1)
	s.ok(err)
	_, err = implicit.GetInitiative(ctx, 1)
	s.ok(err)
	_, err = implicit.ListMilestones(ctx, 0, service.ListOptions{})
	s.ok(err)
	_, err = implicit.ListTasks(ctx, service.TaskFilter{})
	s.ok(err)
	_, err = implicit.NextTask(ctx, 1)
	s.ok(err)
	s.ok(implicit.CheckMilestoneWritable(ctx, 1))

	_, err = app.WorkMilestone(ctx, 1)
	s.ok(err)
	_, err = app.WorkMilestone(ctx, 99)
	s.is(err, store.ErrNotFound)
	for _, initiative := range []int64{0, 1} {
		_, err = app.WorkMilestones(ctx, initiative, service.ListOptions{})
		s.ok(err)
	}
	_, err = app.WorkTasks(ctx, service.TaskFilter{InitiativeID: 1})
	s.ok(err)
	_, err = app.WorkTasks(ctx, service.TaskFilter{MilestoneID: 2, IncludeArchived: true})
	s.ok(err)
	_, err = app.Status(ctx, 0, service.ListOptions{})
	s.ok(err)

	work, err := app.ResolveWork(ctx, "T-1")
	s.ok(err)
	s.check(work.OneOff && work.MilestoneID == 1 && work.TaskID == 1, "work = %+v", work)
	_, err = app.ResolveWork(ctx, " t-2 ")
	s.ok(err)
	for _, id := range []string{"M-1", "M-99", "T-99"} {
		_, err = app.ResolveWork(ctx, id)
		s.is(err, store.ErrNotFound)
	}
	for _, id := range []string{"", ".", "..", "x", "I-1", "a/b", "T-1/x", "T-?"} {
		_, err = app.ResolveWork(ctx, id)
		s.is(err, domain.ErrInvalid)
	}
	_, err = app.WorkOf(ctx, 1)
	s.ok(err)
	_, err = app.WorkOf(ctx, 99)
	s.is(err, store.ErrNotFound)

	_, err = app.ConvertOneOff(ctx, 1, service.ConvertInput{Repository: ptr("none")})
	s.is(err, domain.ErrInvalid)
	_, err = app.ConvertOneOff(ctx, 1, service.ConvertInput{})
	s.ok(err)
	_, err = app.ConvertOneOff(ctx, 1, service.ConvertInput{})
	s.is(err, domain.ErrInvalid)
	_, err = app.ConvertOneOff(ctx, 2, service.ConvertInput{Repository: ptr("")})
	s.ok(err)
	_, err = app.ConvertOneOff(ctx, 99, service.ConvertInput{})
	s.is(err, store.ErrNotFound)
	_, err = app.ResolveWork(ctx, "T-1")
	s.is(err, domain.ErrInvalid)
}
