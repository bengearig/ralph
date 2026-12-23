package api

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/bengearig/ralph/internal/domain"
)

const apiPath = "/v1"

// handleAdmin registers an administration route, at path below apiPath, for
// server administrators. No grant is needed or looked at, so the request
// carries no project or service.
func (s *server) handleAdmin(method, path string, query queryParams, takesBody bool, h http.HandlerFunc,
	options ...routeOption,
) {
	s.register(method+" "+apiPath+path, s.withAdmin(validated(query, takesBody, h, options...)))
}

// handleProjectAdmin registers a route of one project, at path below
// projectPath, for server administrators who also have write access to it.
func (s *server) handleProjectAdmin(method, path string, query queryParams, takesBody bool, h http.HandlerFunc) {
	s.register(method+" "+projectPath+path,
		s.withProject(domain.RoleWrite, s.withAdmin(validated(query, takesBody, s.refuseArchived(h)))))
}

// withAdmin lets through the requests of server administrators. Authentication
// reads the principal on every request and refuses a disabled one, so a change
// of the right applies to the next request.
func (s *server) withAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := principal(r.Context())
		if !ok {
			s.fail(w, r, errors.New("authorizing: no principal"))
			return
		}
		if !p.Admin {
			// Nothing of the request is named, so existing and missing targets
			// answer alike.
			s.fail(w, r, fmt.Errorf("a server administrator is needed: %w", ErrForbidden))
			return
		}
		next(w, r)
	}
}
