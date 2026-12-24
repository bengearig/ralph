package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/identity"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

// serveFailure serves a route that fails with err.
func serveFailure(t *testing.T, log io.Writer, err error) *httptest.ResponseRecorder {
	t.Helper()
	s := newServer(testOptions(log))
	s.mux.HandleFunc("GET /test/fail", func(w http.ResponseWriter, r *http.Request) {
		s.fail(w, r, err)
	})
	return serve(t, s.handler(), http.MethodGet, "/test/fail", "", "")
}

func TestErrorMapping(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"unauthenticated", ErrUnauthenticated, 401, "unauthenticated"},
		{"forbidden", ErrForbidden, 403, "forbidden"},
		{"not found", store.ErrNotFound, 404, "not_found"},
		{"invalid transition", domain.ErrInvalidTransition, 409, "invalid_transition"},
		{"invalid transition wrapped as invalid",
			fmt.Errorf("%w: %w", domain.ErrInvalid, domain.ErrInvalidTransition), 409, "invalid_transition"},
		{"missing requirement", domain.Task{Status: domain.StatusProposed}.CheckTransition(domain.StatusTodo, ""),
			400, "invalid"},
		{"invalid", domain.ErrInvalid, 400, "invalid"},
		{"archived", service.ErrArchived, 409, "archived"},
		{"needs force", service.ErrNeedsForce, 409, "needs_force"},
		{"document choice required", service.ErrDocumentChoiceRequired, 409, "document_choice_required"},
		{"document choice error", &service.DocumentChoiceError{Initiative: "I-1"}, 409, "document_choice_required"},
		{"last admin", identity.ErrLastAdmin, 409, "last_admin"},
		{"loop running", looplock.ErrLoopRunning, 409, "conflict"},
		{"claimed", service.ErrClaimed, 409, "claimed"},
		{"conflict", store.ErrConflict, 409, "conflict"},
		{"version mismatch", ErrVersionMismatch, 412, "version_mismatch"},
		{"busy", store.ErrBusy, 503, "busy"},
		{"embedder unavailable", embed.ErrUnavailable, 503, "unavailable"},
		{"not indexed", search.ErrNotIndexed, 503, "unavailable"},
	}
	for _, tt := range tests {
		for form, err := range map[string]error{"bare": tt.err, "wrapped": fmt.Errorf("doing it: %w", tt.err)} {
			t.Run(tt.name+"/"+form, func(t *testing.T) {
				t.Parallel()
				var log bytes.Buffer
				w := serveFailure(t, &log, err)
				detail := wantError(t, w, tt.status, tt.code)
				if detail.Message != err.Error() {
					t.Errorf("message = %q, want %q", detail.Message, err)
				}
				challenge, retry := "", ""
				switch tt.code {
				case "unauthenticated":
					challenge = "Bearer"
				case "busy":
					retry = "1"
				}
				if got := w.Header().Get("WWW-Authenticate"); got != challenge {
					t.Errorf("WWW-Authenticate = %q, want %q", got, challenge)
				}
				if got := w.Header().Get("Retry-After"); got != retry {
					t.Errorf("Retry-After = %q, want %q", got, retry)
				}
				if got := logLines(t, &log, "request failed"); len(got) != 0 {
					t.Errorf("logged %v", got)
				}
			})
		}
	}
}

func TestInternalError(t *testing.T) {
	t.Parallel()
	const secret = "open /secret/path: permission denied"
	for name, err := range map[string]error{
		"unknown": errors.New(secret),
		// The request is still live, so this cancellation is the server's own.
		"inner cancellation": fmt.Errorf("%s: %w", secret, context.Canceled),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var log bytes.Buffer
			w := serveFailure(t, &log, err)
			detail := wantError(t, w, http.StatusInternalServerError, codeInternal)
			if detail.Message != messageInternal {
				t.Errorf("message = %q", detail.Message)
			}
			if strings.Contains(w.Body.String(), "secret") {
				t.Errorf("body leaks the cause: %s", w.Body)
			}
			lines := logLines(t, &log, "request failed")
			if len(lines) != 1 || lines[0]["level"] != "ERROR" || lines[0]["error"] != err.Error() ||
				lines[0]["request_id"] != detail.RequestID {
				t.Errorf("logged %v", lines)
			}
		})
	}
}

func TestCancelledRequest(t *testing.T) {
	t.Parallel()
	for name, err := range map[string]error{
		"cancellation": fmt.Errorf("query: %w", context.Canceled),
		"unknown":      errors.New("interrupted"),
		"mapped":       store.ErrNotFound,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var log bytes.Buffer
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			w := httptest.NewRecorder()
			newServer(testOptions(&log)).fail(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil), err)
			// An untouched recorder still reads as 200.
			if w.Code != http.StatusOK || w.Body.Len() != 0 || len(w.Header()) != 0 || w.Flushed {
				t.Errorf("wrote %d %v %q", w.Code, w.Header(), w.Body)
			}
			if log.Len() != 0 {
				t.Errorf("logged %s", &log)
			}
		})
	}
}
