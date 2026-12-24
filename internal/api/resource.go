package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

// serviceHandler handles a request with the service of its project.
type serviceHandler func(http.ResponseWriter, *http.Request, *service.Service)

func (s *server) serviced(h serviceHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		svc, ok := requestService(r.Context())
		if !ok {
			s.fail(w, r, errors.New("serving the project: no service"))
			return
		}
		h(w, r, svc)
	}
}

// pathID reads the {id} of the path.
func pathID(r *http.Request, kind domain.Kind) (int64, error) {
	return domain.ParseID(kind, r.PathValue("id"))
}

// bodyID is an ID in a request body, a JSON string or integer. domain.ParseID
// validates it.
type bodyID string

func (id *bodyID) UnmarshalJSON(data []byte) error {
	var s string
	if len(data) == 0 || data[0] != '"' {
		s = string(data)
	} else if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	*id = bodyID(s)
	return nil
}

// parseBodyIDs reads a list of IDs in a request body; empty, never nil.
func parseBodyIDs(kind domain.Kind, raw []bodyID) ([]int64, error) {
	ids := make([]int64, 0, len(raw))
	for _, r := range raw {
		id, err := domain.ParseID(kind, string(r))
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// queryID reads a filter by ID, 0 when absent.
func queryID(r *http.Request, name string, kind domain.Kind) (int64, error) {
	query := r.URL.Query()
	if !query.Has(name) {
		return 0, nil
	}
	return domain.ParseID(kind, query.Get(name))
}

// resource is a kind of resource that is read, changed and deleted by ID. get is
// what a GET of one sends, and so what its ETag covers.
type resource[T any] struct {
	kind domain.Kind
	get  func(*service.Service, context.Context, int64) (T, error)
}

// read handles the GET of one.
func (res resource[T]) read(s *server) serviceHandler {
	return func(w http.ResponseWriter, r *http.Request, svc *service.Service) {
		id, err := pathID(r, res.kind)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		v, err := res.get(svc, r.Context(), id)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		s.writeTagged(w, r, http.StatusOK, v)
	}
}

// create runs write, which returns the display ID of what it created, and
// answers with the resource as read in the same transaction.
func (res resource[T]) create(s *server, w http.ResponseWriter, r *http.Request, svc *service.Service,
	write func(tx *service.Service) (string, error),
) {
	var out T
	err := svc.InTx(r.Context(), func(tx *service.Service) error {
		created, err := write(tx)
		if err != nil {
			return err
		}
		id, err := domain.ParseID(res.kind, created)
		if err != nil {
			return errors.New("reading the created resource: " + err.Error())
		}
		out, err = res.get(tx, r.Context(), id)
		return err
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeTagged(w, r, http.StatusCreated, out)
}

// update applies If-Match, runs write and reads the result, in one transaction.
func (res resource[T]) update(s *server, w http.ResponseWriter, r *http.Request, svc *service.Service,
	write func(tx *service.Service, id int64) error,
) {
	out, ok := res.apply(s, w, r, svc, func(tx *service.Service, id int64) error {
		if err := res.checkCurrent(r, tx, id); err != nil {
			return err
		}
		return write(tx, id)
	})
	if ok {
		s.writeTagged(w, r, http.StatusOK, out)
	}
}

// apply runs write and reads the resource of the path, in one transaction. When
// it returns false it has already written the error response.
func (res resource[T]) apply(s *server, w http.ResponseWriter, r *http.Request, svc *service.Service,
	write func(tx *service.Service, id int64) error,
) (T, bool) {
	var out T
	id, err := pathID(r, res.kind)
	if err != nil {
		s.fail(w, r, err)
		return out, false
	}
	err = svc.InTx(r.Context(), func(tx *service.Service) error {
		if err := write(tx, id); err != nil {
			return err
		}
		var err error
		out, err = res.get(tx, r.Context(), id)
		return err
	})
	if err != nil {
		s.fail(w, r, err)
		return out, false
	}
	return out, true
}

// remove handles a DELETE, with ?dry_run and, on a route that accepts it,
// ?force. del is the service's delete.
func (res resource[T]) remove(s *server,
	del func(tx *service.Service, ctx context.Context, id int64, force bool) (service.DeleteView, error),
) serviceHandler {
	return func(w http.ResponseWriter, r *http.Request, svc *service.Service) {
		id, err := pathID(r, res.kind)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		force, err := boolParam(r, "force")
		if err != nil {
			s.fail(w, r, err)
			return
		}
		dryRun, err := boolParam(r, "dry_run")
		if err != nil {
			s.fail(w, r, err)
			return
		}
		var out service.DeleteView
		err = svc.InTx(r.Context(), func(tx *service.Service) error {
			if err := res.checkCurrent(r, tx, id); err != nil {
				return err
			}
			var err error
			if dryRun {
				out, err = tx.PreviewDelete(r.Context(), res.kind, id, force)
			} else {
				out, err = del(tx, r.Context(), id, force)
			}
			return err
		})
		if err != nil {
			s.fail(w, r, err)
			return
		}
		s.writeJSON(w, r, http.StatusOK, out)
	}
}

// checkCurrent applies the request's If-Match, if it has one, to the resource as
// tx reads it.
func (res resource[T]) checkCurrent(r *http.Request, tx *service.Service, id int64) error {
	if len(r.Header.Values(ifMatchHeader)) == 0 {
		return nil
	}
	current, err := res.get(tx, r.Context(), id)
	if err != nil {
		return err
	}
	return checkIfMatch(r, current)
}
