package api

import (
	"errors"
	"net/http"

	"github.com/bengearig/ralph/internal/identity"
)

// administered runs h with the administration that acts for the request's
// principal, under the last-admin rule.
func (s *server) administered(h func(http.ResponseWriter, *http.Request, *identity.Admin)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := principal(r.Context())
		if !ok {
			s.fail(w, r, errors.New("administering: no principal"))
			return
		}
		if s.administration == nil {
			s.fail(w, r, errors.New("no administration store configured"))
			return
		}
		h(w, r, identity.New(identity.Options{
			Store:     s.administration,
			Log:       s.log.With("request_id", requestID(r.Context())),
			Now:       s.now,
			Caller:    &p,
			KeepAdmin: true,
		}))
	}
}
