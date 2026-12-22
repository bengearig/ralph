package api

import (
	"fmt"
	"net/http"
)

// route serves a matched pattern from the mux, and replaces the mux's plain
// text 404 and 405 with the API's error body.
func (s *server) route(w http.ResponseWriter, r *http.Request) {
	h, pattern := s.mux.Handler(r)
	if pattern != "" {
		s.mux.ServeHTTP(w, r)
		return
	}
	// The mux's own handler is run only to learn which refusal it chose.
	probe := &probe{header: http.Header{}}
	h.ServeHTTP(probe, r)
	if probe.status == http.StatusMethodNotAllowed {
		w.Header().Set("Allow", probe.header.Get("Allow"))
		writeError(w, r, http.StatusMethodNotAllowed, codeMethodNotAllowed,
			fmt.Sprintf("method %s is not allowed for %s", r.Method, r.URL.Path))
		return
	}
	writeError(w, r, http.StatusNotFound, codeNotFound, fmt.Sprintf("no route for %s", r.URL.Path))
}

// probe is a response writer that keeps the status and headers only.
type probe struct {
	header http.Header
	status int
}

func (p *probe) Header() http.Header         { return p.header }
func (p *probe) WriteHeader(code int)        { p.status = code }
func (p *probe) Write(b []byte) (int, error) { return len(b), nil }
