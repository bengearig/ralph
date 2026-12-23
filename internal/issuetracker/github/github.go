// Package github reads issues from GitHub Issues (github.com, REST API).
package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/issuetracker"
)

// Name is the provider's config identifier.
const Name = config.IssueTrackerGitHub

const refForms = "https://github.com/<owner>/<repo>/issues/<number> or <owner>/<repo>#<number>"

var (
	ownerPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,37}[A-Za-z0-9])?$`)
	repoPattern  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	shortPattern = regexp.MustCompile(`^([^/#\s]+)/([^/#\s]+)#(.+)$`)
)

func init() {
	issuetracker.Register(Name, newTracker)
}

func newTracker(cfg *config.Config, env func(string) (string, bool)) (issuetracker.Tracker, error) {
	c, err := NewClient(cfg.IssueTracker.GitHub.TokenEnv, cfg.IssueTracker.Timeout, envOrOS(env), nil, "")
	if err != nil {
		return nil, err
	}
	return &Tracker{client: c}, nil
}

func envOrOS(env func(string) (string, bool)) func(string) (string, bool) {
	if env == nil {
		return os.LookupEnv
	}
	return env
}

// Tracker reads issues from GitHub.
type Tracker struct {
	client *Client
}

var _ issuetracker.Tracker = (*Tracker)(nil)

// New returns a tracker over client.
func New(client *Client) *Tracker { return &Tracker{client: client} }

func (*Tracker) Name() string { return Name }

func refError(raw, why string) error {
	return fmt.Errorf("%w: issue reference %q: %s; use %s", domain.ErrInvalid, raw, why, refForms)
}

// ParseRef accepts an issue's github.com URL or owner/repo#number.
func (*Tracker) ParseRef(raw string) (issuetracker.Ref, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return issuetracker.Ref{}, refError(raw, "it is empty")
	}
	var owner, repo, num string
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return issuetracker.Ref{}, refError(raw, "it is not a valid URL")
		}
		if (u.Scheme != "https" && u.Scheme != "http") || !strings.EqualFold(u.Hostname(), "github.com") {
			return issuetracker.Ref{}, refError(raw, "the host must be github.com")
		}
		segs := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(segs) == 4 && segs[2] == "pull" {
			return issuetracker.Ref{}, refError(raw, "it is a pull request, not an issue")
		}
		if len(segs) != 4 || segs[2] != "issues" {
			return issuetracker.Ref{}, refError(raw, "the URL is not an issue URL")
		}
		owner, repo, num = segs[0], segs[1], segs[3]
	} else {
		m := shortPattern.FindStringSubmatch(s)
		if m == nil {
			return issuetracker.Ref{}, refError(raw, "it is not a recognized form")
		}
		owner, repo, num = m[1], m[2], m[3]
	}
	if !ownerPattern.MatchString(owner) {
		return issuetracker.Ref{}, refError(raw, fmt.Sprintf("owner %q is not a valid GitHub owner name", owner))
	}
	if !repoPattern.MatchString(repo) || repo == "." || repo == ".." {
		return issuetracker.Ref{}, refError(raw, fmt.Sprintf("repository %q is not a valid GitHub repository name", repo))
	}
	n, err := strconv.Atoi(num)
	if err != nil || n <= 0 {
		return issuetracker.Ref{}, refError(raw, fmt.Sprintf("issue number %q is not a positive integer", num))
	}
	return issuetracker.Ref{Provider: Name, Namespace: owner, Repository: repo, Number: n}, nil
}

// Read fetches the issue. A pull request is refused.
func (t *Tracker) Read(ctx context.Context, ref issuetracker.Ref) (issuetracker.Issue, error) {
	path := issuePath(ref)
	data, err := t.client.do(ctx, http.MethodGet, path)
	if err != nil {
		return issuetracker.Issue{}, err
	}
	var payload struct {
		Title       string          `json:"title"`
		Body        *string         `json:"body"`
		State       string          `json:"state"`
		HTMLURL     string          `json:"html_url"`
		UpdatedAt   string          `json:"updated_at"`
		PullRequest json.RawMessage `json:"pull_request"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return issuetracker.Issue{}, unavailable(fmt.Errorf("github: GET %s: decode response: %w", path, err))
	}
	if len(payload.PullRequest) > 0 && string(payload.PullRequest) != "null" {
		return issuetracker.Issue{}, fmt.Errorf("%w: %s is a pull request, not an issue", domain.ErrInvalid, ref)
	}
	issue := issuetracker.Issue{
		Ref:      ref,
		Title:    payload.Title,
		State:    payload.State,
		URL:      payload.HTMLURL,
		Revision: payload.UpdatedAt,
	}
	if payload.Body != nil {
		issue.Body = *payload.Body
	}
	return issue, nil
}

const (
	commentsPerPage  = 100
	maxCommentPages  = 50
	markerLinePrefix = "<!-- ralph:initiative:"
	markerLineSuffix = " -->"
)

var nextLink = regexp.MustCompile(`<([^>]*)>\s*;[^,]*\brel="?next"?`)

type comment struct {
	ID   int64  `json:"id"`
	Body string `json:"body"`
}

func issuePath(ref issuetracker.Ref) string {
	return fmt.Sprintf("/repos/%s/%s/issues/%d", url.PathEscape(ref.Namespace), url.PathEscape(ref.Repository), ref.Number)
}

// UpsertStatusComment writes body under a marker line naming marker, in the
// first comment that has that line, or in a new comment.
func (t *Tracker) UpsertStatusComment(ctx context.Context, ref issuetracker.Ref, marker, body string) error {
	line := markerLinePrefix + marker + markerLineSuffix
	text := line + "\n" + body
	found, err := t.findComment(ctx, ref, line)
	if err != nil {
		return err
	}
	switch {
	case found == nil:
		_, _, err = t.client.send(ctx, http.MethodPost, issuePath(ref)+"/comments", map[string]string{"body": text})
	case found.Body == text:
		return nil
	default:
		path := fmt.Sprintf("/repos/%s/%s/issues/comments/%d", url.PathEscape(ref.Namespace), url.PathEscape(ref.Repository), found.ID)
		_, _, err = t.client.send(ctx, http.MethodPatch, path, map[string]string{"body": text})
	}
	return err
}

func (t *Tracker) findComment(ctx context.Context, ref issuetracker.Ref, line string) (*comment, error) {
	path := fmt.Sprintf("%s/comments?per_page=%d", issuePath(ref), commentsPerPage)
	for page := 0; page < maxCommentPages; page++ {
		data, header, err := t.client.send(ctx, http.MethodGet, path, nil)
		if err != nil {
			return nil, err
		}
		var comments []comment
		if err := json.Unmarshal(data, &comments); err != nil {
			return nil, unavailable(fmt.Errorf("github: GET %s: decode response: %w", path, err))
		}
		for i := range comments {
			if strings.Contains(comments[i].Body, line) {
				return &comments[i], nil
			}
		}
		next, ok := nextPath(header)
		if !ok {
			return nil, nil
		}
		path = next
	}
	return nil, fmt.Errorf("github: %s has more than %d pages of comments; ralph's status comment was not searched for past them", ref, maxCommentPages)
}

// nextPath returns the request URI of the Link header's next page. Only the
// path and query are kept, so the token goes to the configured host alone.
func nextPath(header http.Header) (string, bool) {
	for _, v := range header.Values("Link") {
		m := nextLink.FindStringSubmatch(v)
		if m == nil {
			continue
		}
		u, err := url.Parse(m[1])
		if err != nil || u.RequestURI() == "" {
			return "", false
		}
		return u.RequestURI(), true
	}
	return "", false
}

// Close closes the issue as completed. Closing a closed issue succeeds.
func (t *Tracker) Close(ctx context.Context, ref issuetracker.Ref) error {
	_, _, err := t.client.send(ctx, http.MethodPatch, issuePath(ref), map[string]string{"state": "closed", "state_reason": "completed"})
	return err
}
