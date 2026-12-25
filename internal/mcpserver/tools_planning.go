package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/loop"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

type idIn struct {
	ID string `json:"id" jsonschema:"entity ID, for example I-1, M-2, T-3, or D-4"`
}

type deleteIn struct {
	ID    string `json:"id" jsonschema:"entity ID, for example M-2"`
	Force bool   `json:"force,omitempty" jsonschema:"delete despite the cascade or task progress; only with the user's explicit approval"`
}

func parseIDs(k domain.Kind, field string, raw []string) ([]int64, error) {
	ids := []int64{}
	for _, r := range raw {
		id, err := domain.ParseID(k, r)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", field, err)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

type initiativeCreateIn struct {
	Title string `json:"title" jsonschema:"short title for the initiative"`
	Brief string `json:"brief,omitempty" jsonschema:"the instructions exactly as received"`
	Slug  string `json:"slug,omitempty" jsonschema:"optional slug; derived from title when omitted"`

	ParentCard string `json:"parent_card,omitempty" jsonschema:"key of an existing tracker card the initiative's card goes under, such as PROJ-123; only when the user names it, never guessed"`
	Sprint     string `json:"sprint,omitempty" jsonschema:"name of the sprint the milestone cards go to; only when the user names it, never guessed"`
}

// initiativeCreateOut adds MCP-only guidance to the shared view.
type initiativeCreateOut struct {
	service.InitiativeView
	ConfirmOutline bool `json:"confirm_outline" jsonschema:"true: ask the user to approve the outline before creating milestones and tasks; false: show the outline and create it right away"`
}

func (t *tools) initiativeCreate(ctx context.Context, _ *mcp.CallToolRequest, in initiativeCreateIn) (*mcp.CallToolResult, initiativeCreateOut, error) {
	v, err := t.svc.CreateInitiative(ctx, service.InitiativeInput{Title: in.Title, Brief: in.Brief, Slug: in.Slug, ParentCard: in.ParentCard, Sprint: in.Sprint})
	if err != nil {
		return nil, initiativeCreateOut{}, t.toolError(err)
	}
	return nil, initiativeCreateOut{InitiativeView: v, ConfirmOutline: t.confirmOutline}, nil
}

type initiativeListIn struct {
	IncludeArchived bool `json:"include_archived,omitempty" jsonschema:"also include archived initiatives and documents, and their contents"`
}

type initiativeList struct {
	Initiatives []service.InitiativeView `json:"initiatives"`
}

func (t *tools) initiativeList(ctx context.Context, _ *mcp.CallToolRequest, in initiativeListIn) (*mcp.CallToolResult, initiativeList, error) {
	all, err := t.svc.ListInitiatives(ctx, service.ListOptions{IncludeArchived: in.IncludeArchived})
	return nil, initiativeList{Initiatives: all}, t.toolError(err)
}

func (t *tools) initiativeGet(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, service.InitiativeView, error) {
	id, err := domain.ParseID(domain.KindInitiative, in.ID)
	if err != nil {
		return nil, service.InitiativeView{}, err
	}
	v, err := t.svc.GetInitiative(ctx, id)
	return nil, v, t.toolError(err)
}

type initiativeUpdateIn struct {
	ID    string  `json:"id" jsonschema:"initiative ID, for example I-1"`
	Title *string `json:"title,omitempty" jsonschema:"new title"`
	Brief *string `json:"brief,omitempty" jsonschema:"new brief, replacing the old one"`

	ParentCard *string `json:"parent_card,omitempty" jsonschema:"new parent card key such as PROJ-123; an empty string removes it; omit to leave it alone"`
	Sprint     *string `json:"sprint,omitempty" jsonschema:"new sprint name; an empty string removes it; omit to leave it alone"`
}

func (t *tools) initiativeUpdate(ctx context.Context, _ *mcp.CallToolRequest, in initiativeUpdateIn) (*mcp.CallToolResult, service.InitiativeView, error) {
	id, err := domain.ParseID(domain.KindInitiative, in.ID)
	if err != nil {
		return nil, service.InitiativeView{}, err
	}
	v, err := t.svc.UpdateInitiative(ctx, id, service.InitiativePatch{Title: in.Title, Brief: in.Brief, ParentCard: in.ParentCard, Sprint: in.Sprint})
	return nil, v, t.toolError(err)
}

func (t *tools) initiativeDelete(ctx context.Context, _ *mcp.CallToolRequest, in deleteIn) (*mcp.CallToolResult, service.DeleteView, error) {
	id, err := domain.ParseID(domain.KindInitiative, in.ID)
	if err != nil {
		return nil, service.DeleteView{}, err
	}
	v, err := t.svc.DeleteInitiative(ctx, id, in.Force)
	return nil, v, t.toolError(err)
}

// promoteChoice is the promote parameter: an array of document IDs, or "all" or "none".
type promoteChoice struct {
	items []string
}

func (p *promoteChoice) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		p.items = []string{s}
		return nil
	}
	var list []string
	if err := json.Unmarshal(b, &list); err != nil {
		return fmt.Errorf("%w: promote must be an array of document IDs, \"all\", or \"none\"", domain.ErrInvalid)
	}
	p.items = list
	return nil
}

func promoteSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Description: "which of the initiative's documents to promote to project-wide: an array of document IDs, or \"all\", or \"none\"",
		OneOf: []*jsonschema.Schema{
			{Type: "array", Items: &jsonschema.Schema{Type: "string"}},
			{Type: "string", Enum: []any{"all", "none"}},
		},
	}
}

type initiativeArchiveIn struct {
	ID      string        `json:"id" jsonschema:"initiative ID, for example I-1"`
	Promote promoteChoice `json:"promote,omitempty"`
}

// initiativeArchiveSchema is built once: an mcp.SchemaCache keys a given schema
// by its pointer, so a new one for each server would grow the cache without bound.
var initiativeArchiveSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	return jsonschema.For[initiativeArchiveIn](&jsonschema.ForOptions{
		TypeSchemas: map[reflect.Type]*jsonschema.Schema{reflect.TypeFor[promoteChoice](): promoteSchema()},
	})
})

func (t *tools) initiativeArchive(ctx context.Context, _ *mcp.CallToolRequest, in initiativeArchiveIn) (*mcp.CallToolResult, service.InitiativeView, error) {
	id, err := domain.ParseID(domain.KindInitiative, in.ID)
	if err != nil {
		return nil, service.InitiativeView{}, err
	}
	choice, err := service.ParseDocumentChoice(in.Promote.items)
	if err != nil {
		return nil, service.InitiativeView{}, err
	}
	v, err := t.svc.ArchiveInitiative(ctx, id, choice)
	var need *service.DocumentChoiceError
	if errors.As(err, &need) {
		return nil, v, promoteHint(need)
	}
	return nil, v, t.toolError(err)
}

func promoteHint(e *service.DocumentChoiceError) error {
	suggested := `promote: []`
	if ids := e.SuggestedIDs(); ids != "" {
		suggested = `promote: ["` + strings.ReplaceAll(ids, ",", `", "`) + `"]`
	}
	hint := "\nRerun initiative_archive with the user's choice: " + suggested + " (the suggestion), promote: \"all\", or promote: \"none\". Ask the user if unsure."
	return fmt.Errorf("%w%s", e, hint)
}

func (t *tools) initiativeUnarchive(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, service.InitiativeView, error) {
	id, err := domain.ParseID(domain.KindInitiative, in.ID)
	if err != nil {
		return nil, service.InitiativeView{}, err
	}
	v, err := t.svc.UnarchiveInitiative(ctx, id)
	return nil, v, t.toolError(err)
}

type milestoneCreateIn struct {
	InitiativeID string   `json:"initiative_id" jsonschema:"initiative ID, for example I-1"`
	Title        string   `json:"title" jsonschema:"milestone title"`
	Description  string   `json:"description,omitempty" jsonschema:"what the milestone delivers and how it will be reviewed"`
	Position     int      `json:"position,omitempty" jsonschema:"order within the initiative; defaults to last"`
	Slug         string   `json:"slug,omitempty" jsonschema:"optional slug, used in the branch name; derived from title when omitted"`
	DependsOn    []string `json:"depends_on,omitempty" jsonschema:"IDs of milestones this one depends on, for example M-15; may be in other initiatives; cycles are refused"`
	Repository   string   `json:"repository,omitempty" jsonschema:"name of the bound repository the milestone belongs to; omit for the primary repository"`
}

func (t *tools) milestoneCreate(ctx context.Context, _ *mcp.CallToolRequest, in milestoneCreateIn) (*mcp.CallToolResult, service.MilestoneView, error) {
	iID, err := domain.ParseID(domain.KindInitiative, in.InitiativeID)
	if err != nil {
		return nil, service.MilestoneView{}, err
	}
	deps, err := parseIDs(domain.KindMilestone, "depends_on", in.DependsOn)
	if err != nil {
		return nil, service.MilestoneView{}, err
	}
	v, err := t.svc.CreateMilestone(ctx, service.MilestoneInput{
		InitiativeID: iID, Title: in.Title, Description: in.Description, Position: in.Position, Slug: in.Slug, DependsOn: deps, Repository: in.Repository,
	})
	return nil, v, t.toolError(err)
}

type milestoneListIn struct {
	InitiativeID    string `json:"initiative_id,omitempty" jsonschema:"only this initiative"`
	IncludeArchived bool   `json:"include_archived,omitempty" jsonschema:"also include archived initiatives and documents, and their contents"`
}

type milestoneList struct {
	Milestones []service.MilestoneView `json:"milestones"`
}

func (t *tools) milestoneList(ctx context.Context, _ *mcp.CallToolRequest, in milestoneListIn) (*mcp.CallToolResult, milestoneList, error) {
	iID, err := parseOptionalID(domain.KindInitiative, in.InitiativeID)
	if err != nil {
		return nil, milestoneList{}, err
	}
	ms, err := t.svc.ListMilestones(ctx, iID, service.ListOptions{IncludeArchived: in.IncludeArchived})
	return nil, milestoneList{Milestones: ms}, t.toolError(err)
}

type milestoneDetail struct {
	service.MilestoneView
	WaitingOn []loop.DependencyFinding `json:"waiting_on,omitempty" jsonschema:"unsatisfied dependencies and why; omitted when none or when git cannot be checked"`
	Tasks     []service.TaskView       `json:"tasks"`
}

func (t *tools) milestoneGet(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, milestoneDetail, error) {
	id, err := domain.ParseID(domain.KindMilestone, in.ID)
	if err != nil {
		return nil, milestoneDetail{}, err
	}
	m, err := t.svc.GetMilestone(ctx, id)
	if err != nil {
		return nil, milestoneDetail{}, t.toolError(err)
	}
	tasks, err := t.svc.ListTasks(ctx, service.TaskFilter{MilestoneID: id, IncludeArchived: true})
	return nil, milestoneDetail{MilestoneView: m, WaitingOn: t.waitingOn(ctx, m), Tasks: tasks}, t.toolError(err)
}

// hostedMilestoneSchema is built once, like initiativeArchiveSchema.
var hostedMilestoneSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	s, err := jsonschema.For[milestoneDetail](nil)
	if err != nil {
		return nil, err
	}
	waiting, ok := s.Properties["waiting_on"]
	if !ok {
		return nil, errors.New("no waiting_on property")
	}
	waiting.Description = "not reported by this server, which has no checkout"
	return s, nil
})

// waitingOn lists m's unsatisfied dependencies. It is nil when m needs no
// check, drift cannot be checked, or any dependency check fails.
func (t *tools) waitingOn(ctx context.Context, m service.MilestoneView) []loop.DependencyFinding {
	if len(m.DependsOn) == 0 || t.driftInput == nil ||
		m.Status == domain.MilestoneDone || m.Status == domain.MilestoneCancelled {
		return nil
	}
	id, err := domain.ParseID(domain.KindMilestone, m.ID)
	if err != nil {
		return nil
	}
	if _, err := t.driftInput(ctx, id); err != nil {
		return nil
	}
	var fs []loop.DependencyFinding
	for _, ref := range m.DependsOn {
		depID, err := domain.ParseID(domain.KindMilestone, ref)
		if err != nil {
			return nil
		}
		dm, err := t.svc.GetMilestone(ctx, depID)
		if err != nil {
			return nil
		}
		f, err := loop.ClassifyDependency(ctx, m, dm, func(ctx context.Context) (drift.Input, error) {
			return t.driftInput(ctx, depID)
		})
		if err != nil {
			return nil
		}
		fs = append(fs, f)
	}
	return loop.Unsatisfied(fs)
}

type milestoneUpdateIn struct {
	ID          string    `json:"id" jsonschema:"milestone ID, for example M-1"`
	Title       *string   `json:"title,omitempty" jsonschema:"new title"`
	Description *string   `json:"description,omitempty" jsonschema:"new description"`
	Position    *int      `json:"position,omitempty" jsonschema:"new position, at least 1"`
	DependsOn   *[]string `json:"depends_on,omitempty" jsonschema:"IDs of milestones this one depends on, for example M-15; omit to leave unchanged, [] to clear, otherwise replaces the whole set; may be in other initiatives; cycles are refused"`
	Repository  *string   `json:"repository,omitempty" jsonschema:"name of the bound repository the milestone belongs to; omit to leave unchanged, empty for the primary; refused once the milestone has a recorded branch, commit or pull request"`
}

func (t *tools) milestoneUpdate(ctx context.Context, _ *mcp.CallToolRequest, in milestoneUpdateIn) (*mcp.CallToolResult, service.MilestoneView, error) {
	id, err := domain.ParseID(domain.KindMilestone, in.ID)
	if err != nil {
		return nil, service.MilestoneView{}, err
	}
	var deps *[]int64
	if in.DependsOn != nil {
		ids, err := parseIDs(domain.KindMilestone, "depends_on", *in.DependsOn)
		if err != nil {
			return nil, service.MilestoneView{}, err
		}
		deps = &ids
	}
	v, err := t.svc.UpdateMilestone(ctx, id, service.MilestonePatch{Title: in.Title, Description: in.Description, Position: in.Position, DependsOn: deps, Repository: in.Repository})
	return nil, v, t.toolError(err)
}

func (t *tools) milestoneDelete(ctx context.Context, _ *mcp.CallToolRequest, in deleteIn) (*mcp.CallToolResult, service.DeleteView, error) {
	id, err := domain.ParseID(domain.KindMilestone, in.ID)
	if err != nil {
		return nil, service.DeleteView{}, err
	}
	v, err := t.svc.DeleteMilestone(ctx, id, in.Force)
	return nil, v, t.toolError(err)
}

func (t *tools) registerPlanning(ts toolset) error {
	archiveSchema, err := initiativeArchiveSchema()
	if err != nil {
		return fmt.Errorf("initiative_archive schema: %w", err)
	}
	addTool(ts, capWrite, &mcp.Tool{Name: "initiative_create", Annotations: write("Create initiative"),
		Description: "Record a newly received set of instructions as an initiative. Put the instructions verbatim in brief. " +
			"The result's confirm_outline says whether Receive must ask the user before creating the outline."}, t.initiativeCreate)
	addTool(ts, capRead, &mcp.Tool{Name: "initiative_list", Annotations: readOnly("List initiatives"),
		Description: "List initiatives. Archived ones are hidden unless include_archived is set."}, t.initiativeList)
	addTool(ts, capRead, &mcp.Tool{Name: "initiative_get", Annotations: readOnly("Get initiative"),
		Description: "Get an initiative with its brief."}, t.initiativeGet)
	addTool(ts, capWrite, &mcp.Tool{Name: "initiative_update", Annotations: write("Update initiative"),
		Description: "Edit an initiative's title, brief or optional fields. Omitted fields are unchanged; an empty string removes an optional field."}, t.initiativeUpdate)
	addTool(ts, capWrite, &mcp.Tool{Name: "initiative_delete", Annotations: destructive("Delete initiative"),
		Description: deletePolicy + forcePolicy + "Cascades to the initiative's milestones, their tasks and notes, and its documents. " +
			"Refused without force when the initiative has milestones or documents, and while " + t.claimed() + " on one of its milestones."}, t.initiativeDelete)
	addTool(ts, capWrite, &mcp.Tool{Name: "initiative_archive", Annotations: write("Archive initiative"), InputSchema: archiveSchema,
		Description: archivePolicy + "Archives the initiative: it and its milestones, tasks, and documents are hidden from lists, status, and search " +
			"and become read-only. Its initiative-scoped documents stay hidden unless promoted to project-wide: pass promote as an array of document IDs, " +
			"\"all\", or \"none\". Refused, changing nothing, when the initiative has such documents and no promote was given; the error lists them with a suggested selection " +
			"(design and decision documents), so ask the user, then rerun with promote. The result's promoted_documents lists what was promoted. " +
			"Refused while " + t.claimed() + " on one of its milestones."}, t.initiativeArchive)
	addTool(ts, capWrite, &mcp.Tool{Name: "initiative_unarchive", Annotations: write("Unarchive initiative"),
		Description: "Reverse initiative_archive, making the initiative and its contents visible and editable again. " +
			"Refused while " + t.claimed() + " on one of its milestones."}, t.initiativeUnarchive)

	addTool(ts, capWrite, &mcp.Tool{Name: "milestone_create", Annotations: write("Create milestone"),
		Description: "Add a milestone to an initiative. Each milestone becomes one branch and, by default, one pull request, so keep it independently reviewable. depends_on lists milestones (M-n, possibly in other initiatives) that must finish first; cycles are refused."}, t.milestoneCreate)
	addTool(ts, capRead, &mcp.Tool{Name: "milestone_list", Annotations: readOnly("List milestones"),
		Description: "List milestones with derived status and task counts, optionally for one initiative. Milestones of archived initiatives are hidden unless include_archived is set."}, t.milestoneList)
	milestoneGet := &mcp.Tool{Name: "milestone_get", Annotations: readOnly("Get milestone"),
		Description: "Get a milestone with its tasks in loop order. " + t.describe(
			"waiting_on lists the dependencies that are not yet satisfied and why; it is omitted when there are none or when git cannot be checked.",
			"depends_on lists its dependencies. Whether they are merged needs git, so waiting_on is not reported here; `"+names.Binary+
				" loop` in a connected clone checks them and refuses an unmet one.")}
	if t.hosted {
		if milestoneGet.OutputSchema, err = hostedMilestoneSchema(); err != nil {
			return fmt.Errorf("milestone_get schema: %w", err)
		}
	}
	addTool(ts, capRead, milestoneGet, t.milestoneGet)
	addTool(ts, capWrite, &mcp.Tool{Name: "milestone_update", Annotations: write("Update milestone"),
		Description: "Edit a milestone's title, description, position, repository, or dependencies. Omitted fields are unchanged. depends_on replaces the whole set (milestones may be in other initiatives; cycles are refused); an empty array clears it."}, t.milestoneUpdate)
	addTool(ts, capWrite, &mcp.Tool{Name: "milestone_delete", Annotations: destructive("Delete milestone"),
		Description: deletePolicy + forcePolicy + "Cascades to the milestone's tasks and their notes. " +
			"Refused without force when the milestone has tasks, and while " + t.claimed() + " on it."}, t.milestoneDelete)
	return nil
}
