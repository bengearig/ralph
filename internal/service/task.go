package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

// TaskInput is the input of CreateTask. Position 0 places the task last in its
// milestone.
type TaskInput struct {
	MilestoneID                            int64
	Title, Description, AcceptanceCriteria string
	Position                               int
}

// TaskPatch changes the fields that are set.
type TaskPatch struct {
	Title, Description, AcceptanceCriteria *string
	Position                               *int
}

// TaskFilter selects tasks; zero fields match everything. Tasks of archived
// initiatives are listed only with IncludeArchived.
type TaskFilter struct {
	InitiativeID, MilestoneID int64
	Statuses                  []domain.Status
	IncludeArchived           bool
	// WithOriginIDs fills the views' OriginIDs.
	WithOriginIDs bool
}

func errNoMilestone() error {
	return fmt.Errorf("%w: a task needs a milestone", domain.ErrInvalid)
}

// CreateTask creates a PROPOSED task. It returns ErrArchived when the
// milestone's initiative is archived and an error wrapping domain.ErrInvalid
// for a blank title or a negative position.
func (s *Service) CreateTask(ctx context.Context, in TaskInput) (TaskView, error) {
	if err := s.loopScope.RefuseTask(in.MilestoneID); err != nil {
		return TaskView{}, err
	}
	if err := domain.RequireText("title", in.Title); err != nil {
		return TaskView{}, err
	}
	if in.Position < 0 {
		return TaskView{}, fmt.Errorf("%w: position must not be negative", domain.ErrInvalid)
	}
	if in.MilestoneID == 0 {
		return TaskView{}, errNoMilestone()
	}
	var view TaskView
	err := s.InTx(ctx, func(tx *Service) error {
		if err := tx.CheckMilestoneWritable(ctx, in.MilestoneID); err != nil {
			return err
		}
		_, mi, err := tx.ownMilestone(ctx, in.MilestoneID)
		if err != nil {
			return err
		}
		pos := in.Position
		if pos == 0 {
			next, err := tx.nextTaskPosition(ctx, in.MilestoneID)
			if err != nil {
				return err
			}
			pos = next
		}
		t := domain.Task{
			MilestoneID:        in.MilestoneID,
			Title:              strings.TrimSpace(in.Title),
			Description:        strings.TrimSpace(in.Description),
			AcceptanceCriteria: strings.TrimSpace(in.AcceptanceCriteria),
			Status:             domain.StatusProposed,
			Position:           pos,
		}
		view, err = tx.insertTask(ctx, &t, mi)
		return err
	})
	return view, err
}

// insertTask stores t under its milestone of parent, then indexes and records
// it. It must run in a transaction.
func (s *Service) insertTask(ctx context.Context, t *domain.Task, parent domain.Initiative) (TaskView, error) {
	before, err := s.derivedStatus(ctx, t.MilestoneID)
	if err != nil {
		return TaskView{}, err
	}
	if err := s.store.CreateTask(ctx, t); err != nil {
		return TaskView{}, err
	}
	if err := s.chunk(ctx, taskItem(*t, parent.ID)); err != nil {
		return TaskView{}, err
	}
	view := taskView(*t, nil, !parent.ArchivedAt.IsZero(), parent.Implicit)
	if err := s.fillOneOff(ctx, &view, *t); err != nil {
		return TaskView{}, err
	}
	if err := s.record(ctx, event.TaskCreated, domain.KindTask, t.ID, view, event.Change{}); err != nil {
		return TaskView{}, err
	}
	return view, s.recordMilestoneStatus(ctx, t.MilestoneID, before)
}

// recordTaskUpdated records task.updated with the task of parent as given.
func (s *Service) recordTaskUpdated(ctx context.Context, t domain.Task, parent domain.Initiative, previousTitle string) (TaskView, error) {
	view, err := s.updatedTaskView(ctx, t, parent)
	if err != nil {
		return TaskView{}, err
	}
	return view, s.record(ctx, event.TaskUpdated, domain.KindTask, t.ID, view, renamed(previousTitle, t.Title))
}

// updatedTaskView is the view an update of parent's task returns.
func (s *Service) updatedTaskView(ctx context.Context, t domain.Task, parent domain.Initiative) (TaskView, error) {
	view := taskView(t, nil, !parent.ArchivedAt.IsZero(), parent.Implicit)
	err := s.fillOneOff(ctx, &view, t)
	return view, err
}

// recordTaskStatus records task.status_changed with the task as stored.
func (s *Service) recordTaskStatus(ctx context.Context, id int64, from, to domain.Status) (TaskView, error) {
	view, err := s.GetTask(ctx, id)
	if err != nil {
		return TaskView{}, err
	}
	change := event.Change{From: string(from), To: string(to)}
	return view, s.record(ctx, event.TaskStatusChanged, domain.KindTask, id, view, change)
}

// OneOffInput is the input of CreateOneOff. A description and acceptance
// criteria both given create the task TODO; both blank create it PROPOSED. An
// empty Repository is the primary repository.
type OneOffInput struct {
	Title, Description, AcceptanceCriteria string
	Repository                             string
}

// CreateOneOff creates a task with the implicit initiative and milestone that
// hold it, in one transaction. It returns an error wrapping domain.ErrInvalid
// for a blank title, an unknown repository or exactly one of description and
// acceptance criteria.
func (s *Service) CreateOneOff(ctx context.Context, in OneOffInput) (TaskView, error) {
	if err := s.loopScope.Refuse("a one-off task"); err != nil {
		return TaskView{}, err
	}
	if err := domain.RequireText("title", in.Title); err != nil {
		return TaskView{}, err
	}
	title := strings.TrimSpace(in.Title)
	desc := strings.TrimSpace(in.Description)
	criteria := strings.TrimSpace(in.AcceptanceCriteria)
	if (desc == "") != (criteria == "") {
		return TaskView{}, fmt.Errorf("%w: a one-off needs both a description and acceptance criteria, or neither", domain.ErrInvalid)
	}
	t := domain.Task{
		Title:              title,
		Description:        desc,
		AcceptanceCriteria: criteria,
		Status:             domain.StatusProposed,
		Position:           1,
	}
	if desc != "" {
		probe := t
		if err := probe.CheckTransition(domain.StatusTodo, ""); err != nil {
			return TaskView{}, err
		}
		t.Status = domain.StatusTodo
	}
	return s.createOneOff(ctx, t, nil, in.Repository)
}

// createOneOff creates the task with the implicit initiative and milestone
// that hold it, linking the hidden initiative to src when given, and records
// task.created alone. It runs in its own transaction.
func (s *Service) createOneOff(ctx context.Context, t domain.Task, src *domain.InitiativeSource, repository string) (TaskView, error) {
	var view TaskView
	err := s.InTx(ctx, func(tx *Service) error {
		i := domain.Initiative{ProjectID: tx.projectID, Title: t.Title, Brief: t.Description, Implicit: true}
		if err := tx.insertInitiative(ctx, &i, ""); err != nil {
			return err
		}
		repo, err := tx.repositoryRef(ctx, repository)
		if err != nil {
			return err
		}
		m := domain.Milestone{InitiativeID: i.ID, RepositoryID: repo, Title: t.Title, Position: 1}
		if err := tx.insertMilestone(ctx, &m, "", true); err != nil {
			return err
		}
		t.MilestoneID = m.ID
		if err := tx.store.CreateTask(ctx, &t); err != nil {
			return err
		}
		if err := tx.chunk(ctx, taskItem(t, i.ID)); err != nil {
			return err
		}
		view = taskView(t, nil, false, true)
		if view.Repository, err = tx.repositoryName(ctx, repo); err != nil {
			return err
		}
		if src != nil {
			link := *src
			link.InitiativeID = i.ID
			if err := tx.store.CreateInitiativeSource(ctx, &link); err != nil {
				return err
			}
			sv := sourceView(link)
			view.Source = &sv
		}
		return tx.record(ctx, event.TaskCreated, domain.KindTask, t.ID, view, event.Change{})
	})
	return view, err
}

// GetTask returns the task with its notes, oldest first, or store.ErrNotFound
// when it is not in the service's project.
func (s *Service) GetTask(ctx context.Context, id int64) (TaskView, error) {
	t, _, i, err := s.ownTask(ctx, id)
	if err != nil {
		return TaskView{}, err
	}
	notes, err := s.store.ListTaskNotes(ctx, id)
	if err != nil {
		return TaskView{}, err
	}
	v := taskView(t, notes, !i.ArchivedAt.IsZero(), i.Implicit)
	if err := s.fillOneOff(ctx, &v, t); err != nil {
		return TaskView{}, err
	}
	if v.Card, err = s.newCardReader(false).view(ctx, domain.KindTask, id); err != nil {
		return TaskView{}, err
	}
	if v.OriginIDs, err = s.originIDs(ctx, domain.KindTask, id); err != nil {
		return TaskView{}, err
	}
	return v, nil
}

// ListTasks returns tasks without notes in loop order: by initiative, milestone
// position, task position, then ID. An unknown milestone or initiative is
// store.ErrNotFound.
func (s *Service) ListTasks(ctx context.Context, f TaskFilter) ([]TaskView, error) {
	if f.MilestoneID != 0 {
		if _, _, err := s.ownMilestone(ctx, f.MilestoneID); err != nil {
			return nil, err
		}
	}
	if f.InitiativeID != 0 {
		if _, err := s.ownInitiative(ctx, f.InitiativeID); err != nil {
			return nil, err
		}
	}
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{
		ProjectID:       s.projectID,
		InitiativeID:    f.InitiativeID,
		MilestoneID:     f.MilestoneID,
		Statuses:        f.Statuses,
		ExcludeArchived: !f.IncludeArchived,
	})
	if err != nil {
		return nil, err
	}
	archived, err := s.archivedMilestones(ctx)
	if err != nil {
		return nil, err
	}
	oneOff, err := s.oneOffMilestones(ctx)
	if err != nil {
		return nil, err
	}
	var origins map[int64][]OriginIDView
	if f.WithOriginIDs {
		if origins, err = s.taskOriginIDs(ctx); err != nil {
			return nil, err
		}
	}
	views := make([]TaskView, 0, len(tasks))
	cards := s.newCardReader(true)
	for _, t := range tasks {
		v := taskView(t, nil, archived[t.MilestoneID], oneOff[t.MilestoneID])
		if err := s.fillOneOff(ctx, &v, t); err != nil {
			return nil, err
		}
		if v.Card, err = cards.view(ctx, domain.KindTask, t.ID); err != nil {
			return nil, err
		}
		v.OriginIDs = origins[t.ID]
		views = append(views, v)
	}
	return views, nil
}

// oneOffMilestones is the set of the project's milestones that belong to
// implicit initiatives.
func (s *Service) oneOffMilestones(ctx context.Context) (map[int64]bool, error) {
	ms, err := s.store.ListMilestones(ctx, store.MilestoneFilter{ProjectID: s.projectID, Implicit: store.ImplicitOnly})
	if err != nil {
		return nil, err
	}
	out := make(map[int64]bool, len(ms))
	for _, m := range ms {
		out[m.ID] = true
	}
	return out, nil
}

// archivedMilestones maps each milestone of the project to whether its
// initiative is archived.
func (s *Service) archivedMilestones(ctx context.Context) (map[int64]bool, error) {
	is, err := s.store.ListInitiatives(ctx, store.InitiativeFilter{ProjectID: s.projectID})
	if err != nil {
		return nil, err
	}
	initArchived := make(map[int64]bool, len(is))
	for _, i := range is {
		initArchived[i.ID] = !i.ArchivedAt.IsZero()
	}
	ms, err := s.store.ListMilestones(ctx, store.MilestoneFilter{ProjectID: s.projectID})
	if err != nil {
		return nil, err
	}
	out := make(map[int64]bool, len(ms))
	for _, m := range ms {
		out[m.ID] = initArchived[m.InitiativeID]
	}
	return out, nil
}

// UpdateTask applies the patch. It returns ErrArchived when the initiative is
// archived and an error wrapping domain.ErrInvalid for a blank title, a
// position below 1, a DONE or CANCELLED task, or a task past PROPOSED left
// without a description or acceptance criteria. A patch that changes nothing
// records no event.
func (s *Service) UpdateTask(ctx context.Context, id int64, p TaskPatch) (TaskView, error) {
	var view TaskView
	err := s.InTx(ctx, func(tx *Service) error {
		t, m, i, err := tx.ownTask(ctx, id)
		if err != nil {
			return err
		}
		if err := tx.requireWritable(ctx, domain.KindTask, id); err != nil {
			return err
		}
		if t.Status == domain.StatusDone || t.Status == domain.StatusCancelled {
			return fmt.Errorf("%w: %s is %s and can no longer be edited", domain.ErrInvalid, domain.FormatID(domain.KindTask, id), t.Status)
		}
		unpatched := t
		before, err := tx.derivedStatus(ctx, t.MilestoneID)
		if err != nil {
			return err
		}
		if p.Title != nil {
			if err := domain.RequireText("title", *p.Title); err != nil {
				return err
			}
			t.Title = strings.TrimSpace(*p.Title)
		}
		if p.Description != nil {
			t.Description = strings.TrimSpace(*p.Description)
		}
		if p.AcceptanceCriteria != nil {
			t.AcceptanceCriteria = strings.TrimSpace(*p.AcceptanceCriteria)
		}
		if p.Position != nil {
			if *p.Position < 1 {
				return fmt.Errorf("%w: position must be at least 1", domain.ErrInvalid)
			}
			t.Position = *p.Position
		}
		if t.Status != domain.StatusProposed && (t.Description == "" || t.AcceptanceCriteria == "") {
			return fmt.Errorf("%w: %s is %s and needs a description and acceptance criteria; move it back to PROPOSED first",
				domain.ErrInvalid, domain.FormatID(domain.KindTask, id), t.Status)
		}
		if t == unpatched {
			view, err = tx.updatedTaskView(ctx, t, i)
			return err
		}
		if err := tx.store.UpdateTask(ctx, &t); err != nil {
			return err
		}
		if err := tx.chunk(ctx, taskItem(t, m.InitiativeID)); err != nil {
			return err
		}
		if view, err = tx.recordTaskUpdated(ctx, t, i, unpatched.Title); err != nil {
			return err
		}
		return tx.recordMilestoneStatus(ctx, t.MilestoneID, before)
	})
	return view, err
}

// SetTaskStatus moves the task along the lifecycle and records the reason as a
// note. Moving IN_PROGRESS to TODO when the failure count reaches the stall
// threshold blocks the task instead (the Stall Statute). Refused transitions
// wrap domain.ErrInvalid and domain.ErrInvalidTransition.
func (s *Service) SetTaskStatus(ctx context.Context, id int64, to domain.Status, reason string) (TaskView, error) {
	to, err := domain.ParseStatus(string(to))
	if err != nil {
		return TaskView{}, err
	}
	var view TaskView
	err = s.InTx(ctx, func(tx *Service) error {
		t, _, _, err := tx.ownTask(ctx, id)
		if err != nil {
			return err
		}
		if err := tx.requireWritable(ctx, domain.KindTask, id); err != nil {
			return err
		}
		if err := t.CheckTransition(to, reason); err != nil {
			return fmt.Errorf("%w: %w", domain.ErrInvalid, err)
		}
		before, err := tx.derivedStatus(ctx, t.MilestoneID)
		if err != nil {
			return err
		}
		from := t.Status
		reason = strings.TrimSpace(reason)
		t.ApplyTransition(to, reason)
		if from == domain.StatusInProgress && to == domain.StatusTodo && t.Stalled(tx.stallThreshold) {
			last := reason
			reason = fmt.Sprintf("Stall Statute: %d consecutive failed iterations", t.FailureCount)
			if last != "" {
				reason += "; last: " + last
			}
			to = domain.StatusBlocked
			t.ApplyTransition(to, reason)
		}
		if err := tx.store.UpdateTask(ctx, &t); err != nil {
			return err
		}
		if reason != "" {
			n := domain.TaskNote{
				TaskID: id,
				Kind:   domain.TransitionNoteKind(from, to),
				Body:   fmt.Sprintf("%s → %s: %s", from, to, reason),
			}
			if err := tx.store.AddTaskNote(ctx, &n); err != nil {
				return err
			}
		}
		if view, err = tx.recordTaskStatus(ctx, id, from, to); err != nil {
			return err
		}
		return tx.recordMilestoneStatus(ctx, t.MilestoneID, before)
	})
	return view, err
}

// AddTaskNote appends a note and returns the task with its notes.
func (s *Service) AddTaskNote(ctx context.Context, id int64, kind domain.NoteKind, body string) (TaskView, error) {
	body = strings.TrimSpace(body)
	if err := domain.RequireText("body", body); err != nil {
		return TaskView{}, err
	}
	var view TaskView
	err := s.InTx(ctx, func(tx *Service) error {
		if _, _, _, err := tx.ownTask(ctx, id); err != nil {
			return err
		}
		if err := tx.requireWritable(ctx, domain.KindTask, id); err != nil {
			return err
		}
		n := domain.TaskNote{TaskID: id, Kind: kind, Body: body}
		if err := tx.store.AddTaskNote(ctx, &n); err != nil {
			return err
		}
		var err error
		view, err = tx.GetTask(ctx, id)
		return err
	})
	return view, err
}

// NextTask returns the milestone's first IN_PROGRESS task by position, else
// its first TODO task, else nil. It returns ErrArchived when the milestone's
// initiative is archived.
func (s *Service) NextTask(ctx context.Context, milestoneID int64) (*TaskView, error) {
	// A read, which an archived project allows.
	if _, _, err := s.ownMilestone(ctx, milestoneID); err != nil {
		return nil, err
	}
	if err := s.requireWritable(ctx, domain.KindMilestone, milestoneID); err != nil {
		return nil, err
	}
	for _, st := range []domain.Status{domain.StatusInProgress, domain.StatusTodo} {
		tasks, err := s.store.ListTasks(ctx, store.TaskFilter{
			ProjectID: s.projectID, MilestoneID: milestoneID, Statuses: []domain.Status{st},
		})
		if err != nil {
			return nil, err
		}
		if len(tasks) > 0 {
			v, err := s.GetTask(ctx, tasks[0].ID)
			if err != nil {
				return nil, err
			}
			return &v, nil
		}
	}
	return nil, nil
}
