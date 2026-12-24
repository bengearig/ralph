package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/version"
)

const (
	maxErrorBody = 1 << 20
	// pageLimit is the largest page the API gives.
	pageLimit = 500
)

// request is one call of a route. path is below the client's root and escaped.
type request struct {
	method string
	path   string
	query  url.Values
	// body is sent as JSON when it is not nil.
	body any
	kind routeKind
}

// do makes the request once and reads a successful answer into out, unless out
// is nil. It returns the status of a success.
func (c *Client) do(ctx context.Context, r request, out any) (int, error) {
	var body io.Reader
	if r.body != nil {
		data, err := json.Marshal(r.body)
		if err != nil {
			return 0, fmt.Errorf("encoding the request: %w", err)
		}
		body = bytes.NewReader(data)
	}
	target := c.base + c.root + r.path
	if len(r.query) > 0 {
		target += "?" + r.query.Encode()
	}
	bounded, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(bounded, r.method, target, body)
	if err != nil {
		return 0, errors.New(c.redact("building the request: " + err.Error()))
	}
	// A body that cannot be read again keeps the transport from resending it.
	req.GetBody = nil
	c.authorize(req.Header)
	req.Header.Set(version.Header, c.version.HeaderValue())
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", names.Binary)
	if r.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	changes := r.method != http.MethodGet && r.query.Get("dry_run") != "true"
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, c.transportError(ctx, bounded, changes, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		if err != nil {
			return 0, c.transportError(ctx, bounded, changes, err)
		}
		return 0, c.responseError(r.kind, resp.StatusCode, []byte(c.redact(string(data))))
	}
	if err := c.checkVersion(resp.Header.Get(version.Header)); err != nil {
		return 0, err
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return resp.StatusCode, nil
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, c.transportError(ctx, bounded, changes, err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return 0, errors.New(c.redact(fmt.Sprintf("reading the answer of %s: %v", c.base, err)))
	}
	return resp.StatusCode, nil
}

// checkVersion refuses an answer from a build this one does not go with, as a
// server too old to check the request's version gives.
func (c *Client) checkVersion(header string) error {
	theirs := version.ParseHeader(header)
	if version.Compatible(c.version, theirs) {
		return nil
	}
	server := "states no version"
	if header != "" {
		server = "runs " + c.redact(header)
	}
	fix := "use a client and a server of the same build"
	if theirs.Release() {
		fix = fmt.Sprintf("run `%s update --version %s`", names.Binary, theirs.Version)
	}
	return newError(fmt.Sprintf("version mismatch: the server at %s %s and this is %s; %s",
		c.base, server, c.version.HeaderValue(), fix), ErrVersionMismatch)
}

// transportError words a failure to exchange a request. The cause is not
// wrapped, as it could hold the key. changes says the request could have made one.
func (c *Client) transportError(ctx, bounded context.Context, changes bool, cause error) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("request to %s: %w", c.base, err)
	}
	var msg string
	if errors.Is(bounded.Err(), context.DeadlineExceeded) {
		msg = fmt.Sprintf("the %s server at %s did not answer within %s; check that it is running, or raise remote.timeout",
			names.Binary, c.base, c.timeout)
	} else {
		if failed, ok := errors.AsType[*url.Error](cause); ok {
			cause = failed.Err
		}
		msg = fmt.Sprintf("cannot reach the %s server at %s: %s; check %s and that the server is running",
			names.Binary, c.base, c.redact(cause.Error()), c.words.url)
	}
	if changes {
		msg += "; the change may or may not have been made"
	}
	return newError(msg, ErrUnreachable)
}

func (c *Client) get(ctx context.Context, path string, query url.Values, out any) error {
	_, err := c.do(ctx, request{method: http.MethodGet, path: path, query: query}, out)
	return err
}

func (c *Client) send(ctx context.Context, method, path string, body, out any) error {
	_, err := c.do(ctx, request{method: method, path: path, body: body}, out)
	return err
}

// fetch returns what a route answers with.
func fetch[T any](ctx context.Context, c *Client, r request) (T, error) {
	var out, none T
	if _, err := c.do(ctx, r, &out); err != nil {
		return none, err
	}
	return out, nil
}

func getOne[T any](ctx context.Context, c *Client, path string) (T, error) {
	return fetch[T](ctx, c, request{method: http.MethodGet, path: path})
}

func post[T any](ctx context.Context, c *Client, path string, body any) (T, error) {
	return fetch[T](ctx, c, request{method: http.MethodPost, path: path, body: body})
}

func patch[T any](ctx context.Context, c *Client, path string, body any) (T, error) {
	return fetch[T](ctx, c, request{method: http.MethodPatch, path: path, body: body})
}

func put[T any](ctx context.Context, c *Client, path string, body any) (T, error) {
	return fetch[T](ctx, c, request{method: http.MethodPut, path: path, body: body})
}

// listAll follows a list's cursors to its end.
func listAll[T any](ctx context.Context, c *Client, path string, query url.Values) ([]T, error) {
	return listUpTo[T](ctx, c, path, query, 0)
}

// listUpTo is listAll ending after at most limit items; 0 means no limit.
func listUpTo[T any](ctx context.Context, c *Client, path string, query url.Values, limit int) ([]T, error) {
	if query == nil {
		query = url.Values{}
	}
	out := []T{}
	seen := map[string]bool{}
	for {
		size := pageLimit
		if limit > 0 {
			size = min(size, limit-len(out))
		}
		query.Set("limit", fmt.Sprint(size))
		var page struct {
			Items      []T    `json:"items"`
			NextCursor string `json:"next_cursor"`
		}
		if err := c.get(ctx, path, query, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if limit > 0 && len(out) >= limit {
			return out[:limit], nil
		}
		if page.NextCursor == "" {
			return out, nil
		}
		if seen[page.NextCursor] {
			return nil, fmt.Errorf("%s repeated a page of %s", c.base, path)
		}
		seen[page.NextCursor] = true
		query.Set("cursor", page.NextCursor)
	}
}

// isSegment reports whether s can be one segment of a path. A server would
// clean a dot segment away and redirect.
func isSegment(s string) bool { return s != "" && s != "." && s != ".." }

// itemPath is the path of the resource of a kind, such as /tasks/T-3.
func itemPath(kind domain.Kind, id int64) string {
	return "/" + strings.ToLower(string(kind)) + "s/" + domain.FormatID(kind, id)
}

// workPrefix is what the path of a read starts with in this view.
func (c *Client) workPrefix() string {
	if c.implicit {
		return "/work"
	}
	return ""
}
