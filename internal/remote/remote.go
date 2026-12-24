// Package remote is the application interface over the API of a hosted ralph.
//
// A Client makes each request once, follows no redirect and keeps its API key
// out of every error. Its errors match the sentinels the local service returns.
package remote

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/version"
)

const (
	defaultTimeout      = 30 * time.Second
	defaultPollInterval = time.Second
	// defaultQueuedPatience is a few of a server's processing intervals.
	defaultQueuedPatience = 15 * time.Second
)

var (
	_ application.Application    = (*Client)(nil)
	_ application.CardOperations = (*Client)(nil)
	_ application.PlanExport     = (*Client)(nil)
	_ application.Claims         = (*Claims)(nil)
)

// Options configures a Client.
type Options struct {
	// URL is the server's address, as config.CheckRemoteURL accepts it. A path
	// is kept as the prefix of every route.
	URL string
	// Project is the slug of the project on the server.
	Project string
	// Key is the API key.
	Key string
	// Version is the build the server must match. Zero means version.Get.
	Version version.Info
	// Timeout bounds each request. Zero means 30s.
	Timeout time.Duration
	// HTTPClient makes the requests; its redirect policy and cookie jar are not
	// used. Nil means a client with the default transport.
	HTTPClient *http.Client
	// LoopScope limits what may be created, as a loop session's service does:
	// the server, which cannot see the session, sets no limit.
	LoopScope *service.LoopScope
	// PollInterval is the wait between reads of a running card job. Zero means
	// one second.
	PollInterval time.Duration
	// OnStillQueued, when set, is called once for a waited-for card job that is
	// still queued after QueuedPatience.
	OnStillQueued func(job int64)
	// QueuedPatience is that wait. Zero means 15s.
	QueuedPatience time.Duration
}

// Client is one project on a server.
type Client struct {
	// base is the server's address, without a trailing slash.
	base string
	// root is the path every request's is below.
	root    string
	project string
	words   wording
	// authorize and redact hold the key, so that printing a Client cannot show it.
	authorize func(http.Header)
	redact    func(string) string
	version   version.Info
	timeout   time.Duration
	poll      time.Duration
	patience  time.Duration
	onQueued  func(job int64)
	http      *http.Client
	loopScope *service.LoopScope
	// implicit sends the reads of hidden one-off rows to the /work routes.
	implicit bool
}

// wording is how errors name what the person has to check.
type wording struct {
	// url is the setting or flag that gave the server's address.
	url string
	// key is what holds the API key.
	key string
	// forbidden is what to do about a refused request.
	forbidden string
}

var projectWording = wording{
	url:       "remote.url",
	key:       "the variable named by remote.key_env",
	forbidden: "ask a server administrator for the access the key's principal lacks",
}

// New returns the client of a project. It returns an error wrapping
// domain.ErrInvalid for options it cannot make requests with; no error repeats
// the key or the URL.
func New(o Options) (*Client, error) {
	c, err := newTransport(o)
	if err != nil {
		return nil, err
	}
	if !isSegment(o.Project) {
		return nil, fmt.Errorf("%w: a project slug is needed", domain.ErrInvalid)
	}
	c.project = o.Project
	c.root = "/v1/projects/" + url.PathEscape(o.Project)
	return c, nil
}

// newTransport is New without the project.
func newTransport(o Options) (*Client, error) {
	base, err := baseURL(o.URL)
	if err != nil {
		return nil, err
	}
	key := o.Key
	if key == "" || strings.IndexFunc(key, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return nil, fmt.Errorf("%w: the API key is empty or holds spaces or control characters", domain.ErrInvalid)
	}
	if o.Timeout < 0 || o.PollInterval < 0 || o.QueuedPatience < 0 {
		return nil, fmt.Errorf("%w: the timeout, the poll interval and the queued patience must not be negative", domain.ErrInvalid)
	}
	c := &Client{
		base:      base,
		words:     projectWording,
		authorize: func(h http.Header) { h.Set("Authorization", "Bearer "+key) },
		redact:    func(s string) string { return strings.ReplaceAll(s, key, "[redacted]") },
		version:   o.Version,
		timeout:   o.Timeout,
		poll:      o.PollInterval,
		patience:  o.QueuedPatience,
		onQueued:  o.OnStillQueued,
		loopScope: o.LoopScope,
	}
	if c.version == (version.Info{}) {
		c.version = version.Get()
	}
	if c.timeout == 0 {
		c.timeout = defaultTimeout
	}
	if c.poll == 0 {
		c.poll = defaultPollInterval
	}
	if c.patience == 0 {
		c.patience = defaultQueuedPatience
	}
	hc := http.Client{}
	if o.HTTPClient != nil {
		hc = *o.HTTPClient
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	hc.Jar = nil
	c.http = &hc
	return c, nil
}

// baseURL is the address requests are made under and approvals are kept for.
func baseURL(raw string) (string, error) {
	if err := config.CheckRemoteURL(raw); err != nil {
		return "", fmt.Errorf("%w: the server URL %w", domain.ErrInvalid, err)
	}
	u, err := url.Parse(raw)
	// The parser's error is dropped, as it quotes the URL.
	if err != nil {
		return "", fmt.Errorf("%w: the server URL cannot be parsed", domain.ErrInvalid)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// WithImplicit returns a client that, as Service.WithImplicit, sees the hidden
// initiative and milestone of a one-off task.
func (c *Client) WithImplicit() *Client {
	out := *c
	out.implicit = true
	return &out
}
