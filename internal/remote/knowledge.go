package remote

import (
	"context"
	"net/http"
	"strconv"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

// CreateDocument creates a document.
func (c *Client) CreateDocument(ctx context.Context, in service.DocumentInput) (service.DocumentView, error) {
	return post[service.DocumentView](ctx, c, "/documents", struct {
		InitiativeID int64          `json:"initiative_id,omitempty"`
		Kind         domain.DocKind `json:"kind"`
		Title        string         `json:"title"`
		Slug         string         `json:"slug,omitempty"`
		Body         string         `json:"body,omitempty"`
	}{in.InitiativeID, in.Kind, in.Title, in.Slug, in.Body})
}

// GetDocument returns a document with its body.
func (c *Client) GetDocument(ctx context.Context, id int64) (service.DocumentView, error) {
	return getOne[service.DocumentView](ctx, c, itemPath(domain.KindDocument, id))
}

// ListDocuments returns the documents that pass the filter, without bodies.
func (c *Client) ListDocuments(ctx context.Context, f service.DocumentFilter) ([]service.DocumentView, error) {
	q := listQuery(service.ListOptions{IncludeArchived: f.IncludeArchived})
	setID(q, "initiative_id", domain.KindInitiative, f.InitiativeID)
	if f.ProjectOnly {
		q.Set("project_only", strconv.FormatBool(true))
	}
	if f.Kind != "" {
		q.Set("kind", string(f.Kind))
	}
	return listAll[service.DocumentView](ctx, c, "/documents", q)
}

// UpdateDocument applies the patch.
func (c *Client) UpdateDocument(ctx context.Context, id int64, p service.DocumentPatch) (service.DocumentView, error) {
	return patch[service.DocumentView](ctx, c, itemPath(domain.KindDocument, id), struct {
		Kind  *domain.DocKind `json:"kind,omitempty"`
		Title *string         `json:"title,omitempty"`
		Body  *string         `json:"body,omitempty"`
	}{p.Kind, p.Title, p.Body})
}

func (c *Client) moveDocument(ctx context.Context, id int64, action, slug string) (service.DocumentView, error) {
	return post[service.DocumentView](ctx, c, itemPath(domain.KindDocument, id)+action, struct {
		Slug string `json:"slug,omitempty"`
	}{slug})
}

// PromoteDocument makes a document project-wide.
func (c *Client) PromoteDocument(ctx context.Context, id int64, slug string) (service.DocumentView, error) {
	return c.moveDocument(ctx, id, "/promote", slug)
}

// ReturnDocument gives a promoted document back to its initiative.
func (c *Client) ReturnDocument(ctx context.Context, id int64, slug string) (service.DocumentView, error) {
	return c.moveDocument(ctx, id, "/return", slug)
}

// ArchiveDocument archives a document.
func (c *Client) ArchiveDocument(ctx context.Context, id int64) (service.DocumentView, error) {
	return post[service.DocumentView](ctx, c, itemPath(domain.KindDocument, id)+"/archive", nil)
}

// UnarchiveDocument unarchives a document.
func (c *Client) UnarchiveDocument(ctx context.Context, id int64) (service.DocumentView, error) {
	return post[service.DocumentView](ctx, c, itemPath(domain.KindDocument, id)+"/unarchive", nil)
}

// DeleteDocument deletes a document.
func (c *Client) DeleteDocument(ctx context.Context, id int64) (service.DeleteView, error) {
	return c.remove(ctx, itemPath(domain.KindDocument, id), false, false)
}

// Search finds the work and documents closest to the query.
func (c *Client) Search(ctx context.Context, in service.SearchInput) (service.SearchView, error) {
	q := listQuery(service.ListOptions{IncludeArchived: in.IncludeArchived})
	q.Set("query", in.Query)
	for _, k := range in.Kinds {
		q.Add("kinds", string(k))
	}
	setID(q, "initiative_id", domain.KindInitiative, in.InitiativeID)
	if in.Limit > 0 {
		q.Set("limit", strconv.Itoa(in.Limit))
	}
	return fetch[service.SearchView](ctx, c, request{method: http.MethodGet, path: "/search", query: q, kind: searchRoute})
}
