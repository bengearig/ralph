package remote

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

// listQuery holds the parameters of a list that has the options.
func listQuery(opts service.ListOptions) url.Values {
	q := url.Values{}
	if opts.IncludeArchived {
		q.Set("include_archived", "true")
	}
	return q
}

func setID(q url.Values, name string, kind domain.Kind, id int64) {
	if id != 0 {
		q.Set(name, domain.FormatID(kind, id))
	}
}

// CreateInitiative creates an initiative.
func (c *Client) CreateInitiative(ctx context.Context, in service.InitiativeInput) (service.InitiativeView, error) {
	if err := c.loopScope.Refuse("an initiative"); err != nil {
		return service.InitiativeView{}, err
	}
	return post[service.InitiativeView](ctx, c, "/initiatives", struct {
		Title      string `json:"title"`
		Slug       string `json:"slug,omitempty"`
		Brief      string `json:"brief,omitempty"`
		ParentCard string `json:"parent_card,omitempty"`
		Sprint     string `json:"sprint,omitempty"`
	}{in.Title, in.Slug, in.Brief, in.ParentCard, in.Sprint})
}

// GetInitiative returns an initiative.
func (c *Client) GetInitiative(ctx context.Context, id int64) (service.InitiativeView, error) {
	return getOne[service.InitiativeView](ctx, c, c.workPrefix()+itemPath(domain.KindInitiative, id))
}

// ListInitiatives returns the project's initiatives.
func (c *Client) ListInitiatives(ctx context.Context, opts service.ListOptions) ([]service.InitiativeView, error) {
	return listAll[service.InitiativeView](ctx, c, "/initiatives", listQuery(opts))
}

// UpdateInitiative applies the patch.
func (c *Client) UpdateInitiative(ctx context.Context, id int64, p service.InitiativePatch) (service.InitiativeView, error) {
	return patch[service.InitiativeView](ctx, c, itemPath(domain.KindInitiative, id), struct {
		Title      *string `json:"title,omitempty"`
		Brief      *string `json:"brief,omitempty"`
		ParentCard *string `json:"parent_card,omitempty"`
		Sprint     *string `json:"sprint,omitempty"`
	}{p.Title, p.Brief, p.ParentCard, p.Sprint})
}

// ArchiveInitiative archives an initiative. Without a needed choice it returns
// a *service.DocumentChoiceError.
func (c *Client) ArchiveInitiative(ctx context.Context, id int64, choice service.DocumentChoice) (service.InitiativeView, error) {
	var promote any
	switch {
	case choice.All:
		promote = "all"
	case choice.None:
		promote = "none"
	case len(choice.IDs) > 0:
		ids := make([]string, len(choice.IDs))
		for i, d := range choice.IDs {
			ids[i] = domain.FormatID(domain.KindDocument, d)
		}
		promote = ids
	}
	return post[service.InitiativeView](ctx, c, itemPath(domain.KindInitiative, id)+"/archive", struct {
		Promote any `json:"promote,omitempty"`
	}{promote})
}

// UnarchiveInitiative unarchives an initiative.
func (c *Client) UnarchiveInitiative(ctx context.Context, id int64) (service.InitiativeView, error) {
	return post[service.InitiativeView](ctx, c, itemPath(domain.KindInitiative, id)+"/unarchive", nil)
}

// remove deletes the resource at path, or with dryRun says what that would
// remove.
func (c *Client) remove(ctx context.Context, path string, force, dryRun bool) (service.DeleteView, error) {
	q := url.Values{}
	if force {
		q.Set("force", "true")
	}
	if dryRun {
		q.Set("dry_run", "true")
	}
	return fetch[service.DeleteView](ctx, c, request{method: http.MethodDelete, path: path, query: q})
}

// DeleteInitiative deletes an initiative.
func (c *Client) DeleteInitiative(ctx context.Context, id int64, force bool) (service.DeleteView, error) {
	return c.remove(ctx, itemPath(domain.KindInitiative, id), force, false)
}

// DeleteMilestone deletes a milestone.
func (c *Client) DeleteMilestone(ctx context.Context, id int64, force bool) (service.DeleteView, error) {
	return c.remove(ctx, itemPath(domain.KindMilestone, id), force, false)
}

// DeleteTask deletes a task.
func (c *Client) DeleteTask(ctx context.Context, id int64, force bool) (service.DeleteView, error) {
	return c.remove(ctx, itemPath(domain.KindTask, id), force, false)
}

// DeleteNote deletes a task note.
func (c *Client) DeleteNote(ctx context.Context, id int64) (service.DeleteView, error) {
	return c.remove(ctx, itemPath(domain.KindNote, id), false, false)
}

// PreviewDelete says what deleting the resource would remove.
func (c *Client) PreviewDelete(ctx context.Context, kind domain.Kind, id int64, force bool) (service.DeleteView, error) {
	switch kind {
	case domain.KindInitiative, domain.KindMilestone, domain.KindTask:
		return c.remove(ctx, itemPath(kind, id), force, true)
	case domain.KindDocument, domain.KindNote:
		return c.remove(ctx, itemPath(kind, id), false, true)
	}
	return service.DeleteView{}, newError("invalid input: cannot delete a "+string(kind), domain.ErrInvalid)
}

// nonNilIDs keeps an empty list from being sent as null.
func nonNilIDs(ids []int64) []int64 { return append([]int64{}, ids...) }

// CreateMilestone creates a milestone.
func (c *Client) CreateMilestone(ctx context.Context, in service.MilestoneInput) (service.MilestoneView, error) {
	if err := c.loopScope.Refuse("a milestone"); err != nil {
		return service.MilestoneView{}, err
	}
	return post[service.MilestoneView](ctx, c, "/milestones", struct {
		InitiativeID int64   `json:"initiative_id"`
		Title        string  `json:"title"`
		Slug         string  `json:"slug,omitempty"`
		Description  string  `json:"description,omitempty"`
		Position     int     `json:"position,omitempty"`
		DependsOn    []int64 `json:"depends_on,omitempty"`
		Repository   string  `json:"repository,omitempty"`
	}{in.InitiativeID, in.Title, in.Slug, in.Description, in.Position, in.DependsOn, in.Repository})
}

// GetMilestone returns a milestone.
func (c *Client) GetMilestone(ctx context.Context, id int64) (service.MilestoneView, error) {
	return getOne[service.MilestoneView](ctx, c, c.workPrefix()+itemPath(domain.KindMilestone, id))
}

func (c *Client) listMilestones(ctx context.Context, path string, initiativeID int64, opts service.ListOptions) ([]service.MilestoneView, error) {
	q := listQuery(opts)
	setID(q, "initiative_id", domain.KindInitiative, initiativeID)
	return listAll[service.MilestoneView](ctx, c, path, q)
}

// ListMilestones returns the milestones of an initiative, or of all when
// initiativeID is 0.
func (c *Client) ListMilestones(ctx context.Context, initiativeID int64, opts service.ListOptions) ([]service.MilestoneView, error) {
	return c.listMilestones(ctx, c.workPrefix()+"/milestones", initiativeID, opts)
}

// UpdateMilestone applies the patch.
func (c *Client) UpdateMilestone(ctx context.Context, id int64, p service.MilestonePatch) (service.MilestoneView, error) {
	var dependsOn *[]int64
	if p.DependsOn != nil {
		ids := nonNilIDs(*p.DependsOn)
		dependsOn = &ids
	}
	return patch[service.MilestoneView](ctx, c, itemPath(domain.KindMilestone, id), struct {
		Title       *string  `json:"title,omitempty"`
		Description *string  `json:"description,omitempty"`
		Position    *int     `json:"position,omitempty"`
		DependsOn   *[]int64 `json:"depends_on,omitempty"`
		Repository  *string  `json:"repository,omitempty"`
	}{p.Title, p.Description, p.Position, dependsOn, p.Repository})
}

// CreateTask creates a task.
func (c *Client) CreateTask(ctx context.Context, in service.TaskInput) (service.TaskView, error) {
	if err := c.loopScope.RefuseTask(in.MilestoneID); err != nil {
		return service.TaskView{}, err
	}
	return post[service.TaskView](ctx, c, "/tasks", struct {
		MilestoneID        int64  `json:"milestone_id"`
		Title              string `json:"title"`
		Description        string `json:"description,omitempty"`
		AcceptanceCriteria string `json:"acceptance_criteria,omitempty"`
		Position           int    `json:"position,omitempty"`
	}{in.MilestoneID, in.Title, in.Description, in.AcceptanceCriteria, in.Position})
}

// CreateOneOff creates a one-off task.
func (c *Client) CreateOneOff(ctx context.Context, in service.OneOffInput) (service.TaskView, error) {
	if err := c.loopScope.Refuse("a one-off task"); err != nil {
		return service.TaskView{}, err
	}
	return post[service.TaskView](ctx, c, "/one-off-tasks", struct {
		Title              string `json:"title"`
		Description        string `json:"description,omitempty"`
		AcceptanceCriteria string `json:"acceptance_criteria,omitempty"`
		Repository         string `json:"repository,omitempty"`
	}{in.Title, in.Description, in.AcceptanceCriteria, in.Repository})
}

// ConvertOneOff turns a one-off task into an initiative of its own.
func (c *Client) ConvertOneOff(ctx context.Context, taskID int64, in service.ConvertInput) (service.ConvertedOneOff, error) {
	if err := c.loopScope.Refuse("an initiative from a one-off task"); err != nil {
		return service.ConvertedOneOff{}, err
	}
	return post[service.ConvertedOneOff](ctx, c, itemPath(domain.KindTask, taskID)+"/convert", struct {
		Repository *string `json:"repository,omitempty"`
	}{in.Repository})
}

// GetTask returns a task with its notes.
func (c *Client) GetTask(ctx context.Context, id int64) (service.TaskView, error) {
	return getOne[service.TaskView](ctx, c, itemPath(domain.KindTask, id))
}

func (c *Client) listTasks(ctx context.Context, path string, f service.TaskFilter) ([]service.TaskView, error) {
	q := listQuery(service.ListOptions{IncludeArchived: f.IncludeArchived})
	setID(q, "initiative_id", domain.KindInitiative, f.InitiativeID)
	setID(q, "milestone_id", domain.KindMilestone, f.MilestoneID)
	for _, s := range f.Statuses {
		q.Add("statuses", string(s))
	}
	if f.WithOriginIDs {
		q.Set("origin_ids", strconv.FormatBool(true))
	}
	return listAll[service.TaskView](ctx, c, path, q)
}

// ListTasks returns the tasks that pass the filter.
func (c *Client) ListTasks(ctx context.Context, f service.TaskFilter) ([]service.TaskView, error) {
	return c.listTasks(ctx, c.workPrefix()+"/tasks", f)
}

// NextTask returns the task to work next in a milestone, or nil when there is
// none.
func (c *Client) NextTask(ctx context.Context, milestoneID int64) (*service.TaskView, error) {
	v, err := getOne[service.TaskView](ctx, c, c.workPrefix()+itemPath(domain.KindMilestone, milestoneID)+"/next-task")
	if errors.Is(err, store.ErrNotFound) {
		// The server says the same of a missing milestone.
		if _, missing := c.GetMilestone(ctx, milestoneID); missing != nil {
			return nil, missing
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// UpdateTask applies the patch.
func (c *Client) UpdateTask(ctx context.Context, id int64, p service.TaskPatch) (service.TaskView, error) {
	return patch[service.TaskView](ctx, c, itemPath(domain.KindTask, id), struct {
		Title              *string `json:"title,omitempty"`
		Description        *string `json:"description,omitempty"`
		AcceptanceCriteria *string `json:"acceptance_criteria,omitempty"`
		Position           *int    `json:"position,omitempty"`
	}{p.Title, p.Description, p.AcceptanceCriteria, p.Position})
}

// SetTaskStatus moves a task to a status.
func (c *Client) SetTaskStatus(ctx context.Context, id int64, to domain.Status, reason string) (service.TaskView, error) {
	return post[service.TaskView](ctx, c, itemPath(domain.KindTask, id)+"/status", struct {
		Status domain.Status `json:"status"`
		Reason string        `json:"reason,omitempty"`
	}{to, reason})
}

// AddTaskNote appends a note to a task.
func (c *Client) AddTaskNote(ctx context.Context, id int64, kind domain.NoteKind, body string) (service.TaskView, error) {
	return post[service.TaskView](ctx, c, itemPath(domain.KindTask, id)+"/notes", struct {
		Body string          `json:"body"`
		Kind domain.NoteKind `json:"kind"`
	}{body, kind})
}

// WorkMilestone is GetMilestone for any work, a one-off's included.
func (c *Client) WorkMilestone(ctx context.Context, id int64) (service.MilestoneView, error) {
	return getOne[service.MilestoneView](ctx, c, "/work"+itemPath(domain.KindMilestone, id))
}

// WorkMilestones is ListMilestones for any work.
func (c *Client) WorkMilestones(ctx context.Context, initiativeID int64, opts service.ListOptions) ([]service.MilestoneView, error) {
	return c.listMilestones(ctx, "/work/milestones", initiativeID, opts)
}

// WorkTasks is ListTasks for any work.
func (c *Client) WorkTasks(ctx context.Context, f service.TaskFilter) ([]service.TaskView, error) {
	return c.listTasks(ctx, "/work/tasks", f)
}

// workBody is the API's view of service.Work.
type workBody struct {
	DisplayID   string      `json:"display_id"`
	MilestoneID string      `json:"milestone_id"`
	TaskID      string      `json:"task_id"`
	OneOff      bool        `json:"one_off"`
	Initiative  workRefBody `json:"initiative"`
	Milestone   workRefBody `json:"milestone"`
}

type workRefBody struct {
	ID    string `json:"id"`
	Slug  string `json:"slug"`
	Title string `json:"title"`
}

// optionalID parses an ID the server sends, 0 when it sends none.
func optionalID(kind domain.Kind, id string) (int64, error) {
	if id == "" {
		return 0, nil
	}
	n, err := domain.ParseID(kind, id)
	if err != nil {
		// Not wrapped: the server's answer is at fault, not the caller's input.
		return 0, errors.New("reading the server's answer: " + err.Error())
	}
	return n, nil
}

func (c *Client) work(ctx context.Context, path string) (service.Work, error) {
	b, err := getOne[workBody](ctx, c, path)
	if err != nil {
		return service.Work{}, err
	}
	w := service.Work{
		DisplayID: b.DisplayID, OneOff: b.OneOff,
		Initiative: service.WorkRef(b.Initiative), Milestone: service.WorkRef(b.Milestone),
	}
	if w.MilestoneID, err = optionalID(domain.KindMilestone, b.MilestoneID); err != nil {
		return service.Work{}, err
	}
	if w.TaskID, err = optionalID(domain.KindTask, b.TaskID); err != nil {
		return service.Work{}, err
	}
	return w, nil
}

// userPath is the path below prefix that names what a person typed.
func userPath(prefix, id string) (string, error) {
	if !isSegment(id) {
		return "", newError("invalid input: "+strconv.Quote(id)+" is not an ID", domain.ErrInvalid)
	}
	return prefix + url.PathEscape(id), nil
}

// ResolveWork turns "M-n" or "T-n" into what a run works on.
func (c *Client) ResolveWork(ctx context.Context, id string) (service.Work, error) {
	path, err := userPath("/work/", id)
	if err != nil {
		return service.Work{}, err
	}
	return c.work(ctx, path)
}

// WorkOf returns the work a milestone belongs to.
func (c *Client) WorkOf(ctx context.Context, milestoneID int64) (service.Work, error) {
	return c.work(ctx, "/work"+itemPath(domain.KindMilestone, milestoneID)+"/ref")
}

// Status returns the project's progress.
func (c *Client) Status(ctx context.Context, initiativeID int64, opts service.ListOptions) (service.StatusView, error) {
	q := listQuery(opts)
	setID(q, "initiative_id", domain.KindInitiative, initiativeID)
	return fetch[service.StatusView](ctx, c, request{method: http.MethodGet, path: "/status", query: q})
}

// CheckReceive judges the loop session of this clone, which the server cannot
// see.
func (c *Client) CheckReceive(asTask bool) error {
	return c.loopScope.RefuseReceive(asTask)
}

// CheckInitiativeWritable refuses an archived initiative.
func (c *Client) CheckInitiativeWritable(ctx context.Context, id int64) error {
	return c.get(ctx, itemPath(domain.KindInitiative, id)+"/writable", nil, nil)
}

// CheckMilestoneWritable refuses a milestone of an archived initiative.
func (c *Client) CheckMilestoneWritable(ctx context.Context, id int64) error {
	return c.get(ctx, c.workPrefix()+itemPath(domain.KindMilestone, id)+"/writable", nil, nil)
}
