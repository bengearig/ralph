package api

import (
	"errors"
	"fmt"
	"net/http"
	"unicode/utf8"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/plansync"
	"github.com/bengearig/ralph/internal/service"
)

func (s *server) planRoutes() {
	s.handleProject(http.MethodGet, "/plan/files", domain.RoleRead, queryParams{"taken": repeatable}, false,
		s.serviced(s.planFiles))
}

type planFileView struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type planFilesView struct {
	Files []planFileView `json:"files"`
}

// planFiles sends the whole plan at once, as pages would not be of one moment.
// A store without an identifier is given one that is not in taken.
func (s *server) planFiles(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	project, _, ok := requestProject(r.Context())
	if !ok {
		s.fail(w, r, errors.New("exporting the plan: no project"))
		return
	}
	taken := map[string]bool{}
	for _, id := range r.URL.Query()["taken"] {
		taken[id] = true
	}
	plan, err := plansync.Files(r.Context(), svc.Store(), project.ID, nil, taken)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := planFilesView{Files: make([]planFileView, 0, len(plan.Files))}
	for _, f := range plan.Files {
		// JSON would alter the bytes rather than refuse them.
		if !utf8.Valid(f.Data) {
			s.fail(w, r, fmt.Errorf("%w: %s is not valid UTF-8, so it cannot be sent as text", domain.ErrInvalid, f.Path))
			return
		}
		out.Files = append(out.Files, planFileView{Path: f.Path, Content: string(f.Data)})
	}
	s.writeJSON(w, r, http.StatusOK, out)
}
