// Package api is the HTTP handler of the ralph API.
package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/identity"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/version"
	"github.com/bengearig/ralph/internal/webhook"
)

const healthRoute = "GET /v1/health"

// Options configures the handler.
type Options struct {
	// Logger receives the access log and server errors. Nil discards them.
	Logger       *slog.Logger
	MaxBodyBytes int64
	// Healthy reports whether the server can serve requests. When nil the
	// server reports itself unavailable.
	Healthy func(context.Context) error
	// Identity holds the principals and keys that requests are authenticated
	// against. When nil only the health check and the API description are served.
	Identity store.IdentityStore
	// Projects resolves the project named in a request's path.
	Projects ProjectStore
	// Services builds the service that a project's routes run on.
	Services ServiceFactory
	// Administration holds what the administration routes change. It must be
	// the store of Identity.
	Administration identity.Store
	// Now is the clock that expiry and last use are judged by. Nil means
	// time.Now.
	Now func() time.Time
	// Sender sends webhook test pings. Nil means webhook.NewSender.
	Sender *webhook.Sender
	// Env looks up the secrets of webhooks. When nil no variable is set.
	Env func(name string) (string, bool)
	// Tracker builds the tracker that issues are read from, for each request
	// that needs one. Nil means no tracker is configured.
	Tracker func() (issuetracker.Tracker, error)
	// Version is the build that clients must match. Zero means version.Get.
	Version version.Info
	// ConfirmOutline is receive.confirm_outline, which the MCP endpoint tells
	// its clients.
	ConfirmOutline bool
	// PublicHosts is server.public_hosts.
	PublicHosts []string
}

type server struct {
	log            *slog.Logger
	maxBodyBytes   int64
	healthy        func(context.Context) error
	identity       store.IdentityStore
	projects       ProjectStore
	services       ServiceFactory
	administration identity.Store
	now            func() time.Time
	sender         *webhook.Sender
	env            func(name string) (string, bool)
	tracker        func() (issuetracker.Tracker, error)
	version        version.Info
	confirmOutline bool
	publicHosts    []publicHost
	crossOrigin    *http.CrossOriginProtection
	mux            *http.ServeMux
	// patterns are the registered routes, so that tests can require each to be
	// accounted for.
	patterns []string
	// lastUse serializes the recording of when keys were used.
	lastUse sync.Mutex
}

// New returns the handler of the API.
func New(opts Options) http.Handler {
	return newServer(opts).handler()
}

func newServer(opts Options) *server {
	s := &server{
		log:            opts.Logger,
		maxBodyBytes:   opts.MaxBodyBytes,
		healthy:        opts.Healthy,
		identity:       opts.Identity,
		projects:       opts.Projects,
		services:       opts.Services,
		administration: opts.Administration,
		now:            opts.Now,
		sender:         opts.Sender,
		env:            opts.Env,
		tracker:        opts.Tracker,
		version:        opts.Version,
		confirmOutline: opts.ConfirmOutline,
		publicHosts:    publicHosts(opts.PublicHosts),
		crossOrigin:    http.NewCrossOriginProtection(),
		mux:            http.NewServeMux(),
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.healthy == nil {
		s.healthy = func(context.Context) error { return errors.New("no health check configured") }
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.sender == nil {
		s.sender = webhook.NewSender()
	}
	if s.env == nil {
		s.env = func(string) (string, bool) { return "", false }
	}
	if s.tracker == nil {
		s.tracker = noTracker
	}
	if s.version == (version.Info{}) {
		s.version = version.Get()
	}
	s.register(healthRoute, s.health)
	s.handle(openAPIRoute, nil, false, s.openAPI)
	s.projectRoutes()
	s.repositoryRoutes()
	s.principalRoutes()
	s.keyRoutes()
	s.grantRoutes()
	s.initiativeRoutes()
	s.milestoneRoutes()
	s.taskRoutes()
	s.oneOffRoutes()
	s.documentRoutes()
	s.statusRoutes()
	s.searchRoutes()
	s.eventRoutes()
	s.webhookRoutes()
	s.sourceRoutes()
	s.cardRoutes()
	s.cardJobRoutes()
	s.workRoutes()
	s.gitRoutes()
	s.claimRoutes()
	s.planRoutes()
	s.importRoutes()
	s.mcpRoutes()
	return s
}

func noTracker() (issuetracker.Tracker, error) {
	return issuetracker.Require(&config.Config{
		IssueTracker: config.IssueTrackerConfig{Provider: config.IssueTrackerNone},
	}, nil)
}

func (s *server) handler() http.Handler {
	return s.withRequestID(s.withAccessLog(s.withRecovery(s.withBodyLimit(s.withMCPGuard(s.withAuthentication(s.withClientVersion(http.HandlerFunc(s.route))))))))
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
