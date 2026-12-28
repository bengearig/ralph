package vertex

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cloud.google.com/go/auth"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/embed"
)

// backstop bounds waits that only a broken client would exhaust.
const backstop = 30 * time.Second

type staticToken struct{}

func (staticToken) Token(context.Context) (*auth.Token, error) {
	return &auth.Token{Value: "fake-token", Type: "Bearer"}, nil
}

func fakeCredentials() *auth.Credentials {
	return auth.NewCredentials(&auth.CredentialsOptions{TokenProvider: staticToken{}})
}

type request struct {
	Content struct {
		Parts []struct {
			Text string `json:"text"`
		} `json:"parts"`
		Role string `json:"role"`
	} `json:"content"`
	Config map[string]any `json:"embedContentConfig"`
}

func (r request) text() string {
	if len(r.Content.Parts) != 1 {
		return ""
	}
	return r.Content.Parts[0].Text
}

func decode(t *testing.T, r *http.Request) request {
	t.Helper()
	var req request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		t.Error(err)
	}
	// The server only notices a closed connection once the body is read.
	_, _ = io.Copy(io.Discard, r.Body)
	return req
}

func respond(w http.ResponseWriter, values ...float32) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"embedding": map[string]any{"values": values}})
}

func server(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func testConfig(dimensions int) Config {
	return Config{Project: "test-project", Location: "test-location1", Model: "gemini-embedding-001", Dimensions: dimensions}
}

func client(t *testing.T, dimensions int, h http.HandlerFunc, opts ...Option) *Client {
	t.Helper()
	opts = append([]Option{WithBaseURL(server(t, h).URL), WithCredentials(fakeCredentials())}, opts...)
	return New(testConfig(dimensions), opts...)
}

func TestRequest(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		purpose  embed.Purpose
		taskType string
	}{
		"document": {embed.Document, "RETRIEVAL_DOCUMENT"},
		"query":    {embed.Query, "RETRIEVAL_QUERY"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var requests atomic.Int32
			c := client(t, 128, func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				const path = "/v1beta1/projects/test-project/locations/test-location1/publishers/google/models/gemini-embedding-001:embedContent"
				if r.Method != http.MethodPost || r.URL.Path != path {
					t.Errorf("request = %s %s", r.Method, r.URL.Path)
				}
				if got := r.Header.Get("Authorization"); got != "Bearer fake-token" {
					t.Errorf("Authorization = %q", got)
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				want := map[string]any{
					"content": map[string]any{"role": "user", "parts": []any{map[string]any{"text": "hello"}}},
					"embedContentConfig": map[string]any{
						"taskType":             tc.taskType,
						"outputDimensionality": float64(128),
						"autoTruncate":         false,
					},
				}
				if !reflect.DeepEqual(body, want) {
					t.Errorf("body = %v, want %v", body, want)
				}
				respond(w, make([]float32, 128)...)
			})
			if _, err := c.Embed(t.Context(), tc.purpose, []string{"hello"}); err != nil {
				t.Fatal(err)
			}
			if requests.Load() != 1 {
				t.Errorf("requests = %d, want 1", requests.Load())
			}
		})
	}
}

type arrival struct {
	text    string
	release chan struct{}
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(backstop):
		t.Fatal("timed out")
		var zero T
		return zero
	}
}

func TestEmbedKeepsOrderAndBoundsConcurrency(t *testing.T) {
	t.Parallel()
	const total = 10
	arrivals := make(chan arrival, total)
	var inFlight, peak atomic.Int32
	c := client(t, fullDimensions, func(w http.ResponseWriter, r *http.Request) {
		req := decode(t, r)
		n := inFlight.Add(1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		a := arrival{text: req.text(), release: make(chan struct{})}
		arrivals <- a
		select {
		case <-a.release:
		case <-r.Context().Done():
			return
		}
		index, err := strconv.Atoi(a.text)
		if err != nil {
			t.Error(err)
		}
		values := make([]float32, fullDimensions)
		values[0] = float32(index)
		inFlight.Add(-1)
		respond(w, values...)
	})

	texts := make([]string, total)
	for i := range texts {
		texts[i] = strconv.Itoa(i)
	}
	type result struct {
		vectors [][]float32
		err     error
	}
	done := make(chan result, 1)
	go func() {
		vectors, err := c.Embed(t.Context(), embed.Document, texts)
		done <- result{vectors, err}
	}()

	var held []arrival
	for range maxConcurrent {
		held = append(held, receive(t, arrivals))
	}
	select {
	case a := <-arrivals:
		t.Fatalf("request %q sent while %d were in flight", a.text, maxConcurrent)
	case <-time.After(100 * time.Millisecond):
	}
	// Releasing the newest first makes requests complete out of input order.
	unsent := total - len(held)
	for len(held) > 0 {
		close(held[len(held)-1].release)
		held = held[:len(held)-1]
		if unsent > 0 {
			held = append(held, receive(t, arrivals))
			unsent--
		}
	}

	got := receive(t, done)
	if got.err != nil {
		t.Fatal(got.err)
	}
	if len(got.vectors) != total {
		t.Fatalf("vectors = %d, want %d", len(got.vectors), total)
	}
	for i, v := range got.vectors {
		if v[0] != float32(i) {
			t.Errorf("vector %d holds %v", i, v[0])
		}
	}
	if peak.Load() != maxConcurrent {
		t.Errorf("peak requests in flight = %d, want %d", peak.Load(), maxConcurrent)
	}
}

func TestEmbedVectors(t *testing.T) {
	t.Parallel()
	leading := func(n int, values ...float32) []float32 {
		v := make([]float32, n)
		copy(v, values)
		return v
	}
	for name, tc := range map[string]struct {
		dimensions int
		served     []float32
		want       []float32
	}{
		"shortened":   {128, leading(128, 3, 4), leading(128, 0.6, 0.8)},
		"just short":  {3071, leading(3071, 0, -2), leading(3071, 0, -1)},
		"zero":        {128, leading(128), leading(128)},
		"full length": {fullDimensions, leading(fullDimensions, 3, 4), leading(fullDimensions, 3, 4)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := client(t, tc.dimensions, func(w http.ResponseWriter, _ *http.Request) { respond(w, tc.served...) })
			got, err := c.Embed(t.Context(), embed.Document, []string{"a"})
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || len(got[0]) != tc.dimensions {
				t.Fatalf("got %d vectors", len(got))
			}
			for i, x := range got[0] {
				if math.Abs(float64(x-tc.want[i])) > 1e-6 {
					t.Fatalf("value %d = %v, want %v", i, x, tc.want[i])
				}
			}
		})
	}
}

func TestEmbedErrors(t *testing.T) {
	t.Parallel()
	const secret = "test-project service-account@example.com"
	body := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		}
	}
	for name, tc := range map[string]struct {
		handler  http.HandlerFunc
		contains string
	}{
		"not json":     {body(http.StatusOK, secret), "could not reach Vertex AI"},
		"no embedding": {body(http.StatusOK, `{}`), "got 0 embeddings"},
		"too short":    {body(http.StatusOK, `{"embedding":{"values":[1]}}`), "1 values, expected 128"},
		"too long": {
			func(w http.ResponseWriter, _ *http.Request) { respond(w, make([]float32, 129)...) },
			"129 values, expected 128",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var requests atomic.Int32
			c := client(t, 128, func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				tc.handler(w, r)
			})
			got, err := c.Embed(t.Context(), embed.Document, []string{"a"})
			if got != nil || !errors.Is(err, embed.ErrUnavailable) {
				t.Fatalf("Embed = %v, %v", got, err)
			}
			if !strings.Contains(err.Error(), tc.contains) || strings.Contains(err.Error(), secret) {
				t.Errorf("error = %q", err)
			}
			if requests.Load() != 1 {
				t.Errorf("requests = %d, want 1", requests.Load())
			}
		})
	}
}

func TestEmbedFirstErrorCancelsTheRest(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	c := client(t, 128, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if decode(t, r).text() == "bad" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		<-r.Context().Done()
	})
	ctx, cancel := context.WithTimeout(t.Context(), backstop)
	defer cancel()
	texts := append([]string{"bad"}, slices.Repeat([]string{"ok"}, 20)...)
	got, err := c.Embed(ctx, embed.Document, texts)
	if got != nil || !errors.Is(err, embed.ErrUnavailable) || errors.Is(err, context.Canceled) {
		t.Fatalf("Embed = %v, %v", got, err)
	}
	if ctx.Err() != nil {
		t.Fatal("the other requests were not cancelled")
	}
	if n := requests.Load(); n > maxConcurrent {
		t.Errorf("requests = %d, want at most %d", n, maxConcurrent)
	}
}

func TestEmbedContextBoundsRequests(t *testing.T) {
	t.Parallel()
	t.Run("cancelled", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		c := client(t, 128, func(_ http.ResponseWriter, r *http.Request) {
			decode(t, r)
			cancel()
			<-r.Context().Done()
		})
		_, err := c.Embed(ctx, embed.Document, slices.Repeat([]string{"a"}, 10))
		if !errors.Is(err, context.Canceled) || !errors.Is(err, embed.ErrUnavailable) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("deadline", func(t *testing.T) {
		t.Parallel()
		c := client(t, 128, func(_ http.ResponseWriter, r *http.Request) {
			decode(t, r)
			<-r.Context().Done()
		})
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		_, err := c.Embed(ctx, embed.Query, []string{"a"})
		if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, embed.ErrUnavailable) {
			t.Errorf("err = %v", err)
		}
		if strings.Contains(err.Error(), "http") {
			t.Errorf("error %q holds the URL", err)
		}
	})
	t.Run("while another call creates the client", func(t *testing.T) {
		t.Parallel()
		c := New(testConfig(128))
		c.lock <- struct{}{}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := c.Embed(ctx, embed.Query, []string{"a"})
		if !errors.Is(err, context.Canceled) || !errors.Is(err, embed.ErrUnavailable) {
			t.Errorf("err = %v", err)
		}
	})
}

func TestEmbedConcurrentFirstUse(t *testing.T) {
	t.Parallel()
	c := client(t, 128, func(w http.ResponseWriter, _ *http.Request) { respond(w, make([]float32, 128)...) })
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := c.Embed(t.Context(), embed.Document, []string{"a", "b"}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}

func TestEmbedNothingAndUnknownPurpose(t *testing.T) {
	t.Parallel()
	c := client(t, 128, func(_ http.ResponseWriter, r *http.Request) { t.Errorf("request to %s", r.URL.Path) })
	if got, err := c.Embed(t.Context(), embed.Document, nil); got != nil || err != nil {
		t.Errorf("Embed(nil) = %v, %v", got, err)
	}
	got, err := c.Embed(t.Context(), embed.Purpose(99), []string{"a"})
	if got != nil || !errors.Is(err, embed.ErrUnavailable) {
		t.Errorf("Embed(unknown purpose) = %v, %v", got, err)
	}
}

func TestAPIKeyFromEnvironmentIsNotSent(t *testing.T) { // allow-serial: sets environment variables
	t.Setenv("GOOGLE_API_KEY", "env-google-key")
	t.Setenv("GEMINI_API_KEY", "env-gemini-key")
	srv := server(t, func(w http.ResponseWriter, r *http.Request) {
		if key, ok := r.Header["X-Goog-Api-Key"]; ok {
			t.Errorf("x-goog-api-key = %q", key)
		}
		if r.URL.RawQuery != "" {
			t.Errorf("query = %q", r.URL.RawQuery)
		}
		if !strings.Contains(r.URL.Path, "/projects/test-project/locations/test-location1/") {
			t.Errorf("path = %s", r.URL.Path)
		}
		respond(w, make([]float32, 128)...)
	})
	for name, opt := range map[string]Option{
		"credentials": WithCredentials(fakeCredentials()),
		"http client": WithHTTPClient(srv.Client()),
	} {
		c := New(testConfig(128), WithBaseURL(srv.URL), opt)
		if _, err := c.Embed(t.Context(), embed.Document, []string{"a"}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// serviceAccount returns a credentials file whose tokens come from tokenURL.
func serviceAccount(t *testing.T, tokenURL string) []byte {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	file, err := json.Marshal(map[string]string{
		"type":         "service_account",
		"client_email": "fake@test-project.iam.gserviceaccount.com",
		"private_key":  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		"token_uri":    tokenURL,
	})
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func TestApplicationDefaultCredentials(t *testing.T) { // allow-serial: sets environment variables
	path := filepath.Join(t.TempDir(), "credentials.json")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", path)
	var revoked atomic.Bool
	srv := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			w.Header().Set("Content-Type", "application/json")
			if revoked.Load() {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
				return
			}
			_, _ = io.WriteString(w, `{"access_token":"adc-token","token_type":"Bearer","expires_in":3600}`)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer adc-token" {
			t.Errorf("Authorization = %q", got)
		}
		respond(w, make([]float32, 128)...)
	})

	c := New(testConfig(128), WithBaseURL(srv.URL))
	if want := "vertex/gemini-embedding-001 dimensions=128"; c.Model() != want {
		t.Errorf("Model = %q, want %q", c.Model(), want)
	}
	_, err := c.Embed(t.Context(), embed.Document, []string{"a"})
	if !errors.Is(err, embed.ErrUnavailable) {
		t.Fatalf("without credentials: err = %v", err)
	}
	if err.Error() != message(msgCredentials) {
		t.Errorf("without credentials: err = %q", err)
	}

	if err := os.WriteFile(path, serviceAccount(t, srv.URL+"/token"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Embed(t.Context(), embed.Document, []string{"a"}); err != nil {
		t.Fatalf("after credentials appear: %v", err)
	}

	revoked.Store(true)
	// A new client, as the other one holds a token that is still valid.
	_, err = New(testConfig(128), WithBaseURL(srv.URL)).Embed(t.Context(), embed.Document, []string{"a"})
	if err == nil || err.Error() != message(msgCredentials) {
		t.Errorf("with a revoked key: err = %v", err)
	}
}

func TestFromConfig(t *testing.T) {
	t.Parallel()
	l, err := config.Load(config.Sources{})
	if err != nil {
		t.Fatal(err)
	}
	settings := l.Config.Embeddings
	settings.Vertex.Project, settings.Vertex.Location = "test-project", "test-location1"
	c := FromConfig(settings, nil)
	want := Config{Project: "test-project", Location: "test-location1", Model: "gemini-embedding-001", Dimensions: 768}
	if c.cfg != want {
		t.Errorf("cfg = %+v, want %+v", c.cfg, want)
	}
	if c.log == nil {
		t.Error("a nil logger should discard")
	}
	if got := c.Model(); got != "vertex/gemini-embedding-001 dimensions=768" {
		t.Errorf("Model = %q", got)
	}
}

type brokenToken struct{ err error }

func (b brokenToken) Token(context.Context) (*auth.Token, error) { return nil, b.err }

func TestDoctorCheckCredentials(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	count := func(http.ResponseWriter, *http.Request) { requests.Add(1) }
	if err := client(t, 128, count).CheckCredentials(t.Context()); err != nil {
		t.Errorf("working credentials: %v", err)
	}

	for name, c := range map[string]struct {
		err  error
		says string
	}{
		"refused":     {errors.New("token refused"), msgCredentials},
		"unreachable": {&url.Error{Op: "Post", URL: "https://token.invalid", Err: errors.New("no route")}, msgUnreachable},
	} {
		broken := auth.NewCredentials(&auth.CredentialsOptions{TokenProvider: brokenToken{c.err}})
		err := client(t, 128, count, WithCredentials(broken)).CheckCredentials(t.Context())
		if !errors.Is(err, embed.ErrUnavailable) || !errors.Is(err, c.err) ||
			!strings.Contains(err.Error(), c.says) || !strings.Contains(err.Error(), c.err.Error()) {
			t.Errorf("%s: err = %v", name, err)
		}
	}

	if got := requests.Load(); got != 0 {
		t.Errorf("requests = %d, want none", got)
	}
}
