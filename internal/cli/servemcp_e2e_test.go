package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/identity"
)

type keyTransport string

func (k keyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(k))
	return http.DefaultTransport.RoundTrip(r)
}

func (h *hosted) dialMCP(slug string, key identity.NewKey, protocol string) (*mcp.ClientSession, error) {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(h.t.Context(), waitLimit)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "0"}, nil)
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   "http://" + h.serve.address + "/projects/" + slug + "/mcp",
		HTTPClient: &http.Client{Transport: keyTransport(key.Secret)},
		MaxRetries: -1,
	}, &mcp.ClientSessionOptions{ProtocolVersion: protocol})
	if err == nil {
		h.t.Cleanup(func() { _ = cs.Close() })
	}
	return cs, err
}

func (h *hosted) connectMCP(slug string, key identity.NewKey, protocol string) *mcp.ClientSession {
	h.t.Helper()
	cs, err := h.dialMCP(slug, key, protocol)
	if err != nil {
		h.t.Fatalf("connect to %s: %v\n%s", slug, err, h.serve.log)
	}
	return cs
}

// mcpCall returns the text of the result, and whether it is an error.
func mcpCall(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any) (string, bool, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), waitLimit)
	defer cancel()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return "", false, err
	}
	var text strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	return text.String(), res.IsError, nil
}

func mustMCPCall(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any) string {
	t.Helper()
	text, failed, err := mcpCall(t, cs, tool, args)
	if err != nil || failed {
		t.Fatalf("%s: %q, %v", tool, text, err)
	}
	return text
}

type mcpItem struct {
	ID, Title, Status string
}

func mcpResult(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any) mcpItem {
	t.Helper()
	text := mustMCPCall(t, cs, tool, args)
	var item mcpItem
	if err := json.Unmarshal([]byte(text), &item); err != nil || item.ID == "" {
		t.Fatalf("%s returned %s: %v", tool, text, err)
	}
	return item
}

// planned is what a receive leaves behind.
type planned struct {
	initiative, document, milestone, task mcpItem
}

func (p planned) ids() []string {
	return []string{p.initiative.ID, p.document.ID, p.milestone.ID, p.task.ID}
}

func receiveMCP(t *testing.T, cs *mcp.ClientSession, subject string) planned {
	t.Helper()
	var p planned
	p.initiative = mcpResult(t, cs, "initiative_create", map[string]any{
		"title": subject + " survey", "brief": "Survey the " + subject + " nesting sites.",
	})
	p.document = mcpResult(t, cs, "doc_create", map[string]any{
		"kind": "design", "title": subject + " design", "body": "A " + subject + " nests above the weir.",
		"initiative_id": p.initiative.ID,
	})
	p.milestone = mcpResult(t, cs, "milestone_create", map[string]any{
		"initiative_id": p.initiative.ID, "title": subject + " count",
	})
	p.task = mcpResult(t, cs, "task_create", map[string]any{
		"milestone_id": p.milestone.ID, "title": "Count each " + subject,
	})
	if p.task.Status != "PROPOSED" {
		t.Errorf("new task is %s", p.task.Status)
	}
	mustMCPCall(t, cs, "task_update", map[string]any{
		"id": p.task.ID, "description": "Count each " + subject + " at dawn.",
		"acceptance_criteria": "The " + subject + " count is recorded.",
	})
	mustMCPCall(t, cs, "task_set_status", map[string]any{"id": p.task.ID, "status": "TODO"})
	if got := mcpResult(t, cs, "task_get", map[string]any{"id": p.task.ID}); got.Status != "TODO" {
		t.Errorf("promoted task is %s", got.Status)
	}
	return p
}

// awaitMCPSearch searches until every ID is among the hits, and returns that answer.
func (h *hosted) awaitMCPSearch(cs *mcp.ClientSession, ids []string) string {
	h.t.Helper()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(waitLimit)
	for {
		// An error is answered until something is embedded.
		text, failed, err := mcpCall(h.t, cs, "search", map[string]any{"query": "nesting sites"})
		if err != nil {
			h.t.Fatalf("search: %v\n%s", err, h.serve.log)
		}
		if !failed {
			var v struct {
				Mode string
				Hits []mcpItem
			}
			if err := json.Unmarshal([]byte(text), &v); err != nil || v.Mode != "vector" {
				h.t.Fatalf("search = %s, %v; want a vector search", text, err)
			}
			missing := slices.ContainsFunc(ids, func(id string) bool {
				return !slices.ContainsFunc(v.Hits, func(hit mcpItem) bool { return hit.ID == id })
			})
			if !missing {
				return text
			}
		}
		select {
		case <-tick.C:
		case <-deadline:
			h.t.Fatalf("%v not all found, the last answer %s:\n%s", ids, text, h.serve.log)
		}
	}
}

// mcpOffer returns the names of the tools, of those marked read-only, and of the
// prompts that cs is offered.
func mcpOffer(t *testing.T, cs *mcp.ClientSession) (tools, readOnly, prompts []string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), waitLimit)
	defer cancel()
	listedTools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range listedTools.Tools {
		tools = append(tools, tool.Name)
		if tool.Annotations != nil && tool.Annotations.ReadOnlyHint {
			readOnly = append(readOnly, tool.Name)
		}
	}
	listedPrompts, err := cs.ListPrompts(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, prompt := range listedPrompts.Prompts {
		prompts = append(prompts, prompt.Name)
	}
	slices.Sort(tools)
	slices.Sort(readOnly)
	slices.Sort(prompts)
	return tools, readOnly, prompts
}

func mcpReceivePrompt(t *testing.T, cs *mcp.ClientSession) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), waitLimit)
	defer cancel()
	res, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: "receive", Arguments: map[string]string{}})
	if err != nil {
		return "", err
	}
	var text strings.Builder
	for _, m := range res.Messages {
		if tc, ok := m.Content.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	return text.String(), nil
}

func wantNoneOf(t *testing.T, where, text, word string) {
	t.Helper()
	if strings.Contains(strings.ToLower(text), strings.ToLower(word)) {
		t.Errorf("%s shows %q of another project: %s", where, word, text)
	}
}

func TestServeHostedMCP(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ protocol, negotiated string }{
		"newest protocol": {"", mcp.SupportedProtocolVersions()[0]},
		"older protocol":  {"2025-03-26", "2025-03-26"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testServeHostedMCP(t, tt.protocol, tt.negotiated)
		})
	}
}

func testServeHostedMCP(t *testing.T, protocol, negotiated string) {
	t.Helper()
	h := &hosted{serverEnv: newServerEnv(t)}
	h.rt.Environ = []string{
		"RALPH_EMBEDDINGS__PROVIDER=ollama",
		"RALPH_EMBEDDINGS__OLLAMA__BASE_URL=" + newFakeOllama(t).URL,
	}
	keys := map[string]identity.NewKey{}
	for _, slug := range []string{"alpha", "beta"} {
		h.mustRun("project", "create", slug)
	}
	for _, g := range []struct{ principal, project, role string }{
		{"alice", "alpha", "write"}, {"carol", "alpha", "read"}, {"bob", "beta", "write"},
	} {
		h.mustRun("principal", "add", g.principal)
		h.mustRun("grant", "set", g.principal, g.project, g.role)
		keys[g.principal] = h.createKey(g.principal)
	}
	h.start(nil)

	writer := h.connectMCP("alpha", keys["alice"], protocol)
	reader := h.connectMCP("alpha", keys["carol"], protocol)
	other := h.connectMCP("beta", keys["bob"], protocol)
	for _, cs := range []*mcp.ClientSession{writer, reader, other} {
		if got := cs.InitializeResult().ProtocolVersion; got != negotiated {
			t.Errorf("protocol %q, want %q", got, negotiated)
		}
	}
	for principal, slug := range map[string]string{"alice": "beta", "carol": "beta", "bob": "alpha"} {
		if _, err := h.dialMCP(slug, keys[principal], protocol); err == nil ||
			!strings.Contains(err.Error(), http.StatusText(http.StatusNotFound)) {
			t.Errorf("%s on %s: %v, want not found", principal, slug, err)
		}
	}

	writerTools, writerReads, writerPrompts := mcpOffer(t, writer)
	readerTools, _, readerPrompts := mcpOffer(t, reader)
	if !slices.Equal(readerTools, writerReads) || len(writerTools) <= len(readerTools) {
		t.Errorf("a read key lists %v, a write key %v of which %v only read", readerTools, writerTools, writerReads)
	}
	for _, checkout := range []string{"import_queue", "milestone_drift", "milestone_reconcile"} {
		if slices.Contains(writerTools, checkout) {
			t.Errorf("%s is listed", checkout)
		}
	}
	if want := []string{"articulate", "receive", "search", "status"}; !slices.Equal(writerPrompts, want) {
		t.Errorf("a write key's prompts = %v, want %v", writerPrompts, want)
	}
	if want := []string{"search", "status"}; !slices.Equal(readerPrompts, want) {
		t.Errorf("a read key's prompts = %v, want %v", readerPrompts, want)
	}
	if text, err := mcpReceivePrompt(t, writer); err != nil || !strings.Contains(text, "--project alpha") {
		t.Errorf("receive prompt = %q, %v; want one naming the project", text, err)
	}
	if _, err := mcpReceivePrompt(t, reader); err == nil {
		t.Error("a read key got the receive prompt")
	}

	// Every title and text of a project names its bird.
	heron := receiveMCP(t, writer, "heron")
	otter := receiveMCP(t, other, "otter")
	if text, failed, err := mcpCall(t, reader, "task_set_status",
		map[string]any{"id": heron.task.ID, "status": "CANCELLED"}); err == nil {
		t.Errorf("a read key's write = %q, %v, want unknown tool", text, failed)
	}

	h.awaitMCPSearch(writer, heron.ids())
	wantNoneOf(t, "beta's search", h.awaitMCPSearch(other, otter.ids()), "heron")
	// Once both projects are indexed.
	wantNoneOf(t, "alpha's search", h.awaitMCPSearch(reader, heron.ids()), "otter")

	for _, side := range []struct {
		cs           *mcp.ClientSession
		own, foreign string
		foreignIDs   planned
	}{{writer, "heron", "otter", otter}, {reader, "heron", "otter", otter}, {other, "otter", "heron", heron}} {
		for _, tool := range []string{"status", "initiative_list", "milestone_list", "task_list", "doc_list"} {
			text := mustMCPCall(t, side.cs, tool, nil)
			if !strings.Contains(text, side.own) {
				t.Errorf("%s shows nothing of its own project: %s", tool, text)
			}
			wantNoneOf(t, tool, text, side.foreign)
		}
		wantNoneOf(t, "project_get", mustMCPCall(t, side.cs, "project_get", nil), side.foreign)
		for tool, id := range map[string]string{
			"initiative_get": side.foreignIDs.initiative.ID,
			"doc_get":        side.foreignIDs.document.ID,
			"milestone_get":  side.foreignIDs.milestone.ID,
			"task_get":       side.foreignIDs.task.ID,
		} {
			text, failed, err := mcpCall(t, side.cs, tool, map[string]any{"id": id})
			if err != nil || !failed || !strings.Contains(text, "not found") {
				t.Errorf("%s of another project's %s = %q, %v, want not found", tool, id, text, err)
			}
			wantNoneOf(t, tool, text, side.foreign)
		}
	}
	if text, failed, err := mcpCall(t, other, "task_set_status",
		map[string]any{"id": heron.task.ID, "status": "CANCELLED"}); err != nil || !failed {
		t.Errorf("a write to another project's task = %q, %v, want an error", text, err)
	}
	if got := mcpResult(t, writer, "task_get", map[string]any{"id": heron.task.ID}); got.Status != "TODO" {
		t.Errorf("task is %s after refused writes, want TODO", got.Status)
	}

	h.mustRun("key", "revoke", keys["alice"].Prefix, "--yes")
	if _, _, err := mcpCall(t, writer, "task_quick", map[string]any{"title": "After revocation"}); err == nil ||
		!strings.Contains(err.Error(), http.StatusText(http.StatusUnauthorized)) {
		t.Errorf("a call with a revoked key: %v, want unauthorized", err)
	}
	if _, err := h.dialMCP("alpha", keys["alice"], protocol); err == nil ||
		!strings.Contains(err.Error(), http.StatusText(http.StatusUnauthorized)) {
		t.Errorf("connecting with a revoked key: %v, want unauthorized", err)
	}
	if got := mustMCPCall(t, reader, "task_list", nil); strings.Contains(got, "After revocation") {
		t.Errorf("a revoked key wrote: %s", got)
	}
	mustMCPCall(t, other, "status", nil)

	h.stop()
	log := h.serve.log.String()
	for principal, key := range keys {
		if strings.Contains(log, key.Secret[strings.LastIndex(key.Secret, "_")+1:]) {
			t.Errorf("the log holds the key of %s:\n%s", principal, log)
		}
	}
}
