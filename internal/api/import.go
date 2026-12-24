package api

import (
	"net/http"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

// An import's path holds slashes, so it is named by a query parameter or a body
// field rather than by the route's path.
func (s *server) importRoutes() {
	const all = "/imports"
	query := pageParams()
	query["statuses"] = repeatable
	s.handleProject(http.MethodGet, all, domain.RoleRead, query, false, s.serviced(s.listImports))
	s.handleProject(http.MethodPost, all, domain.RoleWrite, nil, true, s.serviced(s.queueImports))
	s.handleProject(http.MethodGet, all+"/record", domain.RoleRead, queryParams{"path": single}, false,
		s.serviced(s.getImport))
	s.handleProject(http.MethodPost, all+"/as-new", domain.RoleWrite, nil, true, s.serviced(s.importAsNew))
	s.handleProject(http.MethodPost, all+"/resolve", domain.RoleWrite, nil, true, s.serviced(s.resolveImport))
	s.handleProject(http.MethodPost, all+"/tasks", domain.RoleWrite, nil, true, s.serviced(s.importTask))
}

// importFileBody is a file collected by the client. Content is a pointer so that
// an empty file is told from a missing one.
type importFileBody struct {
	Path    string  `json:"path"`
	Content *string `json:"content"`
}

// importFiles requires the list, which may be empty.
func importFiles(files []importFileBody) ([]service.ImportFile, error) {
	if files == nil {
		return nil, errRequired("files")
	}
	out := make([]service.ImportFile, len(files))
	for i, f := range files {
		if f.Path == "" {
			return nil, errRequired("files.path")
		}
		if f.Content == nil {
			return nil, errRequired("files.content")
		}
		out[i] = service.ImportFile{Path: f.Path, Content: *f.Content}
	}
	return out, nil
}

type queuedImportsView struct {
	Queued []service.ImportOutcome `json:"queued"`
}

func (s *server) queueImports(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		Files []importFileBody `json:"files"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	files, err := importFiles(body.Files)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	queued, err := svc.QueueImports(r.Context(), files, nil)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, queuedImportsView{Queued: queued})
}

type importedView struct {
	Imported []service.AsNewOutcome `json:"imported"`
}

func (s *server) importAsNew(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		Files        []importFileBody `json:"files"`
		Kind         string           `json:"kind"`
		InitiativeID *bodyID          `json:"initiative_id"`
		Again        bool             `json:"again"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	files, err := importFiles(body.Files)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	opts := service.AsNewOptions{Kind: domain.DocReference, Again: body.Again}
	if body.Kind != "" {
		if opts.Kind, err = domain.ParseDocKind(body.Kind); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if body.InitiativeID != nil {
		if opts.InitiativeID, err = domain.ParseID(domain.KindInitiative, string(*body.InitiativeID)); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	imported, err := svc.ImportAsNew(r.Context(), files, opts)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// A failed file's reason is its error, which is hidden as a request's is.
	for i, o := range imported {
		if o.Err != nil && !mapped(o.Err) {
			s.log.ErrorContext(r.Context(), "import failed", "error", o.Err, "path", o.Path,
				"request_id", requestID(r.Context()))
			imported[i].Reason = messageInternal
		}
	}
	s.writeJSON(w, r, http.StatusOK, importedView{Imported: imported})
}

func (s *server) listImports(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	p, err := parsePage(r, "imports")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var statuses []domain.ImportStatus
	for _, raw := range r.URL.Query()["statuses"] {
		status, err := domain.ParseImportStatus(raw)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		statuses = append(statuses, status)
	}
	views, err := svc.ListImports(r.Context(), statuses)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(s, w, r, p, views, func(v service.ImportView) string { return v.Path })
}

func (s *server) getImport(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	path := r.URL.Query().Get("path")
	if path == "" {
		s.fail(w, r, errRequired("path"))
		return
	}
	v, err := svc.GetImport(r.Context(), path)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, v)
}

func (s *server) resolveImport(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		Path   string `json:"path"`
		Status string `json:"status"`
		Note   string `json:"note"`
		Links  []struct {
			Document bodyID                `json:"document"`
			Relation domain.ImportRelation `json:"relation"`
		} `json:"links"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Path == "" {
		s.fail(w, r, errRequired("path"))
		return
	}
	if body.Status == "" {
		s.fail(w, r, errRequired("status"))
		return
	}
	status, err := domain.ParseImportStatus(body.Status)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	links := make([]service.ImportLinkInput, len(body.Links))
	for i, l := range body.Links {
		if l.Document == "" {
			s.fail(w, r, errRequired("links.document"))
			return
		}
		if l.Relation == "" {
			s.fail(w, r, errRequired("links.relation"))
			return
		}
		links[i] = service.ImportLinkInput{Document: string(l.Document), Relation: l.Relation}
	}
	v, err := svc.ResolveImport(r.Context(), body.Path, status, body.Note, links)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, v)
}

func (s *server) importTask(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		MilestoneID        bodyID `json:"milestone_id"`
		Title              string `json:"title"`
		Description        string `json:"description"`
		AcceptanceCriteria string `json:"acceptance_criteria"`
		Status             string `json:"status"`
		Reason             string `json:"reason"`
		Source             string `json:"source"`
		Position           int    `json:"position"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	for _, f := range []struct{ name, value string }{
		{"milestone_id", string(body.MilestoneID)},
		{"title", body.Title},
		{"status", body.Status},
		{"reason", body.Reason},
	} {
		if f.value == "" {
			s.fail(w, r, errRequired(f.name))
			return
		}
	}
	milestone, err := domain.ParseID(domain.KindMilestone, string(body.MilestoneID))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	status, err := domain.ParseStatus(body.Status)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	in := service.ImportTaskInput{
		MilestoneID: milestone, Title: body.Title, Description: body.Description,
		AcceptanceCriteria: body.AcceptanceCriteria, Status: status,
		Reason: body.Reason, Source: body.Source, Position: body.Position,
	}
	tasks.create(s, w, r, svc, func(tx *service.Service) (string, error) {
		v, err := tx.ImportTask(r.Context(), in)
		return v.ID, err
	})
}
