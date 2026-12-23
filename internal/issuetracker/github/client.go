package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/version"
)

const (
	defaultBaseURL  = "https://api.github.com"
	apiVersion      = "2022-11-28"
	maxResponseBody = 1 << 20
	maxBodySnippet  = 200
)

// Client is a low-level GitHub REST client. It makes one attempt per call.
type Client struct {
	baseURL string
	token   string
	timeout time.Duration
	http    *http.Client
}

// classified adds a sentinel to an error without changing its message.
type classified struct{ err, kind error }

func (e classified) Error() string   { return e.err.Error() }
func (e classified) Unwrap() []error { return []error{e.err, e.kind} }

func unavailable(err error) error { return classified{err, issuetracker.ErrUnavailable} }

// NewClient reads the token from the variable named by tokenEnv through
// lookup. httpClient may be nil, in which case a client with the given timeout
// is used. An empty baseURL means api.github.com.
func NewClient(tokenEnv string, timeout time.Duration, lookup func(string) (string, bool), httpClient *http.Client, baseURL string) (*Client, error) {
	token, ok := lookup(tokenEnv)
	if !ok || strings.TrimSpace(token) == "" {
		return nil, classified{errors.New("the environment variable named by issue_tracker.github.token_env is not set or is blank"), domain.ErrInvalid}
	}
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: timeout}
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		timeout: timeout,
		http:    httpClient,
	}, nil
}

func (c *Client) do(ctx context.Context, method, path string) ([]byte, error) {
	data, _, err := c.send(ctx, method, path, nil)
	return data, err
}

// send makes one request, with payload as its JSON body when it is not nil,
// and returns the response body and headers.
func (c *Client) send(ctx context.Context, method, path string, payload any) ([]byte, http.Header, error) {
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, nil, fmt.Errorf("github: %s %s: encode request: %w", method, path, err)
		}
		body = bytes.NewReader(encoded)
	}
	if c.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return nil, nil, fmt.Errorf("github: %s %s: %w", method, path, c.scrub(err))
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", names.Binary+"/"+version.Get().Version)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, unavailable(fmt.Errorf("github: %s %s: %w", method, path, c.scrub(err)))
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody+1))
	if err != nil {
		return nil, nil, unavailable(fmt.Errorf("github: %s %s: read response: %w", method, path, c.scrub(err)))
	}
	if len(data) > maxResponseBody {
		return nil, nil, unavailable(fmt.Errorf("github: %s %s: response exceeds %d bytes", method, path, maxResponseBody))
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, nil, c.apiError(method, path, resp.StatusCode, data)
	}
	return data, resp.Header, nil
}

// scrub keeps the token out of an error.
func (c *Client) scrub(err error) error {
	if !strings.Contains(err.Error(), c.token) {
		return err
	}
	return fmt.Errorf("%s", strings.ReplaceAll(err.Error(), c.token, "***"))
}

func (c *Client) apiError(method, path string, status int, body []byte) error {
	// Masked before it is shortened, which could otherwise leave part of the token.
	msg := responseMessage(bytes.ReplaceAll(body, []byte(c.token), []byte("***")))
	msg = strings.ReplaceAll(msg, c.token, "***")
	s := fmt.Sprintf("github: %s %s: %d %s", method, path, status, http.StatusText(status))
	if msg != "" {
		s += ": " + msg
	}
	write := method != http.MethodGet
	switch {
	case status == http.StatusGone:
		s += "; issues are disabled for the repository"
	case write && (status == http.StatusForbidden || status == http.StatusNotFound):
		s += "; check that the token can write issues and comments in the repository (the Issues read and write permission, or the repo scope)"
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		s += "; check the token and that it can read issues in the repository"
	case status == http.StatusNotFound:
		s += "; check the reference, and that the token can see the repository"
	}
	err := errors.New(s)
	switch {
	case status == http.StatusNotFound || status == http.StatusGone:
		return classified{err, issuetracker.ErrNotFound}
	case status == http.StatusUnauthorized || status == http.StatusForbidden ||
		status == http.StatusTooManyRequests || status >= http.StatusInternalServerError:
		return unavailable(err)
	}
	return err
}

func responseMessage(body []byte) string {
	var parsed struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil && strings.TrimSpace(parsed.Message) != "" {
		return truncate(strings.TrimSpace(parsed.Message))
	}
	return truncate(strings.TrimSpace(string(body)))
}

func truncate(s string) string {
	if len(s) <= maxBodySnippet {
		return s
	}
	return strings.TrimSpace(strings.ToValidUTF8(s[:maxBodySnippet], "")) + "…"
}
