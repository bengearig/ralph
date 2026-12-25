package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/apikey"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/mcpserver"
	"github.com/bengearig/ralph/internal/service"
)

// mcpRoute is not part of the API: it is not under apiPath or in openapi.yaml.
const mcpRoute = "POST /projects/{slug}/mcp"

type mcpServerKey struct{}

// mcpRoutes mounts MCP without sessions. Each request is authorized like a
// project's other routes and served by an MCP server of its own.
func (s *server) mcpRoutes() {
	// The SDK logs every connection and disconnection, which the access log covers.
	log := slog.New(minLevel{s.log.Handler(), slog.LevelWarn})
	schemas := mcp.NewSchemaCache()
	transport := mcp.NewStreamableHTTPHandler(
		// The SDK asks more than once per request.
		func(r *http.Request) *mcp.Server {
			srv, _ := r.Context().Value(mcpServerKey{}).(*mcp.Server)
			return srv
		},
		&mcp.StreamableHTTPOptions{
			Stateless:                    true,
			JSONResponse:                 true,
			MaxRequestBodyBytes:          s.maxBodyBytes,
			PropagateRequestCancellation: true,
			// withMCPGuard checks the host, and knows the public ones.
			DisableLocalhostProtection: true,
			Logger:                     log,
		})
	s.register(mcpRoute, s.withProject(domain.RoleRead, func(w http.ResponseWriter, r *http.Request) {
		project, role, ok := requestProject(r.Context())
		svc, hasService := requestService(r.Context())
		if !ok || !hasService {
			s.fail(w, r, errors.New("serving MCP: no project"))
			return
		}
		srv := mcpserver.New(svc, s.version.Version, log, mcpserver.Options{
			Hosted:         true,
			ProjectSlug:    project.Slug,
			RequestID:      requestID(r.Context()),
			NoWrite:        !role.AllowsWrite() || service.ProjectWritable(project) != nil,
			ConfirmOutline: s.confirmOutline,
			SchemaCache:    schemas,
		})
		transport.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), mcpServerKey{}, srv)))
	}))
}

type publicHost struct {
	name string
	// port 0 matches any.
	port uint16
}

// publicHosts skips the entries that configuration validation refuses.
func publicHosts(entries []string) []publicHost {
	var out []publicHost
	for _, entry := range entries {
		if name, port, ok := config.ParseHost(entry); ok {
			out = append(out, publicHost{name, port})
		}
	}
	return out
}

func (s *server) acceptsHost(hostport string) bool {
	host, port, ok := config.ParseHost(hostport)
	if !ok {
		return false
	}
	if addr, err := netip.ParseAddr(host); host == "localhost" || err == nil && addr.IsLoopback() {
		return true
	}
	return slices.ContainsFunc(s.publicHosts, func(h publicHost) bool {
		return h.name == host && (h.port == 0 || h.port == port)
	})
}

// withMCPGuard refuses requests to the MCP endpoint that name an unaccepted host,
// as after DNS rebinding, or come from a browser on another origin. It goes
// before authentication.
func (s *server) withMCPGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Every method of the path is guarded, so it is matched as a POST.
		post := r.WithContext(r.Context())
		post.Method = http.MethodPost
		if _, pattern := s.mux.Handler(post); pattern != mcpRoute {
			next.ServeHTTP(w, r)
			return
		}
		if !s.acceptsHost(r.Host) {
			// The host is the client's to choose, and may hold a key by mistake.
			s.fail(w, r, fmt.Errorf("%w: host %q is not accepted; the server's administrator can add it to server.public_hosts",
				ErrForbidden, apikey.Redact(r.Host)))
			return
		}
		if err := s.crossOrigin.Check(r); err != nil {
			s.fail(w, r, fmt.Errorf("%w: %w", ErrForbidden, err))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// minLevel drops the records below level.
type minLevel struct {
	slog.Handler
	level slog.Level
}

func (h minLevel) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= h.level && h.Handler.Enabled(ctx, level)
}

func (h minLevel) WithAttrs(attrs []slog.Attr) slog.Handler {
	return minLevel{h.Handler.WithAttrs(attrs), h.level}
}

func (h minLevel) WithGroup(name string) slog.Handler {
	return minLevel{h.Handler.WithGroup(name), h.level}
}
