// Package vertex embeds text with Google's Vertex AI.
package vertex

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"time"

	"cloud.google.com/go/auth"
	"golang.org/x/sync/errgroup"
	"google.golang.org/genai"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/embed"
)

const (
	maxConcurrent = 4
	// The model returns unit vectors at this length only.
	fullDimensions = 3072
)

// Config describes a Vertex AI embedding client.
type Config struct {
	Project    string
	Location   string
	Model      string
	Dimensions int
	// Logger may be nil to discard.
	Logger *slog.Logger
}

// Option overrides how a Client reaches Vertex AI. Options are for tests only.
type Option func(*Client)

// WithBaseURL sends requests to url instead of the region's endpoint.
func WithBaseURL(url string) Option {
	return func(c *Client) { c.baseURL = url }
}

// WithHTTPClient sends requests with client, which also turns off the
// detection of Application Default Credentials.
func WithHTTPClient(client *http.Client) Option {
	return func(c *Client) { c.httpClient = client }
}

// WithCredentials authenticates with creds instead of Application Default
// Credentials.
func WithCredentials(creds *auth.Credentials) Option {
	return func(c *Client) { c.credentials = creds }
}

// WithSleep waits between retries with sleep, which returns early with the
// context's error when ctx ends.
func WithSleep(sleep func(ctx context.Context, d time.Duration) error) Option {
	return func(c *Client) { c.sleep = sleep }
}

// Client calls Vertex AI's embedding API.
type Client struct {
	cfg         Config
	log         *slog.Logger
	baseURL     string
	httpClient  *http.Client
	credentials *auth.Credentials
	sleep       func(context.Context, time.Duration) error

	// lock guards client. It is a channel so that waiting for it ends with the
	// caller's context.
	lock   chan struct{}
	client *genai.Client
}

var _ embed.Embedder = (*Client)(nil)

// New returns a client for cfg. It does not look up credentials or use the
// network.
func New(cfg Config, opts ...Option) *Client {
	c := &Client{cfg: cfg, log: cfg.Logger, sleep: sleep, lock: make(chan struct{}, 1)}
	if c.log == nil {
		c.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// FromConfig returns a client for the configured Vertex AI settings.
func FromConfig(c config.EmbeddingsConfig, log *slog.Logger, opts ...Option) *Client {
	return New(Config{
		Project:    c.Vertex.Project,
		Location:   c.Vertex.Location,
		Model:      c.Vertex.Model,
		Dimensions: c.Vertex.Dimensions,
		Logger:     log,
	}, opts...)
}

// Model identifies the vector space of stored embeddings. The project and
// location do not change the vectors, so they are not part of it.
func (c *Client) Model() string {
	return fmt.Sprintf("vertex/%s dimensions=%d", c.cfg.Model, c.cfg.Dimensions)
}

// Embed embeds each text in a request of its own, a few at a time, retrying
// temporary failures. Failures wrap embed.ErrUnavailable and leave out the
// SDK's error text, which hosted clients must not see; it is logged instead.
func (c *Client) Embed(ctx context.Context, purpose embed.Purpose, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	vectors, err := c.embed(ctx, purpose, texts)
	var f *failure
	if errors.As(err, &f) {
		c.log.Warn("embedding with Vertex AI failed", "error", f.cause)
	}
	return vectors, err
}

func (c *Client) embed(ctx context.Context, purpose embed.Purpose, texts []string) ([][]float32, error) {
	var taskType string
	switch purpose {
	case embed.Document:
		taskType = "RETRIEVAL_DOCUMENT"
	case embed.Query:
		taskType = "RETRIEVAL_QUERY"
	default:
		err := fmt.Errorf("unknown embedding purpose %d", purpose)
		return nil, fail(ctx, err.Error(), err)
	}
	client, err := c.session(ctx)
	if err != nil {
		return nil, err
	}
	vectors := make([][]float32, len(texts))
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(maxConcurrent)
	for i, text := range texts {
		group.Go(func() error {
			if err := groupCtx.Err(); err != nil {
				return fail(ctx, msgUnreachable, err)
			}
			resp, err := c.request(groupCtx, client, text, taskType)
			if err != nil {
				return fail(ctx, requestMessage(err), err)
			}
			vectors[i], err = c.vector(resp)
			if err != nil {
				return fail(ctx, "unexpected response from Vertex AI: "+err.Error(), err)
			}
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	return vectors, nil
}

// CheckCredentials gets a token as Embed does, without embedding anything. Its
// error holds the cause, so it is for local output only.
func (c *Client) CheckCredentials(ctx context.Context) error {
	_, err := c.session(ctx)
	var f *failure
	if errors.As(err, &f) {
		return fmt.Errorf("%w: vertex: %s: %w", embed.ErrUnavailable, f.message, f.cause)
	}
	return err
}

// session returns the SDK client once it can get a token.
func (c *Client) session(ctx context.Context) (*genai.Client, error) {
	client, err := c.connect(ctx)
	if err == nil {
		err = authorize(ctx, client)
	}
	if err != nil {
		return nil, fail(ctx, credentialsMessage(ctx, err), err)
	}
	return client, nil
}

// authorize gets a token before any request, because a failure to get one
// during a request cannot be told apart from a network failure.
func authorize(ctx context.Context, client *genai.Client) error {
	creds := client.ClientConfig().Credentials
	if creds == nil {
		return nil
	}
	_, err := creds.Token(ctx)
	return err
}

// connect returns the SDK client, creating it on first use. A failure is not
// kept, so that credentials set up later are found.
func (c *Client) connect(ctx context.Context) (*genai.Client, error) {
	select {
	case c.lock <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-c.lock }()
	if c.client != nil {
		return c.client, nil
	}
	client, err := genai.NewClient(ctx, &genai.ClientConfig{
		Backend:     genai.BackendVertexAI,
		Project:     c.cfg.Project,
		Location:    c.cfg.Location,
		Credentials: c.credentials,
		HTTPClient:  c.httpClient,
		HTTPOptions: genai.HTTPOptions{BaseURL: c.baseURL},
	})
	if err != nil {
		return nil, err
	}
	c.client = client
	return client, nil
}

// requestConfig builds a new value for each request, because the SDK writes to
// it.
func (c *Client) requestConfig(taskType string) *genai.EmbedContentConfig {
	return &genai.EmbedContentConfig{
		TaskType:             taskType,
		OutputDimensionality: genai.Ptr(int32(c.cfg.Dimensions)),
		// Google truncates long input by default. The SDK's AutoTruncate field
		// is omitted when false, so it cannot turn that off.
		HTTPOptions: &genai.HTTPOptions{ExtraBody: map[string]any{
			"embedContentConfig": map[string]any{"autoTruncate": false},
		}},
	}
}

func (c *Client) vector(resp *genai.EmbedContentResponse) ([]float32, error) {
	if len(resp.Embeddings) != 1 || resp.Embeddings[0] == nil {
		return nil, fmt.Errorf("got %d embeddings for 1 text", len(resp.Embeddings))
	}
	v := resp.Embeddings[0].Values
	if len(v) != c.cfg.Dimensions {
		return nil, fmt.Errorf("got an embedding of %d values, expected %d", len(v), c.cfg.Dimensions)
	}
	if c.cfg.Dimensions < fullDimensions {
		normalize(v)
	}
	return v, nil
}

// normalize scales v to unit length, leaving a zero vector as it is.
func normalize(v []float32) {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 {
		return
	}
	length := math.Sqrt(sum)
	for i, x := range v {
		v[i] = float32(float64(x) / length)
	}
}
