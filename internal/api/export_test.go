package api

import (
	"net/http"

	"github.com/bengearig/ralph/internal/domain"
)

// NewWithProbeRoutes is New with a read and a write route of a project, both at
// /v1/projects/{slug}/probe, for tests outside the package.
func NewWithProbeRoutes(opts Options) http.Handler {
	s := newServer(opts)
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }
	s.handleProject(http.MethodGet, "/probe", domain.RoleRead, nil, false, ok)
	s.handleProject(http.MethodPost, "/probe", domain.RoleWrite, nil, false, ok)
	return s.handler()
}
