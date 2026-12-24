// Package vertex embeds text with Google's Vertex AI.
package vertex

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"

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

// Client calls Vertex AI's embedding API.
type Client struct {
	cfg         Config
	log         *slog.Logger
	baseURL     string
	httpClient  *http.Client
	credentials *auth.Credentials

	// lock guards client. It is a channel so that waiting for it ends with the
	// caller's context.
	lock   chan struct{}
	client *genai.Client
}

var _ embed.Embedder = (*Client)(nil)

// New returns a client for cfg. It does not look up credentials or use the
// network.
func New(cfg Config, opts ...Option) *Client {
	c := &Client{cfg: cfg, log: cfg.Logger, lock: make(chan struct{}, 1)}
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

// Embed embeds each text in a request of its own, a few at a time. Failures
// wrap embed.ErrUnavailable and leave out the SDK's error text, which hosted
// clients must not see.
func (c *Client) Embed(ctx context.Context, purpose embed.Purpose, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	var taskType string
	switch purpose {
	case embed.Document:
		taskType = "RETRIEVAL_DOCUMENT"
	case embed.Query:
		taskType = "RETRIEVAL_QUERY"
	default:
		return nil, fmt.Errorf("%w: vertex: unknown embedding purpose %d", embed.ErrUnavailable, purpose)
	}
	client, err := c.connect(ctx)
	if err != nil {
		return nil, failure(ctx, "could not create the client")
	}
	vectors := make([][]float32, len(texts))
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(maxConcurrent)
	for i, text := range texts {
		group.Go(func() error {
			if groupCtx.Err() != nil {
				return failure(ctx, "request not sent")
			}
			resp, err := client.Models.EmbedContent(groupCtx, c.cfg.Model, genai.Text(text), c.requestConfig(taskType))
			if err != nil {
				return failure(ctx, "request failed")
			}
			vectors[i], err = c.vector(resp)
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	return vectors, nil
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
		return nil, fmt.Errorf("%w: vertex: got %d embeddings for 1 text", embed.ErrUnavailable, len(resp.Embeddings))
	}
	v := resp.Embeddings[0].Values
	if len(v) != c.cfg.Dimensions {
		return nil, fmt.Errorf("%w: vertex: got an embedding of %d values, expected %d",
			embed.ErrUnavailable, len(v), c.cfg.Dimensions)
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

// failure wraps embed.ErrUnavailable and, when ctx has ended, its error.
func failure(ctx context.Context, what string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: vertex: %s: %w", embed.ErrUnavailable, what, err)
	}
	return fmt.Errorf("%w: vertex: %s", embed.ErrUnavailable, what)
}
