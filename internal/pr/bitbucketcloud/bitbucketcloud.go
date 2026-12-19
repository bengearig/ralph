// Package bitbucketcloud opens pull requests on Bitbucket Cloud
// (bitbucket.org, REST API 2.0).
package bitbucketcloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/pr"
)

// Name is the provider's config identifier.
const Name = config.PRBitbucketCloud

func init() {
	pr.Register(Name, pr.Registration{Locate: locate, New: newProvider, Link: link})
}

func locate(cfg *config.Config, remoteURL string) (pr.Coordinates, error) {
	b := cfg.PR.BitbucketCloud
	if b.Workspace != "" && b.RepoSlug != "" {
		return pr.Coordinates{Namespace: b.Workspace, Repository: b.RepoSlug}, nil
	}
	if strings.TrimSpace(remoteURL) == "" {
		return pr.Coordinates{}, fmt.Errorf("no Bitbucket Cloud repository: the repository has no remote URL; set pr.bitbucket_cloud.workspace and pr.bitbucket_cloud.repo_slug, or give the repository a remote URL (%s project repo update <repository> --remote-url <url>)", names.Binary)
	}
	c, err := pr.SplitOwnerRepo(remoteURL, "bitbucket.org")
	if err != nil {
		return pr.Coordinates{}, fmt.Errorf("no Bitbucket Cloud repository: %w; set pr.bitbucket_cloud.workspace and pr.bitbucket_cloud.repo_slug, or fix the repository's remote URL (%s project repo update <repository> --remote-url <url>)", err, names.Binary)
	}
	return c, nil
}

func newProvider(cfg *config.Config, c pr.Coordinates) pr.Provider {
	return New(c, cfg.PR.BitbucketCloud, cfg.PR.Timeout, os.LookupEnv)
}

func link(namespace, repository string, number int) string {
	return fmt.Sprintf("https://bitbucket.org/%s/%s/pull-requests/%d",
		url.PathEscape(namespace), url.PathEscape(repository), number)
}

// Provider targets one Bitbucket Cloud repository.
type Provider struct {
	workspace string
	repoSlug  string
	cfg       config.BitbucketCloudConfig
	timeout   time.Duration
	lookup    func(string) (string, bool)
	http      *http.Client
	baseURL   string
}

var _ pr.Provider = (*Provider)(nil)

// New returns a provider for the public Bitbucket Cloud API; lookup reads
// environment variables.
func New(c pr.Coordinates, cfg config.BitbucketCloudConfig, timeout time.Duration, lookup func(string) (string, bool)) *Provider {
	return NewWithClient(c, cfg, timeout, lookup, nil, "")
}

// NewWithClient is New with an explicit HTTP client and API base URL; either
// may be zero to use the default.
func NewWithClient(c pr.Coordinates, cfg config.BitbucketCloudConfig, timeout time.Duration, lookup func(string) (string, bool), httpClient *http.Client, baseURL string) *Provider {
	return &Provider{workspace: c.Namespace, repoSlug: c.Repository, cfg: cfg, timeout: timeout, lookup: lookup, http: httpClient, baseURL: baseURL}
}

func (p *Provider) Name() string { return Name }

// Validate reports every missing setting at once.
func (p *Provider) Validate() error {
	var problems []error
	if strings.TrimSpace(p.workspace) == "" {
		problems = append(problems, errors.New("pr.bitbucket_cloud.workspace is blank"))
	}
	if strings.TrimSpace(p.repoSlug) == "" {
		problems = append(problems, errors.New("pr.bitbucket_cloud.repo_slug is not set"))
	}
	if p.cfg.Auth != config.BitbucketAuthBearer {
		if _, err := requireEnv(p.lookup, p.cfg.EmailEnv, "pr.bitbucket_cloud.email_env"); err != nil {
			problems = append(problems, err)
		}
	}
	if _, err := requireEnv(p.lookup, p.cfg.TokenEnv, "pr.bitbucket_cloud.token_env"); err != nil {
		problems = append(problems, err)
	}
	return errors.Join(problems...)
}

// Create opens a pull request on the configured repository.
func (p *Provider) Create(ctx context.Context, req pr.Request) (pr.PullRequest, error) {
	if err := p.Validate(); err != nil {
		return pr.PullRequest{}, err
	}
	client, err := NewClient(p.workspace, p.repoSlug, p.cfg, p.timeout, p.lookup, p.http, p.baseURL)
	if err != nil {
		return pr.PullRequest{}, err
	}
	type branch struct {
		Branch struct {
			Name string `json:"name"`
		} `json:"branch"`
	}
	payload := struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		Source      branch `json:"source"`
		Destination branch `json:"destination"`
		Draft       bool   `json:"draft"`
	}{Title: req.Title, Description: req.Body, Draft: req.Draft}
	payload.Source.Branch.Name = req.SourceBranch
	payload.Destination.Branch.Name = req.DestinationBranch
	body, err := json.Marshal(payload)
	if err != nil {
		return pr.PullRequest{}, fmt.Errorf("bitbucket_cloud: encode pull request: %w", err)
	}
	path := fmt.Sprintf("/repositories/%s/%s/pullrequests", url.PathEscape(p.workspace), url.PathEscape(p.repoSlug))
	data, err := client.do(ctx, http.MethodPost, path, nil, body)
	if err != nil {
		return pr.PullRequest{}, err
	}
	var resp apiPullRequest
	if err := json.Unmarshal(data, &resp); err != nil {
		return pr.PullRequest{}, fmt.Errorf("bitbucket_cloud: POST %s: decode response: %w", path, err)
	}
	if resp.ID <= 0 {
		return pr.PullRequest{}, fmt.Errorf("bitbucket_cloud: POST %s: response has no pull request id", path)
	}
	return p.pullRequest(resp), nil
}

// apiPullRequest is the part of a Bitbucket pull request ralph reads.
type apiPullRequest struct {
	ID    int `json:"id"`
	Links struct {
		HTML struct {
			Href string `json:"href"`
		} `json:"html"`
	} `json:"links"`
}

func (p *Provider) pullRequest(resp apiPullRequest) pr.PullRequest {
	href := resp.Links.HTML.Href
	if href == "" {
		href = link(p.workspace, p.repoSlug, resp.ID)
	}
	return pr.PullRequest{
		ID:         fmt.Sprint(resp.ID),
		Number:     resp.ID,
		Namespace:  p.workspace,
		Repository: p.repoSlug,
		URL:        href,
	}
}

var queryEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// FindOpen returns the most recently updated open pull request from
// sourceBranch into destinationBranch.
func (p *Provider) FindOpen(ctx context.Context, sourceBranch, destinationBranch string) (pr.PullRequest, bool, error) {
	if err := p.Validate(); err != nil {
		return pr.PullRequest{}, false, err
	}
	client, err := NewClient(p.workspace, p.repoSlug, p.cfg, p.timeout, p.lookup, p.http, p.baseURL)
	if err != nil {
		return pr.PullRequest{}, false, err
	}
	query := url.Values{
		"state":   {"OPEN"},
		"q":       {fmt.Sprintf(`source.branch.name="%s" AND destination.branch.name="%s"`, queryEscaper.Replace(sourceBranch), queryEscaper.Replace(destinationBranch))},
		"sort":    {"-updated_on"},
		"pagelen": {"1"},
	}
	path := fmt.Sprintf("/repositories/%s/%s/pullrequests", url.PathEscape(p.workspace), url.PathEscape(p.repoSlug))
	data, err := client.do(ctx, http.MethodGet, path, query, nil)
	if err != nil {
		return pr.PullRequest{}, false, err
	}
	var resp struct {
		Values []apiPullRequest `json:"values"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return pr.PullRequest{}, false, fmt.Errorf("bitbucket_cloud: GET %s: decode response: %w", path, err)
	}
	if len(resp.Values) == 0 {
		return pr.PullRequest{}, false, nil
	}
	if resp.Values[0].ID <= 0 {
		return pr.PullRequest{}, false, fmt.Errorf("bitbucket_cloud: GET %s: response has no pull request id", path)
	}
	return p.pullRequest(resp.Values[0]), true, nil
}
