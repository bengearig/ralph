package remote

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/identity"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

var (
	// ErrUnreachable marks a server that could not be reached, did not answer in
	// time or is not serving.
	ErrUnreachable = errors.New("server unreachable")
	// ErrUnauthenticated marks a refused API key.
	ErrUnauthenticated = errors.New("API key refused")
	// ErrForbidden marks a request the key's principal may not make.
	ErrForbidden = errors.New("forbidden")
	// ErrVersionMismatch marks a server of a build this one does not go with.
	ErrVersionMismatch = errors.New("version mismatch")
	// ErrNotServed marks a method that has no route in the API.
	ErrNotServed = errors.New("not available over the server API")
)

// apiError carries a message of its own and the sentinels it matches.
type apiError struct {
	msg       string
	sentinels []error
}

func (e *apiError) Error() string   { return e.msg }
func (e *apiError) Unwrap() []error { return e.sentinels }

func newError(msg string, sentinels ...error) error {
	return &apiError{msg: msg, sentinels: sentinels}
}

func notServed(method, why string) error {
	return newError(fmt.Sprintf("%s is %v: %s", method, ErrNotServed, why), ErrNotServed)
}

// routeKind is what decides the sentinel of a code that several share; zero
// for a route with nothing of its own.
type routeKind int

const (
	// trackerRoute reads an issue, so it can miss one or find no tracker.
	trackerRoute routeKind = iota + 1
	searchRoute
	bindRoute
	// webhookAdminRoute changes or calls a webhook.
	webhookAdminRoute
)

type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code           string `json:"code"`
	Message        string `json:"message"`
	RequestID      string `json:"request_id"`
	DocumentChoice *struct {
		Initiative string                    `json:"initiative"`
		Documents  []service.DocumentSummary `json:"documents"`
		Suggested  []service.DocumentSummary `json:"suggested"`
	} `json:"document_choice"`
}

// responseError is the error of a response that is not a success. data is its
// body with the key redacted.
func (c *Client) responseError(kind routeKind, status int, data []byte) error {
	var body errorBody
	if err := json.Unmarshal(data, &body); err != nil || body.Error.Code == "" {
		return c.foreignError(status)
	}
	d := body.Error
	msg := d.Message
	switch d.Code {
	case "unauthenticated":
		return newError(fmt.Sprintf("the server refused the API key: %s; check that %s holds a current key", msg, c.words.key),
			ErrUnauthenticated)
	case "forbidden":
		sentinels := []error{ErrForbidden}
		advice := c.words.forbidden
		switch kind {
		case bindRoute:
			sentinels = append(sentinels, service.ErrBindingNeedsWrite)
		case webhookAdminRoute:
			advice = "managing and testing webhooks needs the key of an admin principal with write access to the project"
		}
		return newError(msg+"; "+advice, sentinels...)
	case "not_found":
		return c.notFoundError(kind, msg)
	case "invalid":
		// A move that lacks what it needs is sent as invalid.
		if strings.Contains(msg, domain.ErrInvalidTransition.Error()) {
			return newError(msg, domain.ErrInvalid, domain.ErrInvalidTransition, domain.ErrMissingRequirement)
		}
		return newError(msg, domain.ErrInvalid)
	case "invalid_transition":
		return newError(msg, domain.ErrInvalid, domain.ErrInvalidTransition)
	case "archived":
		return newError(msg, service.ErrArchived)
	case "needs_force":
		return newError(msg, service.ErrNeedsForce)
	case "document_choice_required":
		if choice := d.DocumentChoice; choice != nil {
			return &service.DocumentChoiceError{Initiative: choice.Initiative, Documents: choice.Documents, Suggested: choice.Suggested}
		}
		return newError(msg, service.ErrDocumentChoiceRequired)
	case "last_admin":
		return newError(msg, identity.ErrLastAdmin)
	case "claimed":
		return newError(msg, service.ErrClaimed, looplock.ErrLoopRunning)
	case "conflict":
		return newError(msg, store.ErrConflict)
	case "version_mismatch":
		return newError(msg, ErrVersionMismatch)
	case "busy":
		return newError(msg, store.ErrBusy)
	case "unavailable":
		switch {
		case kind == trackerRoute:
			return newError(msg, issuetracker.ErrUnavailable)
		case kind == searchRoute && strings.Contains(msg, search.ErrNotIndexed.Error()):
			return newError(msg, search.ErrNotIndexed)
		case kind == searchRoute:
			return newError(msg, embed.ErrUnavailable)
		}
		return newError(msg)
	case "internal":
		return newError(fmt.Sprintf("the server failed with an internal error; its log has the cause under request ID %s", d.RequestID))
	}
	return newError(msg)
}

func (c *Client) notFoundError(kind routeKind, msg string) error {
	if strings.HasPrefix(msg, fmt.Sprintf("project %q: ", c.project)) {
		return newError(msg+"; check remote.project and that the key has a grant on the project", store.ErrNotFound)
	}
	// Only the store's own messages begin or end with its sentinel's.
	sentinel := store.ErrNotFound.Error()
	if kind == trackerRoute && !strings.HasPrefix(msg, sentinel+": ") && !strings.HasSuffix(msg, ": "+sentinel) {
		return newError(msg, issuetracker.ErrNotFound)
	}
	return newError(msg, store.ErrNotFound)
}

// foreignError is the error of a response without the API's error body, such as
// one a proxy sent.
func (c *Client) foreignError(status int) error {
	switch {
	case status == http.StatusUnauthorized:
		return newError(fmt.Sprintf("%s refused the API key (HTTP %d); check that %s holds a current key",
			c.base, status, c.words.key), ErrUnauthenticated)
	case status == http.StatusForbidden:
		return newError(fmt.Sprintf("%s forbade the request (HTTP %d); check the access of the key and of any proxy in between",
			c.base, status), ErrForbidden)
	case status >= 300 && status < 400:
		return newError(fmt.Sprintf("%s answered with a redirect (HTTP %d), which is not followed; set %s to the server's own address",
			c.base, status, c.words.url))
	case status == http.StatusBadGateway, status == http.StatusServiceUnavailable, status == http.StatusGatewayTimeout:
		return newError(fmt.Sprintf("the %s server at %s is not serving (HTTP %d); check that it is running",
			names.Binary, c.base, status), ErrUnreachable)
	}
	return newError(fmt.Sprintf("%s gave an unexpected response (HTTP %d); check that %s is a %s server",
		c.base, status, c.words.url, names.Binary))
}
