package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

type taskCreateIn struct {
	MilestoneID        string `json:"milestone_id" jsonschema:"milestone ID, for example M-1"`
	Title              string `json:"title" jsonschema:"imperative task title"`
	Description        string `json:"description,omitempty" jsonschema:"what to change and how, with enough context for an agent that has not seen this conversation"`
	AcceptanceCriteria string `json:"acceptance_criteria,omitempty" jsonschema:"verifiable conditions, ideally tests, that show the task is done"`
	Position           int    `json:"position,omitempty" jsonschema:"order within the milestone; defaults to last"`
}

func (t *tools) taskCreate(ctx context.Context, _ *mcp.CallToolRequest, in taskCreateIn) (*mcp.CallToolResult, service.TaskView, error) {
	mID, err := domain.ParseID(domain.KindMilestone, in.MilestoneID)
	if err != nil {
		return nil, service.TaskView{}, err
	}
	v, err := t.svc.CreateTask(ctx, service.TaskInput{
		MilestoneID: mID, Title: in.Title, Description: in.Description,
		AcceptanceCriteria: in.AcceptanceCriteria, Position: in.Position,
	})
	return nil, v, t.toolError(err)
}

type taskQuickIn struct {
	Title              string `json:"title" jsonschema:"imperative task title"`
	Description        string `json:"description,omitempty" jsonschema:"what to change and how, with enough context for an agent that has not seen this conversation; give it together with acceptance_criteria or not at all"`
	AcceptanceCriteria string `json:"acceptance_criteria,omitempty" jsonschema:"verifiable conditions, ideally tests, that show the task is done; give it together with description or not at all"`
	Repository         string `json:"repository,omitempty" jsonschema:"name of the bound repository the task belongs to; omit for the primary repository"`
}

func (t *tools) taskQuick(ctx context.Context, _ *mcp.CallToolRequest, in taskQuickIn) (*mcp.CallToolResult, service.TaskView, error) {
	v, err := t.svc.CreateOneOff(ctx, service.OneOffInput{
		Title: in.Title, Description: in.Description, AcceptanceCriteria: in.AcceptanceCriteria, Repository: in.Repository,
	})
	return nil, v, t.toolError(err)
}

type taskConvertIn struct {
	ID         string  `json:"id" jsonschema:"task ID of the one-off task, for example T-12"`
	Repository *string `json:"repository,omitempty" jsonschema:"name of the bound repository the milestone belongs to; omit to keep the task's, empty for the primary"`
}

func (t *tools) taskConvert(ctx context.Context, _ *mcp.CallToolRequest, in taskConvertIn) (*mcp.CallToolResult, service.ConvertedOneOff, error) {
	id, err := domain.ParseID(domain.KindTask, in.ID)
	if err != nil {
		return nil, service.ConvertedOneOff{}, err
	}
	v, err := t.svc.ConvertOneOff(ctx, id, service.ConvertInput{Repository: in.Repository})
	return nil, v, t.toolError(err)
}

type taskListIn struct {
	MilestoneID     string   `json:"milestone_id,omitempty" jsonschema:"only this milestone"`
	InitiativeID    string   `json:"initiative_id,omitempty" jsonschema:"only this initiative"`
	Statuses        []string `json:"statuses,omitempty" jsonschema:"only these statuses: PROPOSED, TODO, IN_PROGRESS, BLOCKED, CANCELLED, DONE"`
	IncludeArchived bool     `json:"include_archived,omitempty" jsonschema:"also include archived initiatives and documents, and their contents"`
}

type taskList struct {
	Tasks []service.TaskView `json:"tasks"`
}

func (t *tools) taskList(ctx context.Context, _ *mcp.CallToolRequest, in taskListIn) (*mcp.CallToolResult, taskList, error) {
	mID, err := parseOptionalID(domain.KindMilestone, in.MilestoneID)
	if err != nil {
		return nil, taskList{}, err
	}
	iID, err := parseOptionalID(domain.KindInitiative, in.InitiativeID)
	if err != nil {
		return nil, taskList{}, err
	}
	var statuses []domain.Status
	for _, s := range in.Statuses {
		st, err := domain.ParseStatus(s)
		if err != nil {
			return nil, taskList{}, err
		}
		statuses = append(statuses, st)
	}
	tasks, err := t.svc.ListTasks(ctx, service.TaskFilter{MilestoneID: mID, InitiativeID: iID, Statuses: statuses, IncludeArchived: in.IncludeArchived})
	return nil, taskList{Tasks: tasks}, t.toolError(err)
}

func (t *tools) taskGet(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, service.TaskView, error) {
	id, err := domain.ParseID(domain.KindTask, in.ID)
	if err != nil {
		return nil, service.TaskView{}, err
	}
	v, err := t.svc.GetTask(ctx, id)
	return nil, v, t.toolError(err)
}

type taskUpdateIn struct {
	ID                 string  `json:"id" jsonschema:"task ID, for example T-1"`
	Title              *string `json:"title,omitempty" jsonschema:"new title"`
	Description        *string `json:"description,omitempty" jsonschema:"new description"`
	AcceptanceCriteria *string `json:"acceptance_criteria,omitempty" jsonschema:"new acceptance criteria"`
	Position           *int    `json:"position,omitempty" jsonschema:"new position, at least 1"`
}

func (t *tools) taskUpdate(ctx context.Context, _ *mcp.CallToolRequest, in taskUpdateIn) (*mcp.CallToolResult, service.TaskView, error) {
	id, err := domain.ParseID(domain.KindTask, in.ID)
	if err != nil {
		return nil, service.TaskView{}, err
	}
	v, err := t.svc.UpdateTask(ctx, id, service.TaskPatch{
		Title: in.Title, Description: in.Description, AcceptanceCriteria: in.AcceptanceCriteria, Position: in.Position,
	})
	return nil, v, t.toolError(err)
}

type taskSetStatusIn struct {
	ID     string `json:"id" jsonschema:"task ID, for example T-1"`
	Status string `json:"status" jsonschema:"target status: PROPOSED, TODO, IN_PROGRESS, BLOCKED, CANCELLED, or DONE"`
	Reason string `json:"reason,omitempty" jsonschema:"why; required for BLOCKED and recorded as a note"`
}

// A Stall Statute block is a success: the returned view shows BLOCKED and its notes.
func (t *tools) taskSetStatus(ctx context.Context, _ *mcp.CallToolRequest, in taskSetStatusIn) (*mcp.CallToolResult, service.TaskView, error) {
	id, err := domain.ParseID(domain.KindTask, in.ID)
	if err != nil {
		return nil, service.TaskView{}, err
	}
	to, err := domain.ParseStatus(in.Status)
	if err != nil {
		return nil, service.TaskView{}, err
	}
	v, err := t.svc.SetTaskStatus(ctx, id, to, in.Reason)
	return nil, v, t.toolError(err)
}

type taskAddNoteIn struct {
	ID   string `json:"id" jsonschema:"task ID, for example T-1"`
	Body string `json:"body" jsonschema:"the note"`
	Kind string `json:"kind,omitempty" jsonschema:"NOTE (default), ITERATION, KICKBACK, or SUGGESTION"`
}

func (t *tools) taskAddNote(ctx context.Context, _ *mcp.CallToolRequest, in taskAddNoteIn) (*mcp.CallToolResult, service.TaskView, error) {
	id, err := domain.ParseID(domain.KindTask, in.ID)
	if err != nil {
		return nil, service.TaskView{}, err
	}
	kind := domain.NoteGeneral
	if in.Kind != "" {
		if kind, err = domain.ParseNoteKind(in.Kind); err != nil {
			return nil, service.TaskView{}, err
		}
	}
	v, err := t.svc.AddTaskNote(ctx, id, kind, in.Body)
	return nil, v, t.toolError(err)
}

type taskNextIn struct {
	MilestoneID string `json:"milestone_id" jsonschema:"milestone ID, for example M-1"`
}

type taskNext struct {
	Task    *service.TaskView `json:"task" jsonschema:"the task to work on, or null when nothing is loopable"`
	Message string            `json:"message,omitempty" jsonschema:"set when task is null"`
}

func (t *tools) taskNext(ctx context.Context, _ *mcp.CallToolRequest, in taskNextIn) (*mcp.CallToolResult, taskNext, error) {
	mID, err := domain.ParseID(domain.KindMilestone, in.MilestoneID)
	if err != nil {
		return nil, taskNext{}, err
	}
	v, err := t.svc.NextTask(ctx, mID)
	if err != nil {
		return nil, taskNext{}, t.toolError(err)
	}
	if v == nil {
		return nil, taskNext{Message: "no IN_PROGRESS or TODO tasks remain in " + in.MilestoneID}, nil
	}
	return nil, taskNext{Task: v}, nil
}

func (t *tools) taskDelete(ctx context.Context, _ *mcp.CallToolRequest, in deleteIn) (*mcp.CallToolResult, service.DeleteView, error) {
	id, err := domain.ParseID(domain.KindTask, in.ID)
	if err != nil {
		return nil, service.DeleteView{}, err
	}
	v, err := t.svc.DeleteTask(ctx, id, in.Force)
	return nil, v, t.toolError(err)
}

type deleteNoteIn struct {
	ID string `json:"id" jsonschema:"note ID, for example N-3"`
}

func (t *tools) noteDelete(ctx context.Context, _ *mcp.CallToolRequest, in deleteNoteIn) (*mcp.CallToolResult, service.DeleteView, error) {
	id, err := domain.ParseID(domain.KindNote, in.ID)
	if err != nil {
		return nil, service.DeleteView{}, err
	}
	v, err := t.svc.DeleteNote(ctx, id)
	return nil, v, t.toolError(err)
}

func (t *tools) registerTasks(ts toolset) {
	addTool(ts, capWrite, &mcp.Tool{Name: "task_create", Annotations: write("Create task"),
		Description: "Create a task in a milestone. It starts PROPOSED; promote it to TODO with task_set_status once its description and acceptance criteria let an agent with no other context implement and verify it."}, t.taskCreate)
	addTool(ts, capWrite, &mcp.Tool{Name: "task_quick", Annotations: write("Create one-off task"),
		Description: "Create a one-off task, for work that does not need an initiative, such as a quick bugfix. " +
			"Give both a description and acceptance criteria to create it TODO, ready for the loop, or neither to create it PROPOSED. " +
			"The task ID is the only identifier."}, t.taskQuick)
	addTool(ts, capWrite, &mcp.Tool{Name: "task_convert", Annotations: write("Convert one-off task"),
		Description: "Turn a one-off task's hidden initiative and milestone into a real initiative and milestone, keeping their titles and everything else. " +
			"Returns the task, initiative and milestone. One way; use it when a one-off needs more than one task. " +
			"Refused for a task that is not a one-off and while " + t.claimed() + " on it."}, t.taskConvert)
	addTool(ts, capRead, &mcp.Tool{Name: "task_list", Annotations: readOnly("List tasks"),
		Description: "List tasks in loop order (milestone position, then task position), optionally for one milestone or initiative and filtered by status. One-off tasks are included; a one-off task has one_off true and no milestone_id. Tasks of archived initiatives are hidden unless include_archived is set."}, t.taskList)
	addTool(ts, capRead, &mcp.Tool{Name: "task_get", Annotations: readOnly("Get task"),
		Description: "Get a task with its notes, oldest first, and the statuses it may move to."}, t.taskGet)
	addTool(ts, capWrite, &mcp.Tool{Name: "task_update", Annotations: write("Update task"),
		Description: "Edit a task's title, description, acceptance criteria, or position. Omitted fields are unchanged. DONE and CANCELLED tasks cannot be edited."}, t.taskUpdate)
	addTool(ts, capWrite, &mcp.Tool{Name: "task_set_status", Annotations: write("Set task status"),
		Description: "Move a task to a new status. TODO requires a description and acceptance criteria; BLOCKED requires a reason. " +
			"A failed iteration (IN_PROGRESS to TODO) counts toward the stall threshold, after which the task is BLOCKED automatically."}, t.taskSetStatus)
	addTool(ts, capWrite, &mcp.Tool{Name: "task_add_note", Annotations: write("Add task note"),
		Description: "Append a note to a task. Use ITERATION notes to leave context for the next loop iteration, KICKBACK to explain a return to articulation, SUGGESTION for optional or unrequired work to put to a person."}, t.taskAddNote)
	addTool(ts, capRead, &mcp.Tool{Name: "task_next", Annotations: readOnly("Next task"),
		Description: "Get the task the loop should work on next in a milestone: an interrupted IN_PROGRESS task, else the first TODO. The task is null, with a message, when nothing is loopable."}, t.taskNext)
	addTool(ts, capWrite, &mcp.Tool{Name: "task_delete", Annotations: destructive("Delete task"),
		Description: deletePolicy + forcePolicy + "Cascades to the task's notes. " +
			"Refused without force when the task is IN_PROGRESS or DONE, and while " + t.claimed() + " on its milestone."}, t.taskDelete)
	addTool(ts, capWrite, &mcp.Tool{Name: "note_delete", Annotations: destructive("Delete task note"),
		Description: deletePolicy + "Takes a note ID such as N-3, shown by task_get. Removes only that note. " +
			"Refused while " + t.claimed() + " on the note's milestone."}, t.noteDelete)
}
