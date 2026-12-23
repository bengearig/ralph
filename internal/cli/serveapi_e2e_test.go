package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/webhook"
)

// signedCall is one request a webhook receiver was sent.
type signedCall struct {
	header http.Header
	body   []byte
}

type createdEvent struct {
	Type, Actor string
	Payload     struct{ Resource struct{ ID, Title string } }
}

// newFakeOllama embeds every text as the same vector.
func newFakeOllama(t *testing.T) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Input []string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || r.URL.Path != "/api/embed" {
			t.Errorf("embedder was asked for %s: %v", r.URL.Path, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		vectors := make([][]float32, len(in.Input))
		for i := range vectors {
			vectors[i] = []float32{1, 0}
		}
		if err := json.NewEncoder(w).Encode(map[string]any{"embeddings": vectors}); err != nil {
			t.Errorf("embedder answer: %v", err)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

// created posts body and returns the ID of the new resource.
func (h *hosted) created(slug, path string, body map[string]any) string {
	h.t.Helper()
	var v struct{ ID string }
	if got := h.post(slug, path, body); json.Unmarshal(got, &v) != nil || v.ID == "" {
		h.t.Fatalf("POST %s returned %s", path, got)
	}
	return v.ID
}

// awaitFound searches for text until the resource with the ID is among the hits.
func (h *hosted) awaitFound(slug, text, id string) {
	h.t.Helper()
	path := "/v1/projects/" + slug + "/search?query=" + url.QueryEscape(text)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(waitLimit)
	for {
		// An error is answered until something is embedded.
		got := get(h.serve.address, path, h.key)
		var v struct {
			Mode string
			Hits []struct{ ID string }
		}
		if got.err == nil && got.status == http.StatusOK {
			if err := json.Unmarshal([]byte(got.body), &v); err != nil || v.Mode != "vector" {
				h.t.Fatalf("search = %s, %v; want a vector search", got.body, err)
			}
			if slices.ContainsFunc(v.Hits, func(hit struct{ ID string }) bool { return hit.ID == id }) {
				return
			}
		}
		select {
		case <-tick.C:
		case <-deadline:
			h.t.Fatalf("%s was not found, the last answer %+v:\n%s", id, got, h.serve.log)
		}
	}
}

func TestServeProcessesChangesMadeThroughTheAPI(t *testing.T) {
	t.Parallel()
	const text = "Herons nest above the weir."
	h := newHosted(t)
	h.rt.Environ = []string{
		"RALPH_EMBEDDINGS__PROVIDER=ollama",
		"RALPH_EMBEDDINGS__OLLAMA__BASE_URL=" + newFakeOllama(t).URL,
	}
	h.project("alpha")

	calls := make(chan signedCall, 16)
	receiver := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("webhook body: %v", err)
		}
		calls <- signedCall{header: r.Header.Clone(), body: body}
	}))
	t.Cleanup(receiver.Close)
	deliveryIDs := map[string]bool{}
	wantDelivery := func(eventType, id, title string) {
		t.Helper()
		var c signedCall
		select {
		case c = <-calls:
		case <-time.After(waitLimit):
			t.Fatalf("no delivery of %s:\n%s", eventType, h.serve.log)
		}
		if got, want := c.header.Get("X-Ralph-Signature"),
			webhook.Sign([]byte("s3cret"), c.header.Get("X-Ralph-Timestamp"), c.body); got != want {
			t.Errorf("signature = %q, want %q", got, want)
		}
		var e createdEvent
		if err := json.Unmarshal(c.body, &e); err != nil {
			t.Fatalf("webhook body %s: %v", c.body, err)
		}
		if e.Type != eventType || e.Actor != "root" || e.Payload.Resource.ID != id || e.Payload.Resource.Title != title {
			t.Errorf("delivered %s, want %s of %s %q by root", c.body, eventType, id, title)
		}
		delivery := c.header.Get("X-Ralph-Delivery")
		if delivery == "" || deliveryIDs[delivery] {
			t.Errorf("delivery %q is missing or repeated", delivery)
		}
		deliveryIDs[delivery] = true
	}

	h.start(nil)
	h.post("alpha", "/webhooks", map[string]any{
		"name": "hook", "url": receiver.URL, "secret_env": "HOOK_SECRET",
		"events": []string{"document.created", "task.created"},
	})
	document := h.created("alpha", "/documents", map[string]any{"kind": "design", "title": "Weir", "body": text})
	initiative := h.created("alpha", "/initiatives", map[string]any{"title": "River"})
	milestone := h.created("alpha", "/milestones", map[string]any{"initiative_id": initiative, "title": "Survey"})
	task := h.created("alpha", "/tasks", map[string]any{"milestone_id": milestone, "title": "Count the herons"})

	wantDelivery("document.created", document, "Weir")
	wantDelivery("task.created", task, "Count the herons")
	h.awaitFound("alpha", text, document)
	h.awaitDelivered("alpha")
	h.stop()

	h.start(nil)
	// Delivered in event order, so anything sent again would arrive first.
	later := h.created("alpha", "/documents", map[string]any{"kind": "design", "title": "After the restart"})
	wantDelivery("document.created", later, "After the restart")
	h.awaitDelivered("alpha")
	h.stop()
	if n := len(calls); n != 0 {
		t.Errorf("%d more deliveries, the first %s", n, (<-calls).body)
	}
}
