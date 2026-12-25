package ollama

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/embed"
)

func server(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func vectorsFor(n int) [][]float32 {
	vecs := make([][]float32, n)
	for i := range vecs {
		vecs[i] = []float32{1}
	}
	return vecs
}

func TestEmbedSuccess(t *testing.T) {
	t.Parallel()
	requests := 0
	srv := server(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/api/embed" || r.Method != http.MethodPost {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		var req embedRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if req.Model != "nomic-embed-text" || !slices.Equal(req.Input, []string{"search_document: a", "search_document: b"}) {
			t.Errorf("request = %+v", req)
		}
		_ = json.NewEncoder(w).Encode(embedResponse{Embeddings: [][]float32{{1, 0}, {0, 1}}})
	})
	c := New(Config{BaseURL: srv.URL + "/", Model: "nomic-embed-text", QueryPrefix: Auto, DocumentPrefix: Auto, Timeout: time.Second})
	vecs, err := c.Embed(context.Background(), embed.Document, []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	if len(vecs) != 2 || vecs[0][0] != 1 || vecs[0][1] != 0 || vecs[1][0] != 0 || vecs[1][1] != 1 {
		t.Errorf("vecs = %v", vecs)
	}
	if v, err := c.Embed(context.Background(), embed.Query, nil); v != nil || err != nil {
		t.Error("empty input should be a no-op")
	}
	if requests != 1 {
		t.Errorf("requests = %d, want 1", requests)
	}
}

func TestEmbedAppliesPrefixByPurpose(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		model, query, doc string
		wantQuery         string
		wantDoc           string
	}{
		"auto nomic":    {"nomic-embed-text", Auto, Auto, "search_query: x", "search_document: x"},
		"literal":       {"nomic-embed-text", "q: ", "d: ", "q: x", "d: x"},
		"auto unknown":  {"mxbai-embed-large", Auto, Auto, "x", "x"},
		"explicit none": {"nomic-embed-text", "", "", "x", "x"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var got []string
			srv := server(t, func(w http.ResponseWriter, r *http.Request) {
				var req embedRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
				}
				got = append(got, req.Input...)
				_ = json.NewEncoder(w).Encode(embedResponse{Embeddings: vectorsFor(len(req.Input))})
			})
			c := New(Config{BaseURL: srv.URL, Model: tc.model, QueryPrefix: tc.query, DocumentPrefix: tc.doc, Timeout: time.Second})
			texts := []string{"x"}
			if _, err := c.Embed(context.Background(), embed.Document, texts); err != nil {
				t.Fatal(err)
			}
			if _, err := c.Embed(context.Background(), embed.Query, texts); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, []string{tc.wantDoc, tc.wantQuery}) {
				t.Errorf("inputs = %q, want %q", got, []string{tc.wantDoc, tc.wantQuery})
			}
			if texts[0] != "x" {
				t.Error("caller's slice was modified")
			}
		})
	}
	c := New(Config{BaseURL: "http://127.0.0.1:1", Model: "m", Timeout: time.Second})
	if _, err := c.Embed(context.Background(), embed.Purpose(99), []string{"x"}); err == nil {
		t.Error("unknown purpose should fail")
	}
}

func TestEmbedErrors(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		handler     http.HandlerFunc
		unavailable bool
		contains    string
	}{
		"server error": {
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":"boom"}`))
			},
			unavailable: true, contains: "boom",
		},
		"model missing": {
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"model \"x\" not found"}`))
			},
			unavailable: true, contains: "ollama pull",
		},
		"not json": {
			handler:  func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`<html>`)) },
			contains: "decoding",
		},
		"count mismatch": {
			handler:  func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"embeddings":[[1,2]]}`)) },
			contains: "got 1 embeddings for 2 inputs",
		},
		"empty vector": {
			handler:  func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"embeddings":[[],[]]}`)) },
			contains: "dimensions",
		},
		"mixed sizes": {
			handler:  func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"embeddings":[[1,2],[1]]}`)) },
			contains: "dimensions",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := server(t, tc.handler)
			c := New(Config{BaseURL: srv.URL, Model: "nomic-embed-text", Timeout: time.Second})
			_, err := c.Embed(context.Background(), embed.Document, []string{"a", "b"})
			if err == nil {
				t.Fatal("expected error")
			}
			if errors.Is(err, embed.ErrUnavailable) != tc.unavailable {
				t.Errorf("errors.Is(ErrUnavailable) = %v for %v", !tc.unavailable, err)
			}
			if !strings.Contains(err.Error(), tc.contains) {
				t.Errorf("error %q should contain %q", err, tc.contains)
			}
		})
	}
}

func TestEmbedConnectionRefused(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.NotFoundHandler())
	addr := srv.URL
	srv.Close()
	_, err := New(Config{BaseURL: addr, Model: "m", Timeout: time.Second}).Embed(context.Background(), embed.Document, []string{"a"})
	if !errors.Is(err, embed.ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), addr) {
		t.Errorf("error %q should name %s", err, addr)
	}
}

func TestEmbedTimeout(t *testing.T) {
	t.Parallel()
	srv := server(t, func(_ http.ResponseWriter, r *http.Request) {
		// The server only notices a closed connection once the body is read.
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	})
	c := New(Config{BaseURL: srv.URL, Model: "m", Timeout: 50 * time.Millisecond})
	_, err := c.Embed(context.Background(), embed.Document, []string{"a"})
	if !errors.Is(err, embed.ErrUnavailable) || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("err = %v", err)
	}
}

func TestPublicMessageLeavesOutServerDetails(t *testing.T) {
	t.Parallel()
	const secret = "s3cret-response-body"
	answering := func(status int, body string) string {
		return server(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}).URL
	}
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	embedding := func(c *Client) error {
		_, err := c.Embed(context.Background(), embed.Query, []string{"a"})
		return err
	}
	listing := func(c *Client) error {
		_, err := c.HasModel(context.Background())
		return err
	}

	for name, tt := range map[string]struct {
		url         string
		call        func(*Client) error
		local       string
		public      string
		unavailable bool
	}{
		"unreachable":        {closed.URL, embedding, closed.URL, "could not reach the server", true},
		"server error":       {answering(http.StatusInternalServerError, secret), embedding, secret, "returned an error", true},
		"missing model":      {answering(http.StatusNotFound, `{"error":"`+secret+` not found"}`), embedding, secret, "run `ollama pull m`", true},
		"truncated response": {truncating(t), embedding, "reading response", "could not read", true},
		"not json":           {answering(http.StatusOK, "<html>"), embedding, "'<'", "not usable", false},
		"count mismatch":     {answering(http.StatusOK, `{"embeddings":[]}`), embedding, "0 embeddings", "not usable", false},
		"empty vector":       {answering(http.StatusOK, `{"embeddings":[[]]}`), embedding, "dimensions", "not usable", false},
		"tags unreachable":   {closed.URL, listing, closed.URL, "could not reach the server", true},
		"tags error":         {answering(http.StatusInternalServerError, secret), listing, "500", "returned an error", true},
		"tags not json":      {answering(http.StatusOK, "<html>"), listing, "'<'", "not usable", false},
		"unparsable URL":     {"http://[" + secret, embedding, secret, "could not reach the server", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := tt.call(New(Config{BaseURL: tt.url, Model: "m", Timeout: time.Second}))
			var private interface{ PublicMessage() string }
			if !errors.As(err, &private) {
				t.Fatalf("err = %v, want one with a public message", err)
			}
			if !strings.Contains(err.Error(), tt.local) {
				t.Errorf("error %q should contain %q", err, tt.local)
			}
			public := private.PublicMessage()
			if !strings.Contains(public, tt.public) {
				t.Errorf("public message %q should contain %q", public, tt.public)
			}
			for _, hidden := range []string{secret, tt.url, "127.0.0.1", "connection refused", "'<'", "500"} {
				if strings.Contains(public, hidden) {
					t.Errorf("public message %q holds %q", public, hidden)
				}
			}
			if errors.Is(err, embed.ErrUnavailable) != tt.unavailable ||
				strings.HasPrefix(public, embed.ErrUnavailable.Error()) != tt.unavailable {
				t.Errorf("unavailable: error %q, public %q, want %v", err, public, tt.unavailable)
			}
		})
	}
}

// truncating returns the URL of a server whose response ends early.
func truncating(t *testing.T) string {
	t.Helper()
	return server(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("{"))
	}).URL
}

func TestEmbedMatchesACanceledContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := New(Config{BaseURL: "http://127.0.0.1:1", Model: "m", Timeout: time.Second}).Embed(ctx, embed.Query, []string{"a"})
	if !errors.Is(err, context.Canceled) || !errors.Is(err, embed.ErrUnavailable) {
		t.Errorf("err = %v", err)
	}
}

func TestHasModel(t *testing.T) {
	t.Parallel()
	srv := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tags" {
			t.Errorf("path = %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"models":[{"name":"nomic-embed-text:latest","model":"nomic-embed-text:latest"},{"name":"mxbai-embed-large:335m"}]}`))
	})
	for model, want := range map[string]bool{
		"nomic-embed-text":        true,
		"nomic-embed-text:latest": true,
		"mxbai-embed-large:335m":  true,
		"mxbai-embed-large":       false,
		"llama3.1":                false,
	} {
		got, err := New(Config{BaseURL: srv.URL, Model: model, Timeout: time.Second}).HasModel(context.Background())
		if err != nil || got != want {
			t.Errorf("HasModel(%s) = %v, %v; want %v", model, got, err, want)
		}
	}

	failing := server(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	_, err := New(Config{BaseURL: failing.URL, Model: "m", Timeout: time.Second}).HasModel(context.Background())
	if !errors.Is(err, embed.ErrUnavailable) {
		t.Errorf("server failure: err = %v", err)
	}
}

func TestModelIdentity(t *testing.T) {
	t.Parallel()
	plain := New(Config{Model: "nomic-embed-text"})
	auto := New(Config{Model: "nomic-embed-text", QueryPrefix: Auto, DocumentPrefix: Auto})
	queryOnly := New(Config{Model: "nomic-embed-text", QueryPrefix: Auto})
	otherDoc := New(Config{Model: "nomic-embed-text", DocumentPrefix: "doc: "})
	otherModel := New(Config{Model: "mxbai-embed-large", DocumentPrefix: Auto})
	if plain.Model() != "ollama/nomic-embed-text" {
		t.Errorf("plain = %q", plain.Model())
	}
	if auto.Model() != `ollama/nomic-embed-text document_prefix="search_document: "` {
		t.Errorf("auto = %q", auto.Model())
	}
	if queryOnly.Model() != plain.Model() {
		t.Error("the query prefix must not change the identity")
	}
	if otherDoc.Model() == auto.Model() || otherModel.Model() == plain.Model() {
		t.Error("a different document prefix or model must change the identity")
	}
	if auto.ModelName() != "nomic-embed-text" {
		t.Errorf("ModelName = %q", auto.ModelName())
	}
}

func TestResolvePrefixes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		model, query, doc  string
		wantQuery, wantDoc string
	}{
		{"nomic-embed-text", Auto, Auto, "search_query: ", "search_document: "},
		{"nomic-embed-text:latest", Auto, Auto, "search_query: ", "search_document: "},
		{"library/nomic-embed-text:v1.5", Auto, Auto, "search_query: ", "search_document: "},
		{"mxbai-embed-large", Auto, Auto, "", ""},
		{"nomic-embed-text", "", "", "", ""},
		{"nomic-embed-text", "q: ", Auto, "q: ", "search_document: "},
		{"other", "query: ", "passage: ", "query: ", "passage: "},
	}
	for _, c := range cases {
		q, d := ResolvePrefixes(c.model, c.query, c.doc)
		if q != c.wantQuery || d != c.wantDoc {
			t.Errorf("ResolvePrefixes(%q, %q, %q) = %q, %q; want %q, %q", c.model, c.query, c.doc, q, d, c.wantQuery, c.wantDoc)
		}
	}
}

func TestBaseName(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"nomic-embed-text":              "nomic-embed-text",
		"nomic-embed-text:latest":       "nomic-embed-text",
		"library/nomic-embed-text:v1.5": "nomic-embed-text",
		"host:5000/team/model:tag":      "model",
	} {
		if got := baseName(in); got != want {
			t.Errorf("baseName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFromConfig(t *testing.T) {
	t.Parallel()
	l, err := config.Load(config.Sources{})
	if err != nil {
		t.Fatal(err)
	}
	c := FromConfig(l.Config.Embeddings)
	if want := `ollama/nomic-embed-text document_prefix="search_document: "`; c.Model() != want {
		t.Errorf("Model = %q, want %q", c.Model(), want)
	}
	if c.baseURL != "http://localhost:11434" || c.http.Timeout != l.Config.Embeddings.Timeout {
		t.Errorf("client = %+v", c)
	}
}
