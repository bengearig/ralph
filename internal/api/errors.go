package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/identity"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

var (
	ErrUnauthenticated = errors.New("missing or invalid API key")
	ErrForbidden       = errors.New("forbidden")
	ErrVersionMismatch = errors.New("version mismatch")
)

const (
	codeUnauthenticated        = "unauthenticated"
	codeForbidden              = "forbidden"
	codeNotFound               = "not_found"
	codeMethodNotAllowed       = "method_not_allowed"
	codeInvalid                = "invalid"
	codeInvalidTransition      = "invalid_transition"
	codeArchived               = "archived"
	codeNeedsForce             = "needs_force"
	codeDocumentChoiceRequired = "document_choice_required"
	codeLastAdmin              = "last_admin"
	codeClaimed                = "claimed"
	codeConflict               = "conflict"
	codeVersionMismatch        = "version_mismatch"
	codeTooLarge               = "too_large"
	codeBusy                   = "busy"
	codeUnavailable            = "unavailable"
	codeInternal               = "internal"
)

const messageInternal = "internal error"

type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
	// DocumentChoice is set with document_choice_required.
	DocumentChoice *documentChoiceDetail `json:"document_choice,omitempty"`
}

// documentChoiceDetail is service.DocumentChoiceError.
type documentChoiceDetail struct {
	Initiative string                    `json:"initiative"`
	Documents  []service.DocumentSummary `json:"documents"`
	Suggested  []service.DocumentSummary `json:"suggested"`
}

// errorMappings is in match order: an error can wrap several sentinels, and the
// first hit wins.
var errorMappings = []struct {
	target error
	status int
	code   string
	header http.Header
}{
	{ErrUnauthenticated, http.StatusUnauthorized, codeUnauthenticated, http.Header{"Www-Authenticate": {"Bearer"}}},
	{ErrForbidden, http.StatusForbidden, codeForbidden, nil},
	{service.ErrBindingNeedsWrite, http.StatusForbidden, codeForbidden, nil},
	{store.ErrNotFound, http.StatusNotFound, codeNotFound, nil},
	{issuetracker.ErrNotFound, http.StatusNotFound, codeNotFound, nil},
	{domain.ErrMissingRequirement, http.StatusBadRequest, codeInvalid, nil},
	{domain.ErrInvalidTransition, http.StatusConflict, codeInvalidTransition, nil},
	{domain.ErrInvalid, http.StatusBadRequest, codeInvalid, nil},
	{service.ErrArchived, http.StatusConflict, codeArchived, nil},
	{service.ErrNeedsForce, http.StatusConflict, codeNeedsForce, nil},
	{service.ErrDocumentChoiceRequired, http.StatusConflict, codeDocumentChoiceRequired, nil},
	{identity.ErrLastAdmin, http.StatusConflict, codeLastAdmin, nil},
	{service.ErrClaimed, http.StatusConflict, codeClaimed, nil},
	{looplock.ErrLoopRunning, http.StatusConflict, codeConflict, nil},
	{store.ErrConflict, http.StatusConflict, codeConflict, nil},
	{ErrVersionMismatch, http.StatusPreconditionFailed, codeVersionMismatch, nil},
	{store.ErrBusy, http.StatusServiceUnavailable, codeBusy, http.Header{"Retry-After": {"1"}}},
	{embed.ErrUnavailable, http.StatusServiceUnavailable, codeUnavailable, nil},
	{search.ErrNotIndexed, http.StatusServiceUnavailable, codeUnavailable, nil},
	{issuetracker.ErrUnavailable, http.StatusServiceUnavailable, codeUnavailable, nil},
}

// mapped reports whether err's message is one a client is told.
func mapped(err error) bool {
	for _, m := range errorMappings {
		if errors.Is(err, m.target) {
			return true
		}
	}
	return false
}

// fail writes the response for an error met while serving r. Errors without a
// mapping are logged and hidden from the client.
func (s *server) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(r.Context().Err(), context.Canceled) {
		return
	}
	for _, m := range errorMappings {
		if !errors.Is(err, m.target) {
			continue
		}
		for name, values := range m.header {
			w.Header()[name] = slices.Clone(values)
		}
		detail := errorDetail{Code: m.code, Message: err.Error()}
		if choice, ok := errors.AsType[*service.DocumentChoiceError](err); ok {
			detail.DocumentChoice = &documentChoiceDetail{
				Initiative: choice.Initiative,
				Documents:  append([]service.DocumentSummary{}, choice.Documents...),
				Suggested:  append([]service.DocumentSummary{}, choice.Suggested...),
			}
		}
		writeErrorDetail(w, r, m.status, detail)
		return
	}
	s.log.ErrorContext(r.Context(), "request failed", "error", err, "request_id", requestID(r.Context()))
	writeError(w, r, http.StatusInternalServerError, codeInternal, messageInternal)
}

func writeError(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	writeErrorDetail(w, r, status, errorDetail{Code: code, Message: message})
}

func writeErrorDetail(w http.ResponseWriter, r *http.Request, status int, detail errorDetail) {
	detail.RequestID = requestID(r.Context())
	// Marshaling a struct of strings cannot fail.
	data, _ := json.Marshal(errorBody{Error: detail})
	send(w, status, data)
}

func send(w http.ResponseWriter, status int, data []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// A failed write means the client is gone; there is no one to tell.
	_, _ = w.Write(data)
}
