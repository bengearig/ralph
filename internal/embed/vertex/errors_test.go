package vertex

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cloud.google.com/go/auth"

	"github.com/bengearig/ralph/internal/embed"
)

func message(msg string) string {
	return "embedding provider unavailable: vertex: " + msg + "; the log has the details"
}

type sleeps struct {
	mu     sync.Mutex
	delays []time.Duration
}

func (s *sleeps) sleep(ctx context.Context, d time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delays = append(s.delays, d)
	return ctx.Err()
}

func (s *sleeps) got() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.delays)
}

func reply(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func apiError(status int, details string) string {
	return `{"error":{"code":` + strconv.Itoa(status) + `,"message":"refused","details":[` + details + `]}}`
}

func retryInfo(delay string) string {
	return `{"@type":"type.googleapis.com/google.rpc.ErrorInfo","retryDelay":"99s"},` +
		`{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"` + delay + `"}`
}

// failing answers the first `failures` requests with status and details, and
// later ones with a vector.
func failing(requests *atomic.Int32, failures int, status int, details string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if int(requests.Add(1)) <= failures {
			reply(w, status, apiError(status, details))
			return
		}
		respond(w, make([]float32, 128)...)
	}
}

func TestRetry(t *testing.T) {
	t.Parallel()
	backoff := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}
	for name, tc := range map[string]struct {
		failures int
		status   int
		details  string
		delays   []time.Duration
		message  string
	}{
		"429 with RetryInfo":        {1, 429, retryInfo("17s"), []time.Duration{17 * time.Second}, ""},
		"fractional delay":          {1, 429, retryInfo("1.5s"), []time.Duration{1500 * time.Millisecond}, ""},
		"unreadable delay":          {1, 429, retryInfo("soon"), backoff[:1], ""},
		"negative delay":            {1, 429, retryInfo("-5s"), backoff[:1], ""},
		"500":                       {1, 500, "", backoff[:1], ""},
		"502":                       {1, 502, "", backoff[:1], ""},
		"504":                       {1, 504, "", backoff[:1], ""},
		"last retry succeeds":       {3, 503, "", backoff, ""},
		"503 past the last retry":   {4, 503, "", backoff, msgUnavailable},
		"429 past the last retry":   {4, 429, "", backoff, msgQuota},
		"400":                       {1, 400, retryInfo("1s"), nil, msgRejected},
		"401":                       {1, 401, "", nil, msgDenied},
		"403":                       {1, 403, "", nil, msgDenied},
		"404":                       {1, 404, "", nil, msgNoModel},
		"501":                       {1, 501, "", nil, msgUnavailable},
		"another client error code": {1, 409, "", nil, msgUnreachable},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var requests atomic.Int32
			var waits sleeps
			c := client(t, 128, failing(&requests, tc.failures, tc.status, tc.details), WithSleep(waits.sleep))
			got, err := c.Embed(t.Context(), embed.Document, []string{"a"})
			if tc.message == "" {
				if err != nil || len(got) != 1 {
					t.Fatalf("Embed = %d vectors, %v", len(got), err)
				}
			} else if got != nil || !errors.Is(err, embed.ErrUnavailable) || err.Error() != message(tc.message) {
				t.Fatalf("Embed = %v, %v", got, err)
			}
			if delays := waits.got(); !slices.Equal(delays, tc.delays) {
				t.Errorf("waited %v, want %v", delays, tc.delays)
			}
			if n := int(requests.Load()); n != len(tc.delays)+1 {
				t.Errorf("requests = %d, want %d", n, len(tc.delays)+1)
			}
		})
	}
}

func TestRetryDeadlineAndCancellation(t *testing.T) {
	t.Parallel()
	t.Run("delay beyond the deadline", func(t *testing.T) {
		t.Parallel()
		var requests atomic.Int32
		var waits sleeps
		c := client(t, 128, failing(&requests, 1, 429, retryInfo("7200s")), WithSleep(waits.sleep))
		ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
		defer cancel()
		_, err := c.Embed(ctx, embed.Document, []string{"a"})
		if err == nil || err.Error() != message(msgQuota) {
			t.Errorf("err = %v", err)
		}
		if delays := waits.got(); len(delays) != 0 || requests.Load() != 1 {
			t.Errorf("waited %v over %d requests", delays, requests.Load())
		}
	})
	t.Run("cancelled while waiting", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var requests atomic.Int32
		c := client(t, 128, failing(&requests, 1, 429, ""), WithSleep(func(ctx context.Context, _ time.Duration) error {
			cancel()
			return ctx.Err()
		}))
		_, err := c.Embed(ctx, embed.Document, []string{"a"})
		if !errors.Is(err, context.Canceled) || !errors.Is(err, embed.ErrUnavailable) {
			t.Fatalf("err = %v", err)
		}
		if err.Error() != message(msgQuota+": context canceled") || requests.Load() != 1 {
			t.Errorf("err = %q after %d requests", err, requests.Load())
		}
	})
	t.Run("another failure ends the wait", func(t *testing.T) {
		t.Parallel()
		waiting := make(chan struct{})
		c := client(t, 128, func(w http.ResponseWriter, r *http.Request) {
			if decode(t, r).text() == "busy" {
				reply(w, 429, "")
				return
			}
			select {
			case <-waiting:
				reply(w, 400, "")
			case <-r.Context().Done():
			}
		}, WithSleep(func(ctx context.Context, _ time.Duration) error {
			close(waiting)
			return sleep(ctx, backstop)
		}))
		ctx, cancel := context.WithTimeout(t.Context(), 2*backstop)
		defer cancel()
		_, err := c.Embed(ctx, embed.Document, []string{"busy", "bad"})
		if err == nil || err.Error() != message(msgRejected) {
			t.Errorf("err = %v", err)
		}
	})
}

func TestSleep(t *testing.T) {
	t.Parallel()
	if err := sleep(t.Context(), time.Millisecond); err != nil {
		t.Errorf("sleep = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := sleep(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Errorf("sleep = %v", err)
	}
}

type tokenError struct{ err error }

func (e tokenError) Token(context.Context) (*auth.Token, error) { return nil, e.err }

func TestTokenFailures(t *testing.T) {
	t.Parallel()
	refused := func(status int) error {
		return &auth.Error{Response: &http.Response{StatusCode: status}, Body: []byte("refused")}
	}
	for name, tc := range map[string]struct {
		err     error
		message string
	}{
		"refused":                 {refused(400), msgCredentials},
		"unusable":                {errors.New("no service account"), msgCredentials},
		"token server error":      {refused(503), msgUnreachable},
		"token server unreadable": {&url.Error{Op: "Post", URL: "http://token", Err: io.EOF}, msgUnreachable},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := client(t, 128, func(_ http.ResponseWriter, r *http.Request) { t.Errorf("request to %s", r.URL.Path) },
				WithCredentials(auth.NewCredentials(&auth.CredentialsOptions{TokenProvider: tokenError{tc.err}})))
			_, err := c.Embed(t.Context(), embed.Document, []string{"a"})
			if !errors.Is(err, embed.ErrUnavailable) || err.Error() != message(tc.message) {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestEmbedDroppedConnection(t *testing.T) {
	t.Parallel()
	c := client(t, 128, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	_, err := c.Embed(t.Context(), embed.Document, []string{"a"})
	if !errors.Is(err, embed.ErrUnavailable) || err.Error() != message(msgUnreachable) {
		t.Errorf("err = %v", err)
	}
}

func TestEmbedLogsTheCause(t *testing.T) {
	t.Parallel()
	const (
		secret = "denied for projects/test-project to bot@test-project.iam.gserviceaccount.com"
		input  = "private input text"
	)
	var log bytes.Buffer
	cfg := testConfig(128)
	cfg.Logger = slog.New(slog.NewTextHandler(&log, nil))
	srv := server(t, func(w http.ResponseWriter, _ *http.Request) {
		reply(w, 403, `{"error":{"code":403,"message":"`+secret+`","status":"PERMISSION_DENIED"}}`)
	})
	c := New(cfg, WithBaseURL(srv.URL), WithCredentials(fakeCredentials()))
	_, err := c.Embed(t.Context(), embed.Document, slices.Repeat([]string{input}, 10))
	if err == nil || err.Error() != message(msgDenied) {
		t.Fatalf("err = %v", err)
	}
	got := log.String()
	if !strings.Contains(got, secret) || !strings.Contains(got, "level=WARN") {
		t.Errorf("log = %q", got)
	}
	if n := strings.Count(got, "\n"); n != 1 {
		t.Errorf("log has %d records, want 1: %q", n, got)
	}
	if strings.Contains(got, input) {
		t.Errorf("log %q holds the input", got)
	}
}
