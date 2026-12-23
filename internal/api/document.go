package api

import (
	"context"
	"fmt"
	"net/http"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

var documents = resource[service.DocumentView]{domain.KindDocument, (*service.Service).GetDocument}

func (s *server) documentRoutes() {
	const all, one = "/documents", "/documents/{id}"
	s.handleProject(http.MethodGet, all, domain.RoleRead,
		pageParams("initiative_id", "project_only", "kind", "include_archived"), false, s.serviced(s.listDocuments))
	s.handleProject(http.MethodPost, all, domain.RoleWrite, nil, true, s.serviced(s.createDocument))
	s.handleProject(http.MethodGet, one, domain.RoleRead, nil, false, s.serviced(documents.read(s)))
	s.handleProject(http.MethodPatch, one, domain.RoleWrite, nil, true, s.serviced(s.updateDocument), acceptsIfMatch)
	s.handleProject(http.MethodDelete, one, domain.RoleWrite, queryParams{"dry_run": single}, false,
		s.serviced(documents.remove(s,
			func(tx *service.Service, ctx context.Context, id int64, _ bool) (service.DeleteView, error) {
				return tx.DeleteDocument(ctx, id)
			})), acceptsIfMatch)
	s.handleProject(http.MethodPost, one+"/archive", domain.RoleWrite, nil, false,
		s.serviced(s.setDocumentArchived((*service.Service).ArchiveDocument)))
	s.handleProject(http.MethodPost, one+"/unarchive", domain.RoleWrite, nil, false,
		s.serviced(s.setDocumentArchived((*service.Service).UnarchiveDocument)))
	s.handleProject(http.MethodPost, one+"/promote", domain.RoleWrite, nil, true,
		s.serviced(s.moveDocument((*service.Service).PromoteDocument)))
	s.handleProject(http.MethodPost, one+"/return", domain.RoleWrite, nil, true,
		s.serviced(s.moveDocument((*service.Service).ReturnDocument)))
}

func (s *server) listDocuments(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	p, err := parsePage(r, "documents")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var f service.DocumentFilter
	if f.InitiativeID, err = queryID(r, "initiative_id", domain.KindInitiative); err != nil {
		s.fail(w, r, err)
		return
	}
	if f.ProjectOnly, err = boolParam(r, "project_only"); err != nil {
		s.fail(w, r, err)
		return
	}
	if query := r.URL.Query(); query.Has("kind") {
		// The service filters on the kind as given, so it gets the parsed one.
		if f.Kind, err = domain.ParseDocKind(query.Get("kind")); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if f.IncludeArchived, err = boolParam(r, "include_archived"); err != nil {
		s.fail(w, r, err)
		return
	}
	views, err := svc.ListDocuments(r.Context(), f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(s, w, r, p, views, func(v service.DocumentView) string { return v.ID })
}

func (s *server) createDocument(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		InitiativeID *bodyID        `json:"initiative_id"`
		Kind         domain.DocKind `json:"kind"`
		Title        string         `json:"title"`
		Slug         *string        `json:"slug"`
		Body         string         `json:"body"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Kind == "" {
		s.fail(w, r, errRequired("kind"))
		return
	}
	if body.Title == "" {
		s.fail(w, r, errRequired("title"))
		return
	}
	in := service.DocumentInput{Kind: body.Kind, Title: body.Title, Body: body.Body}
	var err error
	if in.Slug, err = givenSlug(body.Slug); err != nil {
		s.fail(w, r, err)
		return
	}
	if body.InitiativeID != nil {
		if in.InitiativeID, err = domain.ParseID(domain.KindInitiative, string(*body.InitiativeID)); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	documents.create(s, w, r, svc, func(tx *service.Service) (string, error) {
		v, err := tx.CreateDocument(r.Context(), in)
		return v.ID, err
	})
}

// givenSlug reads an optional slug of a request body, "" when absent. An empty
// one is refused, since the service would take it as absent.
func givenSlug(slug *string) (string, error) {
	if slug == nil {
		return "", nil
	}
	if *slug == "" {
		return "", fmt.Errorf("%w: slug must not be empty", domain.ErrInvalid)
	}
	return *slug, nil
}

func (s *server) updateDocument(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		Kind  *domain.DocKind `json:"kind"`
		Title *string         `json:"title"`
		Body  *string         `json:"body"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	patch := service.DocumentPatch{Kind: body.Kind, Title: body.Title, Body: body.Body}
	documents.update(s, w, r, svc, func(tx *service.Service, id int64) error {
		_, err := tx.UpdateDocument(r.Context(), id, patch)
		return err
	})
}

// setDocumentArchived handles the archive or unarchive of a document.
func (s *server) setDocumentArchived(
	set func(*service.Service, context.Context, int64) (service.DocumentView, error),
) serviceHandler {
	return func(w http.ResponseWriter, r *http.Request, svc *service.Service) {
		id, err := pathID(r, domain.KindDocument)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		v, err := set(svc, r.Context(), id)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		s.writeJSON(w, r, http.StatusOK, v)
	}
}

// moveDocument handles the promote or return of a document.
func (s *server) moveDocument(
	move func(*service.Service, context.Context, int64, string) (service.DocumentView, error),
) serviceHandler {
	return func(w http.ResponseWriter, r *http.Request, svc *service.Service) {
		id, err := pathID(r, domain.KindDocument)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		var body struct {
			Slug *string `json:"slug"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		slug, err := givenSlug(body.Slug)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		v, err := move(svc, r.Context(), id, slug)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		s.writeJSON(w, r, http.StatusOK, v)
	}
}
