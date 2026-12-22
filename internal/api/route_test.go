package api

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
)

// checkedHandler is the API with routes registered through handle. ran counts
// the requests that reach one, and the body route echoes what it receives.
func checkedHandler(ran *int) http.Handler {
	s := newServer(testOptions(io.Discard))
	ok := func(http.ResponseWriter, *http.Request) { *ran++ }
	s.handle("GET /test/query", queryParams{"one": single, "other": single, "many": repeatable}, false, ok)
	s.handle("POST /test/none", nil, false, ok)
	s.handle("POST /test/body", nil, true, func(w http.ResponseWriter, r *http.Request) {
		*ran++
		_, _ = io.Copy(w, r.Body)
	})
	return s.handler()
}

func TestRouteQuery(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		query   string
		message string
	}{
		{"none", "", ""},
		{"bare question mark", "?", ""},
		{"listed", "?one=a", ""},
		{"without a value", "?one", ""},
		{"all listed", "?one=a&other=b&many=c", ""},
		{"repeatable repeated", "?many=a&many=b", ""},
		{"empty pairs", "?&one=a&", ""},
		{"escaped name", "?o%6Ee=a", ""},
		{"escaped semicolon", "?one=a%3Bb", ""},
		{"unknown", "?nope=1", `unknown query parameter "nope"`},
		{"other case", "?One=a", `unknown query parameter "One"`},
		{"unknown beside listed", "?one=a&nope=1", `unknown query parameter "nope"`},
		{"empty name", "?=1", `unknown query parameter ""`},
		{"single repeated", "?one=a&one=a", `"one" is given more than once`},
		{"single repeated by escape", "?one=a&o%6Ee=b", `"one" is given more than once`},
		{"first unknown in sorted order", "?zz=1&aa=1", `unknown query parameter "aa"`},
		{"first fault in sorted order", "?zz=1&one=a&one=b", `"one" is given more than once`},
		{"bad value escape", "?one=%zz", `invalid query parameter "one"`},
		{"bad unlisted escape", "?a=%zz", `invalid query parameter "a"`},
		{"bad name escape", "?%zz=1", `invalid query parameter "%zz"`},
		{"semicolon", "?dry_run=true;x", `invalid query parameter "dry_run"`},
		{"bad pair beside listed", "?one=a&many=b;c", `invalid query parameter "many"`},
		{"first bad pair", "?zz=%zz&aa=%zz", `invalid query parameter "zz"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var ran int
			w := serve(t, checkedHandler(&ran), http.MethodGet, "/test/query"+tt.query, "", "")
			if tt.message == "" {
				if w.Code != http.StatusOK || ran != 1 {
					t.Errorf("got %d %s, ran %d times", w.Code, w.Body, ran)
				}
				return
			}
			detail := wantError(t, w, http.StatusBadRequest, codeInvalid)
			if !strings.Contains(detail.Message, tt.message) {
				t.Errorf("message = %q, want it to contain %q", detail.Message, tt.message)
			}
			if ran != 0 {
				t.Error("the handler ran")
			}
		})
	}
}

func TestRouteWithoutBody(t *testing.T) {
	t.Parallel()
	const refused = "takes no request body"
	tests := []struct {
		name    string
		body    io.Reader
		length  int64
		message string
	}{
		{"no body", nil, 0, ""},
		{"length 0", strings.NewReader(""), 0, ""},
		{"empty chunked", strings.NewReader(""), -1, ""},
		{"object", strings.NewReader("{}"), 2, refused},
		{"whitespace", strings.NewReader(" \n"), 2, refused},
		{"chunked", strings.NewReader("{}"), -1, refused},
		{"over the limit", strings.NewReader(strings.Repeat("x", testMaxBody+1)), testMaxBody + 1, refused},
		{"read failure", iotest.ErrReader(errors.New("broken")), -1, "read request body: broken"},
		{"truncated", iotest.ErrReader(io.ErrUnexpectedEOF), 2, "read request body"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var ran int
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/test/none", tt.body)
			authorize(req)
			req.ContentLength = tt.length
			w := httptest.NewRecorder()
			checkedHandler(&ran).ServeHTTP(w, req)
			if tt.message == "" {
				if w.Code != http.StatusOK || ran != 1 {
					t.Errorf("got %d %s, ran %d times", w.Code, w.Body, ran)
				}
				return
			}
			detail := wantError(t, w, http.StatusBadRequest, codeInvalid)
			if !strings.Contains(detail.Message, tt.message) {
				t.Errorf("message = %q, want it to contain %q", detail.Message, tt.message)
			}
			if ran != 0 {
				t.Error("the handler ran")
			}
		})
	}
}

func TestRouteWithoutBodyReadsOneByte(t *testing.T) {
	t.Parallel()
	var ran int
	body := strings.NewReader("abc")
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/test/none", body)
	authorize(req)
	checkedHandler(&ran).ServeHTTP(httptest.NewRecorder(), req)
	if body.Len() != 2 {
		t.Errorf("%d bytes left unread, want 2", body.Len())
	}
}

func TestRouteWithBody(t *testing.T) {
	t.Parallel()
	var ran int
	const body = ` {"name":"a"} `
	w := serve(t, checkedHandler(&ran), http.MethodPost, "/test/body", "application/json", body)
	if w.Code != http.StatusOK || w.Body.String() != body || ran != 1 {
		t.Errorf("got %d %q, ran %d times", w.Code, w.Body, ran)
	}
}

func TestRouteWithBodyChecksTheQuery(t *testing.T) {
	t.Parallel()
	var ran int
	w := serve(t, checkedHandler(&ran), http.MethodPost, "/test/body?nope=1", "application/json", "{}")
	wantError(t, w, http.StatusBadRequest, codeInvalid)
	if ran != 0 {
		t.Error("the handler ran")
	}
}

func TestHealthIsNotChecked(t *testing.T) {
	t.Parallel()
	h := New(testOptions(io.Discard))
	for _, target := range []string{"/v1/health?nope=1", "/v1/health?a=%zz;"} {
		w := serve(t, h, http.MethodGet, target, "", "{}")
		if w.Code != http.StatusOK || w.Body.String() != `{"status":"ok"}` {
			t.Errorf("%s: got %d %s", target, w.Code, w.Body)
		}
	}
}

func TestRefusedRouteIsNotChecked(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		method, target string
		status         int
		code           string
	}{
		"unknown path": {http.MethodGet, "/nope?a=%zz", http.StatusNotFound, codeNotFound},
		"wrong method": {http.MethodDelete, "/test/query?nope=1", http.StatusMethodNotAllowed, codeMethodNotAllowed},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var ran int
			w := serve(t, checkedHandler(&ran), tt.method, tt.target, "", "{}")
			wantError(t, w, tt.status, tt.code)
			if ran != 0 {
				t.Error("the handler ran")
			}
		})
	}
}
