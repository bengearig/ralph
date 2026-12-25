package api

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/bengearig/ralph/internal/apikey"
	"github.com/bengearig/ralph/internal/domain"
)

type arity int

const (
	single arity = iota + 1
	repeatable
)

type routeOption int

// acceptsIfMatch is for a route that honors the If-Match header. The others
// refuse it rather than ignore a precondition.
const acceptsIfMatch routeOption = 1

// queryParams are the query parameters a route accepts, by name.
type queryParams map[string]arity

// handle registers a route whose requests are validated before h runs.
func (s *server) handle(pattern string, query queryParams, takesBody bool, h http.HandlerFunc) {
	s.register(pattern, validated(query, takesBody, h))
}

// register adds a route to the mux and keeps its pattern.
func (s *server) register(pattern string, h http.HandlerFunc) {
	s.mux.HandleFunc(pattern, h)
	s.patterns = append(s.patterns, pattern)
}

// validated runs h for the requests that have only the accepted parameters,
// body and precondition. Access checks belong outside it, so that they answer
// first.
func validated(query queryParams, takesBody bool, h http.HandlerFunc, options ...routeOption) http.HandlerFunc {
	ifMatch := slices.Contains(options, acceptsIfMatch)
	return func(w http.ResponseWriter, r *http.Request) {
		err := checkQuery(r.URL.RawQuery, query)
		if err == nil && !ifMatch && len(r.Header.Values(ifMatchHeader)) > 0 {
			err = errors.New("this route does not accept If-Match")
		}
		if err == nil && !takesBody {
			err = checkNoBody(r)
		}
		if err != nil {
			writeError(w, r, http.StatusBadRequest, codeInvalid, err.Error())
			return
		}
		h(w, r)
	}
}

func checkQuery(raw string, accepted queryParams) error {
	// r.URL.Query() would silently drop the pairs that do not parse.
	values, err := url.ParseQuery(raw)
	if err != nil {
		return queryParseError(raw, err)
	}
	for _, name := range slices.Sorted(maps.Keys(values)) {
		switch accepted[name] {
		case repeatable:
		case single:
			if len(values[name]) > 1 {
				return fmt.Errorf("query parameter %q is given more than once", name)
			}
		default:
			return fmt.Errorf("unknown query parameter %q", name)
		}
	}
	return nil
}

// queryParseError names the first parameter that does not parse.
func queryParseError(raw string, err error) error {
	for pair := range strings.SplitSeq(raw, "&") {
		if _, pairErr := url.ParseQuery(pair); pairErr != nil {
			name, _, _ := strings.Cut(pair, "=")
			return fmt.Errorf("invalid query parameter %q: %w", name, pairErr)
		}
	}
	return fmt.Errorf("invalid query string: %w", err)
}

// boolParam reads a query parameter that is true or false, false when absent.
func boolParam(r *http.Request, name string) (bool, error) {
	query := r.URL.Query()
	switch {
	case !query.Has(name), query.Get(name) == "false":
		return false, nil
	case query.Get(name) == "true":
		return true, nil
	}
	return false, fmt.Errorf("%w: %s must be true or false", domain.ErrInvalid, name)
}

// checkNoBody reads no more of the body than it takes to tell that there is one.
func checkNoBody(r *http.Request) error {
	if r.Body == nil {
		return nil
	}
	switch _, err := io.ReadFull(r.Body, make([]byte, 1)); {
	case err == nil:
		return errors.New("this route takes no request body")
	case errors.Is(err, io.EOF):
		return nil
	default:
		return fmt.Errorf("read request body: %w", err)
	}
}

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
			fmt.Sprintf("method %s is not allowed for %s", r.Method, apikey.Redact(r.URL.Path)))
		return
	}
	writeError(w, r, http.StatusNotFound, codeNotFound, fmt.Sprintf("no route for %s", apikey.Redact(r.URL.Path)))
}

// probe is a response writer that keeps the status and headers only.
type probe struct {
	header http.Header
	status int
}

func (p *probe) Header() http.Header         { return p.header }
func (p *probe) WriteHeader(code int)        { p.status = code }
func (p *probe) Write(b []byte) (int, error) { return len(b), nil }
