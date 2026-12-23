package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const testMaxBody = 64

type payload struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

func healthy(context.Context) error { return nil }

func testOptions(log io.Writer) Options {
	return Options{
		Logger:       slog.New(slog.NewJSONHandler(log, nil)),
		MaxBodyBytes: testMaxBody,
		Healthy:      healthy,
		Identity:     stubIdentity{},
	}
}

// testHandler is the API with routes that exercise the helpers and middleware.
func testHandler(opts Options) http.Handler {
	s := newServer(opts)
	s.mux.HandleFunc("POST /test/decode", func(w http.ResponseWriter, r *http.Request) {
		var p payload
		if decodeJSON(w, r, &p) {
			s.writeJSON(w, r, http.StatusOK, p)
		}
	})
	s.mux.HandleFunc("GET /test/panic", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("ETag", `"stale"`)
		panic("boom")
	})
	s.mux.HandleFunc("GET /test/panic-late", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "partial")
		panic("boom")
	})
	s.mux.HandleFunc("GET /test/abort", func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	})
	s.mux.HandleFunc("GET /test/silent", func(http.ResponseWriter, *http.Request) {})
	s.mux.HandleFunc("GET /test/unencodable", func(w http.ResponseWriter, r *http.Request) {
		s.writeJSON(w, r, http.StatusOK, func() {})
	})
	return s.handler()
}

func serve(t *testing.T, h http.Handler, method, target, contentType, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequestWithContext(t.Context(), method, target, reader)
	authorize(req)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// wantError checks an error response and returns its detail.
func wantError(t *testing.T, w *httptest.ResponseRecorder, status int, code string) errorDetail {
	t.Helper()
	if w.Code != status {
		t.Errorf("status = %d, want %d (body %s)", w.Code, status, w.Body)
	}
	if got := w.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q", got)
	}
	var body errorBody
	dec := json.NewDecoder(bytes.NewReader(w.Body.Bytes()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		t.Fatalf("error body %q: %v", w.Body, err)
	}
	if body.Error.Code != code {
		t.Errorf("code = %q, want %q", body.Error.Code, code)
	}
	if body.Error.Message == "" {
		t.Error("message is empty")
	}
	if id := w.Header().Get(requestIDHeader); id == "" || body.Error.RequestID != id {
		t.Errorf("request_id = %q, header = %q", body.Error.RequestID, id)
	}
	return body.Error
}

func logLines(t *testing.T, log *bytes.Buffer, msg string) []map[string]any {
	t.Helper()
	var lines []map[string]any
	for line := range strings.Lines(log.String()) {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if entry["msg"] == msg {
			lines = append(lines, entry)
		}
	}
	return lines
}

func TestHealth(t *testing.T) {
	t.Parallel()
	const cause = "disk /secret/path is gone"
	tests := []struct {
		name    string
		healthy func(context.Context) error
		status  int
		body    string
		logged  string
	}{
		{"healthy", healthy, http.StatusOK, `{"status":"ok"}`, ""},
		{"unhealthy", func(context.Context) error { return errors.New(cause) },
			http.StatusServiceUnavailable, `{"status":"unavailable"}`, cause},
		{"no check", nil, http.StatusServiceUnavailable, `{"status":"unavailable"}`, "no health check configured"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var log bytes.Buffer
			opts := testOptions(&log)
			opts.Healthy = tt.healthy
			w := serve(t, New(opts), http.MethodGet, "/v1/health", "", "")
			if w.Code != tt.status || w.Body.String() != tt.body {
				t.Errorf("got %d %s, want %d %s", w.Code, w.Body, tt.status, tt.body)
			}
			if got := w.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q", got)
			}
			if w.Header().Get(requestIDHeader) == "" {
				t.Error("no request ID")
			}
			failures := logLines(t, &log, "health check failed")
			if tt.logged == "" {
				if len(failures) != 0 {
					t.Errorf("logged %v", failures)
				}
				return
			}
			if len(failures) != 1 || failures[0]["error"] != tt.logged ||
				failures[0]["request_id"] != w.Header().Get(requestIDHeader) {
				t.Errorf("logged %v, want cause %q", failures, tt.logged)
			}
		})
	}
}

func TestHealthReceivesRequestContext(t *testing.T) {
	t.Parallel()
	var got string
	opts := testOptions(io.Discard)
	opts.Healthy = func(ctx context.Context) error {
		got = requestID(ctx)
		return nil
	}
	w := serve(t, New(opts), http.MethodGet, "/v1/health", "", "")
	if got == "" || got != w.Header().Get(requestIDHeader) {
		t.Errorf("context request ID = %q, header = %q", got, w.Header().Get(requestIDHeader))
	}
}

func TestRequestID(t *testing.T) {
	t.Parallel()
	h := testHandler(testOptions(io.Discard))
	seen := map[string]bool{}
	for _, target := range []string{"/v1/health", "/v1/health", "/nope", "/nope", "/test/panic"} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
		req.Header.Set(requestIDHeader, "from-client")
		authorize(req)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		id := w.Header().Get(requestIDHeader)
		if id == "" || id == "from-client" || seen[id] {
			t.Errorf("%s: request ID = %q", target, id)
		}
		seen[id] = true
		if strings.Contains(w.Body.String(), "from-client") {
			t.Errorf("%s: body echoes the client's ID: %s", target, w.Body)
		}
	}
}

func TestUnknownRoute(t *testing.T) {
	t.Parallel()
	h := New(testOptions(io.Discard))
	for _, tt := range []struct{ method, target string }{
		{http.MethodGet, "/"},
		{http.MethodGet, "/nope"},
		{http.MethodPost, "/v1/nope"},
		{http.MethodGet, "/v1/health/"},
		{http.MethodGet, "//nope"},
		{http.MethodOptions, "*"},
	} {
		t.Run(tt.method+" "+tt.target, func(t *testing.T) {
			t.Parallel()
			w := serve(t, h, tt.method, tt.target, "", "")
			wantError(t, w, http.StatusNotFound, codeNotFound)
			if got := w.Header().Get("Allow"); got != "" {
				t.Errorf("Allow = %q", got)
			}
		})
	}
}

func TestWrongMethod(t *testing.T) {
	t.Parallel()
	h := New(testOptions(io.Discard))
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			w := serve(t, h, method, "/v1/health", "", "")
			wantError(t, w, http.StatusMethodNotAllowed, codeMethodNotAllowed)
			if got := w.Header().Get("Allow"); got != "GET, HEAD" {
				t.Errorf("Allow = %q", got)
			}
		})
	}
}

func TestDecode(t *testing.T) {
	t.Parallel()
	h := testHandler(testOptions(io.Discard))
	long := `{"name":"` + strings.Repeat("a", testMaxBody) + `"}`
	const jsonType = "application/json"
	tests := []struct {
		name        string
		contentType string
		body        string
		status      int
		code        string
		message     string
	}{
		{"no content type", "", `{}`, 400, codeInvalid, "Content-Type"},
		{"wrong content type", "text/plain", `{}`, 400, codeInvalid, "Content-Type"},
		{"malformed content type", "application/json; =", `{}`, 400, codeInvalid, "Content-Type"},
		{"unknown field", jsonType, `{"nope":1}`, 400, codeInvalid, `unknown field "nope"`},
		{"wrong field type", jsonType, `{"count":"x"}`, 400, codeInvalid, `wrong type for field "count"`},
		{"wrong value type", jsonType, `[1]`, 400, codeInvalid, "wrong JSON type"},
		{"malformed", jsonType, `{"name":`, 400, codeInvalid, "invalid request body"},
		{"trailing value", jsonType, `{} {}`, 400, codeInvalid, "data after"},
		{"trailing bracket", jsonType, `{}]`, 400, codeInvalid, "data after"},
		{"trailing garbage", jsonType, `{}x`, 400, codeInvalid, "data after"},
		{"empty", jsonType, "", 400, codeInvalid, "empty"},
		{"blank", jsonType, " \n\t", 400, codeInvalid, "empty"},
		{"null", jsonType, " null\n", 400, codeInvalid, "null"},
		{"too large", jsonType, long, 413, codeTooLarge, "64 bytes"},
		{"too large after the value", jsonType, `{}` + strings.Repeat(" ", testMaxBody), 413, codeTooLarge, "64 bytes"},
		{"too large and malformed", jsonType, strings.Repeat("x", testMaxBody+1), 413, codeTooLarge, "64 bytes"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := serve(t, h, http.MethodPost, "/test/decode", tt.contentType, tt.body)
			detail := wantError(t, w, tt.status, tt.code)
			if !strings.Contains(detail.Message, tt.message) {
				t.Errorf("message = %q, want it to contain %q", detail.Message, tt.message)
			}
		})
	}
}

func TestDecodeAccepts(t *testing.T) {
	t.Parallel()
	h := testHandler(testOptions(io.Discard))
	atLimit := `{"name":"a"}` + strings.Repeat(" ", testMaxBody-len(`{"name":"a"}`))
	for name, tt := range map[string]struct{ contentType, body string }{
		"plain":      {"application/json", `{"name":"a"}`},
		"parameters": {"Application/JSON; charset=utf-8", "{\"name\":\"a\"}\n"},
		"at limit":   {"application/json", atLimit},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := serve(t, h, http.MethodPost, "/test/decode", tt.contentType, tt.body)
			if w.Code != http.StatusOK || w.Body.String() != `{"name":"a","count":0}` {
				t.Errorf("got %d %s", w.Code, w.Body)
			}
			if got := w.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q", got)
			}
		})
	}
}

type pipeListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *pipeListener) Addr() net.Addr { return &net.UnixAddr{Name: "pipe", Net: "unix"} }

func TestOversizedBodyClosesTheConnection(t *testing.T) {
	t.Parallel()
	client, conn := net.Pipe()
	l := &pipeListener{conns: make(chan net.Conn, 1), closed: make(chan struct{})}
	l.conns <- conn
	srv := &http.Server{Handler: testHandler(testOptions(io.Discard)), ReadHeaderTimeout: time.Minute}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(l) }()
	t.Cleanup(func() {
		_ = client.Close()
		_ = srv.Close()
		if err := <-served; !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("serve: %v", err)
		}
	})
	if err := client.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}

	// The pipe is unbuffered and the server may answer before it has read everything.
	go func() {
		_, _ = io.WriteString(client, "POST /test/decode HTTP/1.1\r\nHost: ralph\r\n"+
			"Authorization: Bearer "+testKey+"\r\n"+
			"Content-Type: application/json\r\nContent-Length: 128\r\n\r\n"+strings.Repeat("x", 128))
	}()
	resp, err := http.ReadResponse(bufio.NewReader(client), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusRequestEntityTooLarge || !resp.Close {
		t.Errorf("status = %d, close = %v", resp.StatusCode, resp.Close)
	}
}

func TestPanic(t *testing.T) {
	t.Parallel()
	var log bytes.Buffer
	h := testHandler(testOptions(&log))
	w := serve(t, h, http.MethodGet, "/test/panic", "", "")
	detail := wantError(t, w, http.StatusInternalServerError, codeInternal)
	if detail.Message != messageInternal {
		t.Errorf("message = %q", detail.Message)
	}
	if got := w.Header().Get("ETag"); got != "" {
		t.Errorf("ETag = %q survived the panic", got)
	}
	panics := logLines(t, &log, "panic serving request")
	if len(panics) != 1 {
		t.Fatalf("panic lines = %v", panics)
	}
	if panics[0]["request_id"] != detail.RequestID || panics[0]["panic"] != "boom" {
		t.Errorf("panic line = %v", panics[0])
	}
	if stack, _ := panics[0]["stack"].(string); !strings.Contains(stack, "api_test.go") {
		t.Errorf("stack = %q", stack)
	}
	if access := logLines(t, &log, "request"); len(access) != 1 || access[0]["status"] != float64(500) {
		t.Errorf("access lines = %v", access)
	}

	if w := serve(t, h, http.MethodGet, "/v1/health", "", ""); w.Code != http.StatusOK {
		t.Errorf("after the panic: %d", w.Code)
	}
}

func TestPanicThatAbortsTheResponse(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		target string
		status int
		panics int
	}{
		"after writing": {"/test/panic-late", http.StatusOK, 1},
		"abort handler": {"/test/abort", 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var log bytes.Buffer
			h := testHandler(testOptions(&log))
			func() {
				defer func() {
					v := recover()
					if err, ok := v.(error); !ok || !errors.Is(err, http.ErrAbortHandler) {
						t.Errorf("recovered %v, want http.ErrAbortHandler", v)
					}
				}()
				serve(t, h, http.MethodGet, tt.target, "", "")
			}()
			if got := logLines(t, &log, "panic serving request"); len(got) != tt.panics {
				t.Errorf("panic lines = %v", got)
			}
			access := logLines(t, &log, "request")
			if len(access) != 1 || access[0]["status"] != float64(tt.status) {
				t.Errorf("access lines = %v", access)
			}
		})
	}
}

func TestUnencodableResponse(t *testing.T) {
	t.Parallel()
	var log bytes.Buffer
	w := serve(t, testHandler(testOptions(&log)), http.MethodGet, "/test/unencodable", "", "")
	wantError(t, w, http.StatusInternalServerError, codeInternal)
	if got := logLines(t, &log, "encode response"); len(got) != 1 {
		t.Errorf("encode lines = %v", got)
	}
}

func TestAccessLog(t *testing.T) {
	t.Parallel()
	var log bytes.Buffer
	h := testHandler(testOptions(&log))
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/test/decode?token=query-secret",
		strings.NewReader(`{"name":"body-secret"}`))
	req.Header.Set("Content-Type", "application/json")
	authorize(req)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}

	for _, secret := range []string{"query-secret", "token", testKey, "Bearer", "Authorization", "body-secret"} {
		if strings.Contains(log.String(), secret) {
			t.Errorf("log contains %q: %s", secret, &log)
		}
	}
	lines := logLines(t, &log, "request")
	if len(lines) != 1 {
		t.Fatalf("access lines = %v", lines)
	}
	got := lines[0]
	if got["method"] != "POST" || got["path"] != "/test/decode" || got["status"] != float64(200) ||
		got["request_id"] != w.Header().Get(requestIDHeader) {
		t.Errorf("access line = %v", got)
	}
	if _, ok := got["duration"].(float64); !ok {
		t.Errorf("duration = %v", got["duration"])
	}
}

func TestAccessLogOfSilentHandler(t *testing.T) {
	t.Parallel()
	var log bytes.Buffer
	serve(t, testHandler(testOptions(&log)), http.MethodGet, "/test/silent", "", "")
	if got := logLines(t, &log, "request"); len(got) != 1 || got[0]["status"] != float64(200) {
		t.Errorf("access lines = %v", got)
	}
}

func TestNilLogger(t *testing.T) {
	t.Parallel()
	w := serve(t, New(Options{}), http.MethodGet, "/v1/health", "", "")
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d", w.Code)
	}
}
