package mcpserver

import (
	"context"
	"errors"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/service"
)

type docCreateIn struct {
	Kind         string `json:"kind" jsonschema:"one of brief, architecture, design, decision, reference, note"`
	Title        string `json:"title" jsonschema:"document title"`
	Body         string `json:"body,omitempty" jsonschema:"markdown body"`
	InitiativeID string `json:"initiative_id,omitempty" jsonschema:"scope to this initiative; omit for project-wide"`
	Slug         string `json:"slug,omitempty" jsonschema:"optional slug; derived from title when omitted"`
}

func (t *tools) docCreate(ctx context.Context, _ *mcp.CallToolRequest, in docCreateIn) (*mcp.CallToolResult, service.DocumentView, error) {
	kind, err := domain.ParseDocKind(in.Kind)
	if err != nil {
		return nil, service.DocumentView{}, err
	}
	iID, err := parseOptionalID(domain.KindInitiative, in.InitiativeID)
	if err != nil {
		return nil, service.DocumentView{}, err
	}
	v, err := t.svc.CreateDocument(ctx, service.DocumentInput{InitiativeID: iID, Kind: kind, Title: in.Title, Body: in.Body, Slug: in.Slug})
	return nil, v, t.toolError(err)
}

type docListIn struct {
	InitiativeID    string `json:"initiative_id,omitempty" jsonschema:"only this initiative's documents"`
	ProjectOnly     bool   `json:"project_only,omitempty" jsonschema:"only project-wide documents"`
	Kind            string `json:"kind,omitempty" jsonschema:"only this kind"`
	IncludeArchived bool   `json:"include_archived,omitempty" jsonschema:"also include archived initiatives and documents, and their contents"`
}

type docList struct {
	Documents []service.DocumentView `json:"documents"`
}

func (t *tools) docList(ctx context.Context, _ *mcp.CallToolRequest, in docListIn) (*mcp.CallToolResult, docList, error) {
	iID, err := parseOptionalID(domain.KindInitiative, in.InitiativeID)
	if err != nil {
		return nil, docList{}, err
	}
	f := service.DocumentFilter{InitiativeID: iID, ProjectOnly: in.ProjectOnly, IncludeArchived: in.IncludeArchived}
	if in.Kind != "" {
		if f.Kind, err = domain.ParseDocKind(in.Kind); err != nil {
			return nil, docList{}, err
		}
	}
	docs, err := t.svc.ListDocuments(ctx, f)
	return nil, docList{Documents: docs}, t.toolError(err)
}

func (t *tools) docGet(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, service.DocumentView, error) {
	id, err := domain.ParseID(domain.KindDocument, in.ID)
	if err != nil {
		return nil, service.DocumentView{}, err
	}
	v, err := t.svc.GetDocument(ctx, id)
	return nil, v, t.toolError(err)
}

type docUpdateIn struct {
	ID    string  `json:"id" jsonschema:"document ID, for example D-1"`
	Kind  *string `json:"kind,omitempty" jsonschema:"new kind"`
	Title *string `json:"title,omitempty" jsonschema:"new title"`
	Body  *string `json:"body,omitempty" jsonschema:"new body, replacing the old one entirely"`
}

func (t *tools) docUpdate(ctx context.Context, _ *mcp.CallToolRequest, in docUpdateIn) (*mcp.CallToolResult, service.DocumentView, error) {
	id, err := domain.ParseID(domain.KindDocument, in.ID)
	if err != nil {
		return nil, service.DocumentView{}, err
	}
	p := service.DocumentPatch{Title: in.Title, Body: in.Body}
	if in.Kind != nil {
		k, err := domain.ParseDocKind(*in.Kind)
		if err != nil {
			return nil, service.DocumentView{}, err
		}
		p.Kind = &k
	}
	v, err := t.svc.UpdateDocument(ctx, id, p)
	return nil, v, t.toolError(err)
}

func (t *tools) docArchive(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, service.DocumentView, error) {
	id, err := domain.ParseID(domain.KindDocument, in.ID)
	if err != nil {
		return nil, service.DocumentView{}, err
	}
	v, err := t.svc.ArchiveDocument(ctx, id)
	return nil, v, t.toolError(err)
}

func (t *tools) docUnarchive(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, service.DocumentView, error) {
	id, err := domain.ParseID(domain.KindDocument, in.ID)
	if err != nil {
		return nil, service.DocumentView{}, err
	}
	v, err := t.svc.UnarchiveDocument(ctx, id)
	return nil, v, t.toolError(err)
}

type docMoveIn struct {
	ID   string `json:"id" jsonschema:"document ID, for example D-4"`
	Slug string `json:"slug,omitempty" jsonschema:"new slug, when the current one is taken in the destination"`
}

func (t *tools) docPromote(ctx context.Context, _ *mcp.CallToolRequest, in docMoveIn) (*mcp.CallToolResult, service.DocumentView, error) {
	id, err := domain.ParseID(domain.KindDocument, in.ID)
	if err != nil {
		return nil, service.DocumentView{}, err
	}
	v, err := t.svc.PromoteDocument(ctx, id, in.Slug)
	return nil, v, t.toolError(err)
}

func (t *tools) docReturn(ctx context.Context, _ *mcp.CallToolRequest, in docMoveIn) (*mcp.CallToolResult, service.DocumentView, error) {
	id, err := domain.ParseID(domain.KindDocument, in.ID)
	if err != nil {
		return nil, service.DocumentView{}, err
	}
	v, err := t.svc.ReturnDocument(ctx, id, in.Slug)
	return nil, v, t.toolError(err)
}

type deleteDocIn struct {
	ID string `json:"id" jsonschema:"document ID, for example D-4"`
}

func (t *tools) docDelete(ctx context.Context, _ *mcp.CallToolRequest, in deleteDocIn) (*mcp.CallToolResult, service.DeleteView, error) {
	id, err := domain.ParseID(domain.KindDocument, in.ID)
	if err != nil {
		return nil, service.DeleteView{}, err
	}
	v, err := t.svc.DeleteDocument(ctx, id)
	return nil, v, t.toolError(err)
}

type searchIn struct {
	Query           string   `json:"query" jsonschema:"natural-language query"`
	Kinds           []string `json:"kinds,omitempty" jsonschema:"only these kinds: initiative, milestone, task, document"`
	InitiativeID    string   `json:"initiative_id,omitempty" jsonschema:"only this initiative"`
	Limit           int      `json:"limit,omitempty" jsonschema:"maximum results; defaults to the configured search.limit"`
	IncludeArchived bool     `json:"include_archived,omitempty" jsonschema:"also include archived initiatives and documents, and their contents"`
}

func (t *tools) search(ctx context.Context, _ *mcp.CallToolRequest, in searchIn) (*mcp.CallToolResult, service.SearchView, error) {
	var kinds []domain.Kind
	for _, k := range in.Kinds {
		kind, err := domain.ParseKind(k)
		if err != nil {
			return nil, service.SearchView{}, err
		}
		kinds = append(kinds, kind)
	}
	iID, err := parseOptionalID(domain.KindInitiative, in.InitiativeID)
	if err != nil {
		return nil, service.SearchView{}, err
	}
	v, err := t.svc.Search(ctx, service.SearchInput{Query: in.Query, Kinds: kinds, InitiativeID: iID, Limit: in.Limit, IncludeArchived: in.IncludeArchived})
	if t.hosted {
		for i, w := range v.Warnings {
			v.Warnings[i] = t.askToReindex(w)
		}
	}
	return nil, v, t.searchError(err)
}

func (t *tools) searchError(err error) error {
	if errors.Is(err, embed.ErrUnavailable) || errors.Is(err, search.ErrNotIndexed) {
		if t.hosted && errors.Is(err, search.ErrNotIndexed) {
			err = reworded{t.askToReindex(err.Error()), err}
		}
		if t.connected || t.hosted {
			return fmt.Errorf("%w (tell the user; the server's administrator looks after its search index)", err)
		}
		return fmt.Errorf("%w (tell the user; they can check the embedding provider or run the %s index command)", err, names.Binary)
	}
	return t.toolError(err)
}

func (t *tools) projectGet(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, service.ProjectView, error) {
	v, err := t.svc.GetProject(ctx)
	return nil, v, t.toolError(err)
}

func (t *tools) registerKnowledge(ts toolset) {
	addTool(ts, capWrite, &mcp.Tool{Name: "doc_create", Annotations: write("Create document"),
		Description: "Create a markdown document. Omit initiative_id for project-wide documents such as overall architecture."}, t.docCreate)
	addTool(ts, capRead, &mcp.Tool{Name: "doc_list", Annotations: readOnly("List documents"),
		Description: "List documents (without bodies), optionally filtered by initiative, project scope, or kind. Archived documents and those of archived initiatives are hidden unless include_archived is set."}, t.docList)
	addTool(ts, capRead, &mcp.Tool{Name: "doc_get", Annotations: readOnly("Get document"),
		Description: "Get a document including its body."}, t.docGet)
	addTool(ts, capWrite, &mcp.Tool{Name: "doc_update", Annotations: write("Update document"),
		Description: "Edit a document's kind, title, or body. Omitted fields are unchanged; body replaces the whole body."}, t.docUpdate)
	addTool(ts, capWrite, &mcp.Tool{Name: "doc_archive", Annotations: write("Archive document"),
		Description: archivePolicy + "Archives the document: it is hidden from lists and search and becomes read-only."}, t.docArchive)
	addTool(ts, capWrite, &mcp.Tool{Name: "doc_unarchive", Annotations: write("Unarchive document"),
		Description: "Reverse doc_archive. A document in an archived initiative stays hidden and read-only until the initiative is unarchived; the view's archived field says so."}, t.docUnarchive)
	addTool(ts, capWrite, &mcp.Tool{Name: "doc_promote", Annotations: write("Promote document to project-wide"),
		Description: "Make an initiative's document project-wide, so it outlives the initiative and stays visible when the initiative is archived. " +
			"The view keeps origin_initiative_id as a link back. Refused if the document is already project-wide or is itself archived. " +
			"Refused when a project-wide document already has the slug, naming that document; retry with a new slug."}, t.docPromote)
	addTool(ts, capWrite, &mcp.Tool{Name: "doc_return", Annotations: write("Return document to its initiative"),
		Description: "Reverse doc_promote: move a promoted document back to its origin initiative and clear the origin link. " +
			"Refused when the document has no origin, when the origin initiative or the document is archived, " +
			"or when a document in the origin initiative already has the slug, naming that document; retry with a new slug."}, t.docReturn)
	addTool(ts, capWrite, &mcp.Tool{Name: "doc_delete", Annotations: destructive("Delete document"),
		Description: deletePolicy + "Removes only that document and its search index entries; nothing else cascades and nothing blocks it."}, t.docDelete)
	addTool(ts, capRead, &mcp.Tool{Name: "search", Annotations: readOnly("Search"),
		Description: "Semantic search across initiatives, milestones, tasks, and documents, ranked by embedding similarity. " +
			"It fails with a clear error when the embedding provider is unavailable; there is no keyword fallback, so tell the user. " +
			t.describe("With embeddings.provider none", "When the server's embeddings.provider is none") +
			" it is keyword-only. The result reports the mode and how many chunks are pending embedding. " +
			"Archived items are excluded unless include_archived is set."}, t.search)
	addTool(ts, capRead, &mcp.Tool{Name: "project_get", Annotations: readOnly("Get project"),
		Description: "Get the project and its repositories, the primary first, with each one's remote URL and base branch. Repositories are changed " +
			t.describe("through the "+names.Binary+" CLI", "with `"+names.Binary+" project repo` in a clone connected to the project") + ", not through this server."}, t.projectGet)
}
