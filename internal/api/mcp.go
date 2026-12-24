package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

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
			Logger:                       log,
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
