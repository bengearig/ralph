// Package publicerr lists the errors whose text a server sends to its clients.
// Any other error is logged and hidden.
package publicerr

import (
	"errors"
	"net/http"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/identity"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

const (
	CodeForbidden              = "forbidden"
	CodeNotFound               = "not_found"
	CodeInvalid                = "invalid"
	CodeInvalidTransition      = "invalid_transition"
	CodeArchived               = "archived"
	CodeNeedsForce             = "needs_force"
	CodeDocumentChoiceRequired = "document_choice_required"
	CodeLastAdmin              = "last_admin"
	CodeClaimed                = "claimed"
	CodeConflict               = "conflict"
	CodeBusy                   = "busy"
	CodeUnavailable            = "unavailable"
)

// MessageInternal is what a client is told about an error that is hidden.
const MessageInternal = "internal error"

// Mapping is how the API answers an error that wraps Target.
type Mapping struct {
	Target error
	Status int
	Code   string
	Header http.Header
}

// Mappings is in match order: an error can wrap several sentinels, and the first
// hit wins.
var Mappings = []Mapping{
	{service.ErrBindingNeedsWrite, http.StatusForbidden, CodeForbidden, nil},
	{store.ErrNotFound, http.StatusNotFound, CodeNotFound, nil},
	{issuetracker.ErrNotFound, http.StatusNotFound, CodeNotFound, nil},
	{domain.ErrMissingRequirement, http.StatusBadRequest, CodeInvalid, nil},
	{domain.ErrInvalidTransition, http.StatusConflict, CodeInvalidTransition, nil},
	{domain.ErrInvalid, http.StatusBadRequest, CodeInvalid, nil},
	{service.ErrArchived, http.StatusConflict, CodeArchived, nil},
	{service.ErrNeedsForce, http.StatusConflict, CodeNeedsForce, nil},
	{service.ErrDocumentChoiceRequired, http.StatusConflict, CodeDocumentChoiceRequired, nil},
	{identity.ErrLastAdmin, http.StatusConflict, CodeLastAdmin, nil},
	{service.ErrClaimed, http.StatusConflict, CodeClaimed, nil},
	{looplock.ErrLoopRunning, http.StatusConflict, CodeConflict, nil},
	{store.ErrConflict, http.StatusConflict, CodeConflict, nil},
	{store.ErrBusy, http.StatusServiceUnavailable, CodeBusy, http.Header{"Retry-After": {"1"}}},
	{embed.ErrUnavailable, http.StatusServiceUnavailable, CodeUnavailable, nil},
	{search.ErrNotIndexed, http.StatusServiceUnavailable, CodeUnavailable, nil},
	{issuetracker.ErrUnavailable, http.StatusServiceUnavailable, CodeUnavailable, nil},
}

// Is reports whether err wraps the target of one of Mappings.
func Is(err error) bool {
	for _, m := range Mappings {
		if errors.Is(err, m.Target) {
			return true
		}
	}
	return false
}

// private is an error whose own text is not for clients.
type private interface {
	error
	PublicMessage() string
}

// Message is what a client is told about err: its text, with that of a private
// error in its chain replaced. A result that differs from err.Error() means the
// server has to log err.
func Message(err error) string {
	p, ok := errors.AsType[private](err)
	if !ok {
		return err.Error()
	}
	before, after, found := strings.Cut(err.Error(), p.Error())
	if !found {
		return p.PublicMessage()
	}
	return before + p.PublicMessage() + after
}
