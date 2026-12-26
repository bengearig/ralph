package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/bengearig/ralph/internal/publicerr"
	"github.com/bengearig/ralph/internal/service"
)

var (
	ErrUnauthenticated = errors.New("missing or invalid API key")
	ErrForbidden       = errors.New("forbidden")
	ErrVersionMismatch = errors.New("version mismatch")
)

const (
	codeUnauthenticated        = "unauthenticated"
	codeForbidden              = publicerr.CodeForbidden
	codeNotFound               = publicerr.CodeNotFound
	codeMethodNotAllowed       = "method_not_allowed"
	codeInvalid                = publicerr.CodeInvalid
	codeInvalidTransition      = publicerr.CodeInvalidTransition
	codeArchived               = publicerr.CodeArchived
	codeNeedsForce             = publicerr.CodeNeedsForce
	codeDocumentChoiceRequired = publicerr.CodeDocumentChoiceRequired
	codeLastAdmin              = publicerr.CodeLastAdmin
	codeClaimed                = publicerr.CodeClaimed
	codeConflict               = publicerr.CodeConflict
	codeVersionMismatch        = "version_mismatch"
	codeTooLarge               = "too_large"
	codeBusy                   = publicerr.CodeBusy
	codeUnavailable            = publicerr.CodeUnavailable
	codeInternal               = "internal"
)

const messageInternal = publicerr.MessageInternal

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

// errorMappings is publicerr.Mappings, in its match order, after the errors that
// only the API has.
var errorMappings = slices.Concat([]publicerr.Mapping{
	{Target: ErrUnauthenticated, Status: http.StatusUnauthorized, Code: codeUnauthenticated, Header: http.Header{"Www-Authenticate": {"Bearer"}}},
	{Target: ErrForbidden, Status: http.StatusForbidden, Code: codeForbidden},
	{Target: ErrVersionMismatch, Status: http.StatusPreconditionFailed, Code: codeVersionMismatch},
}, publicerr.Mappings)

// mapped reports whether err's message is one a client is told.
func mapped(err error) bool {
	for _, m := range errorMappings {
		if errors.Is(err, m.Target) {
			return true
		}
	}
	return false
}

// fail writes the response for an error met while serving r. Errors without a
// mapping are logged and hidden from the client, as are the private parts of
// mapped ones.
func (s *server) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(r.Context().Err(), context.Canceled) {
		return
	}
	for _, m := range errorMappings {
		if !errors.Is(err, m.Target) {
			continue
		}
		for name, values := range m.Header {
			w.Header()[name] = slices.Clone(values)
		}
		detail := errorDetail{Code: m.Code, Message: publicerr.Message(err)}
		if detail.Message != err.Error() {
			s.log.ErrorContext(r.Context(), "request failed", "error", err, "request_id", requestID(r.Context()))
		}
		if choice, ok := errors.AsType[*service.DocumentChoiceError](err); ok {
			detail.DocumentChoice = &documentChoiceDetail{
				Initiative: choice.Initiative,
				Documents:  append([]service.DocumentSummary{}, choice.Documents...),
				Suggested:  append([]service.DocumentSummary{}, choice.Suggested...),
			}
		}
		writeErrorDetail(w, r, m.Status, detail)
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
