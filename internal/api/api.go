// Package api is the HTTP handler of the ralph API.
package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
)

// Options configures the handler.
type Options struct {
	// Logger receives the access log and server errors. Nil discards them.
	Logger       *slog.Logger
	MaxBodyBytes int64
	// Healthy reports whether the server can serve requests. When nil the
	// server reports itself unavailable.
	Healthy func(context.Context) error
}

type server struct {
	log          *slog.Logger
	maxBodyBytes int64
	healthy      func(context.Context) error
	mux          *http.ServeMux
}

// New returns the handler of the API.
func New(opts Options) http.Handler {
	return newServer(opts).handler()
}

func newServer(opts Options) *server {
	s := &server{
		log:          opts.Logger,
		maxBodyBytes: opts.MaxBodyBytes,
		healthy:      opts.Healthy,
		mux:          http.NewServeMux(),
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.healthy == nil {
		s.healthy = func(context.Context) error { return errors.New("no health check configured") }
	}
	s.mux.HandleFunc("GET /v1/health", s.health)
	return s
}

func (s *server) handler() http.Handler {
	return s.withRequestID(s.withAccessLog(s.withRecovery(s.withBodyLimit(http.HandlerFunc(s.route)))))
}

type healthView struct {
	Status string `json:"status"`
}

func (s *server) health(w http.ResponseWriter, r *http.Request) {
	if err := s.healthy(r.Context()); err != nil {
		s.log.ErrorContext(r.Context(), "health check failed", "error", err, "request_id", requestID(r.Context()))
		s.writeJSON(w, r, http.StatusServiceUnavailable, healthView{Status: "unavailable"})
		return
	}
	s.writeJSON(w, r, http.StatusOK, healthView{Status: "ok"})
}
