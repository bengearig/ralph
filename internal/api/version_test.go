package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bengearig/ralph/internal/version"
)

func serveVersioned(t *testing.T, build version.Info, method, target, key string, sent ...string) *httptest.ResponseRecorder {
	t.Helper()
	opts := testOptions(io.Discard)
	opts.Version = build
	req := httptest.NewRequestWithContext(t.Context(), method, target, nil)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	for _, value := range sent {
		req.Header.Add(version.Header, value)
	}
	w := httptest.NewRecorder()
	testHandler(opts).ServeHTTP(w, req)
	return w
}

func TestClientVersion(t *testing.T) {
	t.Parallel()
	release := version.Info{Version: "v1.2.3", Commit: "abc123"}
	unreleased := version.Info{Version: "dev", Commit: "abc123"}
	neither := version.Info{Version: "dev"}
	const (
		runsRelease = "version mismatch: the server runs ralph v1.2.3; run `ralph update --version v1.2.3`"
		runsCommit  = "version mismatch: the server runs ralph dev, built from commit abc123; " +
			"use a client built from that commit"
		runsNeither = "version mismatch: the server runs ralph dev, " +
			"a build with neither a release version nor a commit, which no client matches"
	)
	for name, tt := range map[string]struct {
		build   version.Info
		sent    []string
		header  string
		message string
	}{
		"no header":                     {release, nil, "v1.2.3", ""},
		"no header, unreleased":         {unreleased, nil, "dev abc123", ""},
		"no header, neither":            {neither, nil, "dev", ""},
		"same release":                  {release, []string{"v1.2.3"}, "v1.2.3", ""},
		"same commit":                   {unreleased, []string{"dev abc123"}, "dev abc123", ""},
		"other release":                 {release, []string{"v1.2.2"}, "v1.2.3", runsRelease},
		"unreleased client":             {release, []string{"dev abc123"}, "v1.2.3", runsRelease},
		"empty header":                  {release, []string{""}, "v1.2.3", runsRelease},
		"repeated header":               {release, []string{"v1.2.3", "v1.2.3"}, "v1.2.3", runsRelease},
		"other commit":                  {unreleased, []string{"dev def456"}, "dev abc123", runsCommit},
		"release client, unreleased":    {unreleased, []string{"v1.2.3"}, "dev abc123", runsCommit},
		"client without a commit":       {unreleased, []string{"dev"}, "dev abc123", runsCommit},
		"server and client without one": {neither, []string{"dev"}, "dev", runsNeither},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := serveVersioned(t, tt.build, http.MethodGet, "/test/silent", testKey, tt.sent...)
			if got := w.Header().Get(version.Header); got != tt.header {
				t.Errorf("%s = %q, want %q", version.Header, got, tt.header)
			}
			if tt.message == "" {
				if w.Code != http.StatusOK || w.Body.Len() != 0 {
					t.Errorf("got %d %s, want the handler's answer", w.Code, w.Body)
				}
				return
			}
			if got := wantError(t, w, http.StatusConflict, codeVersionMismatch).Message; got != tt.message {
				t.Errorf("message = %q, want %q", got, tt.message)
			}
		})
	}
}

// The stub identity store knows only testKey, so a request without it is
// anonymous.
func TestClientVersionNeedsAuthentication(t *testing.T) {
	t.Parallel()
	release := version.Info{Version: "v1.2.3"}
	for name, tt := range map[string]struct {
		method, target string
		status         int
	}{
		"unauthenticated": {http.MethodGet, "/test/silent", http.StatusUnauthorized},
		"health":          {http.MethodGet, "/v1/health", http.StatusOK},
		"description":     {http.MethodGet, "/v1/openapi.yaml", http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := serveVersioned(t, release, tt.method, tt.target, "", "v0.0.1")
			if w.Code != tt.status {
				t.Errorf("got %d %s, want %d", w.Code, w.Body, tt.status)
			}
			if got := w.Header().Get(version.Header); got != "" {
				t.Errorf("%s = %q, want none", version.Header, got)
			}
		})
	}
}

// Health and the description stay open to a caller with a key too.
func TestClientVersionOfOpenRoutesWithAKey(t *testing.T) {
	t.Parallel()
	for _, target := range []string{"/v1/health", "/v1/openapi.yaml"} {
		w := serveVersioned(t, version.Info{Version: "v1.2.3"}, http.MethodGet, target, testKey, "v0.0.1")
		if w.Code != http.StatusOK || w.Header().Get(version.Header) != "" {
			t.Errorf("%s: got %d with %s %q", target, w.Code, version.Header, w.Header().Get(version.Header))
		}
	}
}

func TestClientVersionOnOtherResponses(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		method, target string
		status         int
	}{
		"unknown route": {http.MethodGet, "/nope", http.StatusNotFound},
		"wrong method":  {http.MethodPut, "/test/silent", http.StatusMethodNotAllowed},
		"panic":         {http.MethodGet, "/test/panic", http.StatusInternalServerError},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := serveVersioned(t, version.Info{Version: "v1.2.3"}, tt.method, tt.target, testKey)
			if w.Code != tt.status || w.Header().Get(version.Header) != "v1.2.3" {
				t.Errorf("got %d with %s %q", w.Code, version.Header, w.Header().Get(version.Header))
			}
		})
	}
}

func TestClientVersionDefaultsToTheBuild(t *testing.T) {
	t.Parallel()
	w := serveVersioned(t, version.Info{}, http.MethodGet, "/test/silent", testKey)
	if got, want := w.Header().Get(version.Header), version.Get().HeaderValue(); got != want {
		t.Errorf("%s = %q, want %q", version.Header, got, want)
	}
}
