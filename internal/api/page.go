package api

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
)

const (
	defaultPageLimit = 100
	maxPageLimit     = 500

	// cursorSeparator parts a cursor's list from its item, and the parts of a
	// compound item key. No name or slug holds it.
	cursorSeparator = "\x00"
)

// pageParams returns the query parameters of a list, with those of its filters.
func pageParams(filters ...string) queryParams {
	params := queryParams{"limit": single, "cursor": single}
	for _, f := range filters {
		params[f] = single
	}
	return params
}

type page[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// pageRequest is which page of a list is asked for.
type pageRequest struct {
	list  string
	limit int
	// after is the key of the item the page follows, nil for the first page.
	after *string
}

// parsePage reads limit and cursor. list names the list, so that a cursor of
// another one is refused.
func parsePage(r *http.Request, list string) (pageRequest, error) {
	query := r.URL.Query()
	p := pageRequest{list: list, limit: defaultPageLimit}
	if query.Has("limit") {
		n, err := strconv.Atoi(query.Get("limit"))
		if err != nil || n < 1 || n > maxPageLimit {
			return pageRequest{}, fmt.Errorf("%w: limit must be a number from 1 to %d", domain.ErrInvalid, maxPageLimit)
		}
		p.limit = n
	}
	if query.Has("cursor") {
		data, err := base64.RawURLEncoding.DecodeString(query.Get("cursor"))
		of, key, found := strings.Cut(string(data), cursorSeparator)
		if err != nil || !found || of != list {
			return pageRequest{}, errCursor()
		}
		p.after = &key
	}
	return p, nil
}

func errCursor() error {
	return fmt.Errorf("%w: the cursor is not one of this list", domain.ErrInvalid)
}

// pageOf returns the requested page of items, which are the whole list in its
// order, or a part of it that starts no later than the cursor's item and
// reaches past the page. key identifies an item for as long as it is listed.
func pageOf[T any](p pageRequest, items []T, key func(T) string) (page[T], error) {
	if p.after != nil {
		i := slices.IndexFunc(items, func(item T) bool { return key(item) == *p.after })
		if i < 0 {
			return page[T]{}, errCursor()
		}
		items = items[i+1:]
	}
	out := page[T]{Items: []T{}}
	if len(items) > p.limit {
		items = items[:p.limit]
		out.NextCursor = base64.RawURLEncoding.EncodeToString(
			[]byte(p.list + cursorSeparator + key(items[len(items)-1])))
	}
	out.Items = append(out.Items, items...)
	return out, nil
}

// writePage writes the requested page of items.
func writePage[T any](s *server, w http.ResponseWriter, r *http.Request, p pageRequest, items []T, key func(T) string) {
	out, err := pageOf(p, items, key)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, out)
}
