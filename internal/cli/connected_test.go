package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/fscheck"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/remote"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/version"
)

// connectedEnv is a clone connected to a server, with no database of its own.
func connectedEnv(t *testing.T) *connectEnv {
	t.Helper()
	e := newConnectEnv(t)
	e.mustJoin()
	e.rt.DetectFileSystem = func(path string) (fscheck.Info, error) {
		t.Errorf("the file system of %s was checked", path)
		return fscheck.Info{}, nil
	}
	return e
}

// command runs any command of the clone and returns its standard output.
func (e *connectEnv) command(args ...string) (string, error) {
	e.t.Helper()
	return e.commandContext(context.Background(), nil, args...)
}

// commandContext is command under ctx, copying standard error to watch when it
// is not nil.
func (e *connectEnv) commandContext(ctx context.Context, watch io.Writer, args ...string) (string, error) {
	e.t.Helper()
	var out, errOut bytes.Buffer
	rt := e.rt
	rt.Out, rt.Err = &out, &errOut
	if watch != nil {
		rt.Err = io.MultiWriter(&errOut, watch)
	}
	b := newBuilder(rt)
	b.buildVersion = e.build
	if e.configure != nil {
		e.configure(b)
	}
	err := b.execute(ctx, args)
	e.out, e.errOut = out.String(), errOut.String()
	if strings.Contains(e.out+e.errOut, e.key) || err != nil && strings.Contains(err.Error(), e.key) {
		e.t.Errorf("%v shows the key", args)
	}
	return e.out, err
}

func (e *connectEnv) ok(args ...string) string {
	e.t.Helper()
	out, err := e.command(args...)
	if err != nil {
		e.t.Fatalf("%v: %v\n%s", args, err, e.errOut)
	}
	return out
}

// noDatabase requires that the clone has no file a database would make.
func (e *connectEnv) noDatabase() {
	e.t.Helper()
	got, err := filepath.Glob(filepath.Join(e.dir, ".ralph", "*.db*"))
	if err != nil || len(got) != 0 {
		e.t.Errorf("database files = %v, %v; want none", got, err)
	}
}

func wantOutput(t *testing.T, out string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(out, part) {
			t.Errorf("output lacks %q:\n%s", part, out)
		}
	}
}

func TestConnectedClonePlanningRoundTrip(t *testing.T) {
	t.Parallel()
	e := connectedEnv(t)

	e.ok("initiative", "create", "Widgets", "--brief", "Make widgets.")
	e.ok("milestone", "create", "I-1", "Build them")
	e.ok("task", "create", "M-1", "First widget", "--description", "Make one.")
	e.ok("task", "update", "T-1", "--criteria", "It exists.")
	e.ok("task", "status", "T-1", "TODO")
	e.ok("task", "note", "T-1", "from a connected clone")
	wantOutput(t, e.ok("task", "next", "M-1"), "First widget")
	wantOutput(t, e.ok("task", "show", "T-1"), "from a connected clone", "TODO")
	wantOutput(t, e.ok("milestone", "show", "M-1"), "Build them", "First widget")
	wantOutput(t, e.ok("initiative", "show", "I-1"), "Make widgets.", "M-1")
	wantOutput(t, e.ok("status"), "Widgets", "M-1")
	wantOutput(t, e.ok("task", "quick", "Fix the hinge"), "T-2")
	wantOutput(t, e.ok("status"), "Fix the hinge")

	e.ok("doc", "create", "Widget design", "--kind", "design", "--body", "Widgets have sprockets.", "--initiative", "I-1")
	wantOutput(t, e.ok("doc", "show", "D-1"), "Widgets have sprockets.")
	wantOutput(t, e.ok("doc", "list"), "Widget design")
	wantOutput(t, e.ok("search", "sprockets"), "D-1", "keyword")

	wantOutput(t, e.ok("project", "show"), "alpha", "widget")
	e.ok("webhook", "add", "ci", "https://hooks.example.test/ralph", "--secret-env", "HOOK_SECRET")
	if strings.Contains(e.errOut, "HOOK_SECRET") {
		t.Errorf("the clone's environment was judged:\n%s", e.errOut)
	}
	wantOutput(t, e.ok("webhook", "list"), "ci")

	e.ok("task", "delete", "T-2", "--yes")
	if out := e.ok("status"); strings.Contains(out, "Fix the hinge") {
		t.Errorf("the deleted task is listed:\n%s", out)
	}
	if _, err := e.command("task", "show", "T-99"); err == nil {
		t.Error("a missing task was shown")
	}
	e.noDatabase()
}

func TestConnectedCloneSearchNamesTheServerReindex(t *testing.T) {
	t.Parallel()
	// With no processor nothing is embedded, so the embedder is never called.
	e := newConnectEnv(t, "RALPH_EMBEDDINGS__PROVIDER=ollama")
	e.mustJoin()
	e.ok("doc", "create", "Migrations", "--kind", "note", "--body", "text")

	_, err := e.command("search", "migrations")
	const want = `run "ralph server reindex --all"`
	if !errors.Is(err, search.ErrNotIndexed) || !strings.Contains(err.Error(), want) {
		t.Errorf("search = %v, want search.ErrNotIndexed saying %s", err, want)
	}
}

func TestConnectedCloneImports(t *testing.T) {
	t.Parallel()
	e := connectedEnv(t)
	e.write("notes/one.md", "# One\n\nThe first note.\n")
	e.write("notes/two.md", "# Two\n\nThe second note.\n")

	wantOutput(t, e.ok("import", "--file", "notes/one.md"), "notes/one.md")
	wantOutput(t, e.ok("import", "--file", "notes/two.md", "--as-new"), "notes/two.md", "D-1")
	wantOutput(t, e.ok("doc", "show", "D-1"), "The second note.")
	e.noDatabase()
}

func TestConnectedCloneReceivesAnIssue(t *testing.T) {
	t.Parallel()
	e := connectedEnv(t)
	e.tracker.Set(receiveRef, receiveIssue(issuetracker.StateOpen))

	wantOutput(t, e.ok("receive", "--issue", "owner/repo#12", "--task", "--no-session"),
		"created T-1 from owner/repo#12 (https://github.com/owner/repo/issues/12)", "/ralph:articulate T-1")
	wantOutput(t, e.ok("task", "show", "T-1"), "Add widgets", "Make them.")
	wantOutput(t, e.ok("source", "check", "T-1"), "T-1")
	wantOutput(t, e.ok("source", "refresh", "T-1"), "T-1 owner/repo#12")

	second := receiveRef
	second.Number = 13
	issue := receiveIssue(issuetracker.StateOpen)
	issue.URL = "https://github.com/owner/repo/issues/13"
	e.tracker.Set(second, issue)
	wantOutput(t, e.ok("receive", "--issue", "owner/repo#13", "--no-session"),
		"created I-", "from owner/repo#13 (https://github.com/owner/repo/issues/13)", "/ralph:receive I-")
	wantOutput(t, e.ok("source", "check"), "T-1", "I-")
	e.noDatabase()
}

// A database that is there, or settings that only a database uses, change nothing.
func TestConnectedCloneOpensNoDatabase(t *testing.T) {
	t.Parallel()
	e := connectedEnv(t)
	e.write(".ralph/ralph.db", "not a database")
	before := e.files()

	e.ok("status")
	e.ok("task", "quick", "One")
	wantOutput(t, e.ok("init"), ".gitignore", "unchanged")
	wantOutput(t, e.ok("init", "--force"), "kept")
	if after := e.files(); !maps.Equal(before, after) {
		t.Errorf("the files changed:\nbefore %v\nafter  %v", before, after)
	}

	e.write(".ralph/config.yaml", e.read(".ralph/config.yaml")+"storage:\n  driver: postgres\n")
	e.ok("status")
}

func TestInitInAConnectedClone(t *testing.T) {
	t.Parallel()
	e := connectedEnv(t)
	for _, p := range append(integrationPaths(), ".gitignore") {
		if err := os.Remove(filepath.Join(e.dir, filepath.FromSlash(p))); err != nil {
			t.Fatal(err)
		}
	}
	// No approval and no key are needed.
	e.configDir, e.rt.Environ = t.TempDir(), nil

	out := e.ok("init", "--dry-run")
	if strings.Contains(out, "ralph.db") {
		t.Errorf("dry run names a database:\n%s", out)
	}
	e.ok("init")
	for _, p := range integrationPaths() {
		if _, err := os.Stat(filepath.Join(e.dir, filepath.FromSlash(p))); err != nil {
			t.Error(err)
		}
	}
	if got, want := e.read(".gitignore"), "/.ralph/clone_id\n/.ralph/unreported.json\n"; got != want {
		t.Errorf(".gitignore = %q, want %q", got, want)
	}
	e.noDatabase()
}

func TestConnectedCloneRefusals(t *testing.T) {
	t.Parallel()
	e := connectedEnv(t)
	before := e.files()
	requests := e.requests.Load()
	commands := [][]string{
		{"plan", "import"},
		{"plan", "status"},
		{"plan", "rebuild"},
		{"migrate", "poc", "--from", "missing.db"},
		{"migrate", "verify", "--from", "missing.db"},
	}
	for _, args := range commands {
		_, err := e.command(args...)
		if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "is local only") {
			t.Errorf("%v: %v", args, err)
		}
	}
	if after := e.files(); !maps.Equal(before, after) {
		t.Errorf("the files changed:\nbefore %v\nafter  %v", before, after)
	}
	if n := e.requests.Load(); n != requests {
		t.Errorf("%d requests were sent", n-requests)
	}

	serverDoes := [][]string{
		{"process"},
		{"process", "--once"},
		{"process", "status"},
		{"index"},
		{"index", "--rebuild"},
	}
	for _, args := range serverDoes {
		_, err := e.command(args...)
		// ErrInvalid exits 1.
		if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "the server does this") ||
			!strings.Contains(err.Error(), `an administrator can run "ralph server reindex alpha"`) {
			t.Errorf("%v: %v", args, err)
		}
	}
	if after := e.files(); !maps.Equal(before, after) {
		t.Errorf("the files changed:\nbefore %v\nafter  %v", before, after)
	}
	if n := e.requests.Load(); n != requests {
		t.Errorf("%d requests were sent", n-requests)
	}

	var marked []string
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Annotations[annotationNotConnected] != "" {
			marked = append(marked, c.CommandPath())
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(newBuilder(e.rt).root)
	var tried []string
	for _, args := range slices.Concat(commands, serverDoes) {
		cmd, _, err := newBuilder(e.rt).root.Find(args)
		if err != nil {
			t.Fatal(err)
		}
		tried = append(tried, cmd.CommandPath())
	}
	slices.Sort(marked)
	slices.Sort(tried)
	if tried = slices.Compact(tried); !slices.Equal(marked, tried) {
		t.Errorf("marked commands = %v, tried %v", marked, tried)
	}
}

func TestConnectedCloneNeedsApprovalAndKey(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change func(*connectEnv)
		want   error
		says   string
	}{
		"not approved": {func(e *connectEnv) { e.configDir = e.t.TempDir() }, remote.ErrNotApproved, "ralph connect"},
		"no key":       {func(e *connectEnv) { e.rt.Environ = nil }, domain.ErrInvalid, "RALPH_API_KEY"},
		"changed URL": {func(e *connectEnv) {
			e.rt.Environ = append(e.rt.Environ, "RALPH_REMOTE__URL=https://elsewhere.example.test")
		}, remote.ErrNotApproved, "elsewhere.example.test"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := connectedEnv(t)
			c.change(e)
			requests := e.requests.Load()
			_, err := e.command("status")
			if !errors.Is(err, c.want) || !strings.Contains(err.Error(), c.says) {
				t.Errorf("status: %v, want %v saying %q", err, c.want, c.says)
			}

			cs, stop := e.mcp()
			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "status", Arguments: map[string]any{}})
			if err != nil {
				t.Fatal(err)
			}
			if got := toolText(res); !res.IsError || !strings.Contains(got, c.says) || !strings.Contains(got, "restart") {
				t.Errorf("status tool: error %v, %q", res.IsError, got)
			}
			if got := cs.InitializeResult().Instructions; !strings.Contains(got, c.says) {
				t.Errorf("instructions lack %q:\n%s", c.says, got)
			}
			if log := stop(); !strings.Contains(log, c.says) {
				t.Errorf("standard error lacks %q:\n%s", c.says, log)
			}
			if n := e.requests.Load(); n != requests {
				t.Errorf("%d requests were sent", n-requests)
			}
			e.noDatabase()
		})
	}
}

func TestConnectedCloneUnreachableServer(t *testing.T) {
	t.Parallel()
	e := connectedEnv(t)
	e.write("note.md", "A note.\n")
	// Nothing listens on the port of a server that has closed.
	srv := httptest.NewServer(http.NotFoundHandler())
	gone := srv.URL
	srv.Close()
	e.rt.Environ = append(e.rt.Environ, "RALPH_REMOTE__URL="+gone)
	if err := remote.NewApprovals(e.configDir).Add(gone, "RALPH_API_KEY"); err != nil {
		t.Fatal(err)
	}
	before := e.files()

	for _, args := range [][]string{
		{"status"}, {"task", "quick", "One"}, {"search", "note"}, {"import", "--file", "note.md"},
		{"receive", "--issue", "owner/repo#12"},
	} {
		_, err := e.command(args...)
		// Any other error exits 1.
		if !errors.Is(err, remote.ErrUnreachable) || !strings.Contains(err.Error(), "cannot reach the ralph server at "+gone) {
			t.Errorf("%v: %v", args, err)
		}
	}
	if after := e.files(); !maps.Equal(before, after) {
		t.Errorf("the files changed:\nbefore %v\nafter  %v", before, after)
	}

	cs, stop := e.mcp()
	defer stop()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "status", Arguments: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if got := toolText(res); !res.IsError || !strings.Contains(got, "cannot reach") || !strings.Contains(got, "tell the user") {
		t.Errorf("status tool: error %v, %q", res.IsError, got)
	}
}

// mcp starts "ralph mcp" in the clone. stop ends it and returns its standard error.
func (e *connectEnv) mcp() (*mcp.ClientSession, func() string) {
	t := e.t
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var errOut bytes.Buffer
	rt := e.rt
	rt.In, rt.Out, rt.Err = inR, outW, &errOut
	b := newBuilder(rt)
	b.buildVersion = e.build
	done := make(chan error, 1)
	go func() {
		err := b.execute(context.Background(), []string{"mcp"})
		_ = outW.Close()
		done <- err
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).
		Connect(ctx, &mcp.IOTransport{Reader: io.NopCloser(outR), Writer: inW}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return cs, func() string {
		t.Helper()
		_ = inW.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("mcp returned %v", err)
			}
		case <-ctx.Done():
			t.Fatal("mcp did not return after the client disconnected")
		}
		_ = cs.Close()
		return errOut.String()
	}
}

func toolText(res *mcp.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		if text, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, text.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// call calls a tool that must succeed and returns its structured result.
func call(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any) string {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("%s: %s", tool, toolText(res))
	}
	data, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestConnectedCloneMCP(t *testing.T) {
	t.Parallel()
	e := connectedEnv(t)
	e.write("note.md", "A note.\n")
	gitIn(t, e.dir, "-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "start")
	e.ok("project", "repo", "add", "other", "--remote-url", "https://git.example.test/acme/other.git")

	cs, stop := e.mcp()
	call(t, cs, "initiative_create", map[string]any{"title": "Widgets", "brief": "Make widgets."})
	call(t, cs, "milestone_create", map[string]any{"initiative_id": "I-1", "title": "Here"})
	call(t, cs, "milestone_create", map[string]any{"initiative_id": "I-1", "title": "There", "repository": "other"})
	call(t, cs, "task_create", map[string]any{"milestone_id": "M-1", "title": "First", "description": "Do it.", "acceptance_criteria": "Done."})
	call(t, cs, "task_set_status", map[string]any{"id": "T-1", "status": "TODO"})
	wantOutput(t, call(t, cs, "task_next", map[string]any{"milestone_id": "M-1"}), "First")
	call(t, cs, "doc_create", map[string]any{"title": "Design", "kind": "design", "body": "Sprockets."})
	wantOutput(t, call(t, cs, "search", map[string]any{"query": "sprockets"}), "D-1")
	wantOutput(t, call(t, cs, "project_get", map[string]any{}), "widget", "other")
	call(t, cs, "import_queue", map[string]any{"paths": []string{"note.md"}})
	wantOutput(t, call(t, cs, "import_get", map[string]any{"path": "note.md"}), "A note.")
	wantOutput(t, call(t, cs, "milestone_drift", map[string]any{"milestone_id": "M-1"}), "branch_missing", "refs/heads/main", "ralph/here")

	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "milestone_drift", Arguments: map[string]any{"milestone_id": "M-2"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := toolText(res); !res.IsError || !strings.Contains(got, `"other"`) || !strings.Contains(got, `"widget"`) {
		t.Errorf("drift of another repository: error %v, %q", res.IsError, got)
	}
	stop()

	// A clone of the other repository works its milestones, not the primary's.
	e.write(".ralph/config.yaml", strings.Replace(e.read(".ralph/config.yaml"), "repository: widget", "repository: other", 1))
	cs, stop = e.mcp()
	defer stop()
	wantOutput(t, call(t, cs, "milestone_drift", map[string]any{"milestone_id": "M-2"}), "branch_missing", "ralph/there")
	res, err = cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "milestone_drift", Arguments: map[string]any{"milestone_id": "M-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Error("drift of the primary's milestone succeeded in a clone of another repository")
	}
	e.noDatabase()
}

func TestConnectedCloneVersionMismatch(t *testing.T) {
	t.Parallel()
	e := connectedEnv(t)
	e.build = version.Info{Version: "v9.9.9"}

	if _, err := e.command("status"); !errors.Is(err, remote.ErrVersionMismatch) {
		t.Errorf("status: %v", err)
	}
	cs, stop := e.mcp()
	defer stop()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "status", Arguments: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if got := toolText(res); !res.IsError || !strings.Contains(got, "ralph update --version v1.2.3") || !strings.Contains(got, "restart") {
		t.Errorf("status tool: error %v, %q", res.IsError, got)
	}
}

func TestConnectedCloneWithoutARepositoryName(t *testing.T) {
	t.Parallel()
	e := connectedEnv(t)
	e.ok("initiative", "create", "Widgets")
	e.ok("milestone", "create", "I-1", "Here")
	e.write(".ralph/config.yaml", strings.Replace(e.read(".ralph/config.yaml"), "  repository: widget\n", "", 1))

	_, err := e.command("milestone", "reconcile", "M-1")
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "ralph connect") {
		t.Errorf("reconcile: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.dir, ".ralph", "loop.lock")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("loop.lock: %v", err)
	}
	wantOutput(t, e.ok("status"), "Widgets")
}
