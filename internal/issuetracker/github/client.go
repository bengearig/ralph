package github

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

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

// NewClient reads the token from the variable named by tokenEnv through
// lookup. httpClient may be nil, in which case a client with the given timeout
// is used. An empty baseURL means api.github.com.
func NewClient(tokenEnv string, timeout time.Duration, lookup func(string) (string, bool), httpClient *http.Client, baseURL string) (*Client, error) {
	token, ok := lookup(tokenEnv)
	if !ok || strings.TrimSpace(token) == "" {
		return nil, fmt.Errorf("the environment variable named by issue_tracker.github.token_env is not set or is blank")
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
	if c.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, nil)
	if err != nil {
		return nil, fmt.Errorf("github: %s %s: %w", method, path, c.scrub(err))
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", names.Binary+"/"+version.Get().Version)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("github: %s %s: %w", method, path, c.scrub(err))
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody+1))
	if err != nil {
		return nil, fmt.Errorf("github: %s %s: read response: %w", method, path, c.scrub(err))
	}
	if len(data) > maxResponseBody {
		return nil, fmt.Errorf("github: %s %s: response exceeds %d bytes", method, path, maxResponseBody)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, c.apiError(method, path, resp.StatusCode, data)
	}
	return data, nil
}

// scrub keeps the token out of an error.
func (c *Client) scrub(err error) error {
	if !strings.Contains(err.Error(), c.token) {
		return err
	}
	return fmt.Errorf("%s", strings.ReplaceAll(err.Error(), c.token, "***"))
}

func (c *Client) apiError(method, path string, status int, body []byte) error {
	msg := responseMessage(body)
	msg = strings.ReplaceAll(msg, c.token, "***")
	s := fmt.Sprintf("github: %s %s: %d %s", method, path, status, http.StatusText(status))
	if msg != "" {
		s += ": " + msg
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		s += "; check the token and that it can read issues in the repository"
	case http.StatusNotFound:
		s += "; check the reference, and that the token can see the repository"
	}
	return fmt.Errorf("%s", s)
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
