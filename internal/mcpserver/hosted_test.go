package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/service"
)

var (
	hostedWrite = Options{Hosted: true, ProjectSlug: "alpha", RequestID: "req-1"}
	hostedRead  = Options{Hosted: true, ProjectSlug: "alpha", RequestID: "req-1", NoWrite: true}

	localOnly = []string{"import_queue", "milestone_drift", "milestone_reconcile", "/ralph:", "ralph index"}
)

// failingApp fails status and search with its errors.
type failingApp struct {
	application.Application
	status error
	search error
	found  service.SearchView
}

func (a failingApp) Status(context.Context, int64, service.ListOptions) (service.StatusView, error) {
	return service.StatusView{}, a.status
}

func (a failingApp) Search(context.Context, service.SearchInput) (service.SearchView, error) {
	return a.found, a.search
}

func connectApp(t *testing.T, app application.Application, log *slog.Logger, opts Options) *mcp.ClientSession {
	t.Helper()
	ctx := t.Context()
	srvT, cliT := mcp.NewInMemoryTransports()
	ss, err := New(app, "dev", log, opts).Connect(ctx, srvT, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, cliT, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func promptNames(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()
	res, err := cs.ListPrompts(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range res.Prompts {
		out = append(out, p.Name)
	}
	slices.Sort(out)
	return out
}

func getPrompt(t *testing.T, cs *mcp.ClientSession, name string) string {
	t.Helper()
	res, err := cs.GetPrompt(t.Context(), &mcp.GetPromptParams{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	return promptText(t, res)
}

func TestPromptsPerServerKind(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	for name, k := range map[string]struct {
		opts Options
		want []string
	}{
		"stdio":        {Options{}, []string{"articulate", "import", "receive", "reconcile", "search", "status"}},
		"hosted write": {hostedWrite, []string{"articulate", "receive", "search", "status"}},
		"hosted read":  {hostedRead, []string{"search", "status"}},
		"no checkout":  {Options{NoCheckout: true}, []string{"articulate", "receive", "search", "status"}},
		"no write":     {Options{NoWrite: true}, []string{"reconcile", "search", "status"}},
		"neither":      {Options{NoWrite: true, NoCheckout: true}, []string{"search", "status"}},
		"hosted alone": {Options{Hosted: true}, []string{"articulate", "receive", "search", "status"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cs := connect(t, svc, "dev", k.opts)
			if got := promptNames(t, cs); !slices.Equal(got, k.want) {
				t.Errorf("prompts = %v, want %v", got, k.want)
			}
			instructions := cs.InitializeResult().Instructions
			for _, prompt := range []string{"import", "reconcile"} {
				if k.opts.Hosted && strings.Contains(instructions, "the "+prompt+" ") {
					t.Errorf("instructions offer the %s prompt: %s", prompt, instructions)
				}
			}
		})
	}
}

func TestHostedSurfaceNamesNothingLocal(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	for name, opts := range map[string]Options{"hosted write": hostedWrite, "hosted read": hostedRead} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cs := connect(t, svc, "dev", opts)
			texts := map[string]string{"instructions": cs.InitializeResult().Instructions}
			for tool, def := range listTools(t, cs) {
				texts["tool "+tool] = toolJSON(t, def)
			}
			res, err := cs.ListPrompts(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range res.Prompts {
				raw, err := json.Marshal(p)
				if err != nil {
					t.Fatal(err)
				}
				texts["prompt "+p.Name] = string(raw) + getPrompt(t, cs, p.Name)
			}
			for where, text := range texts {
				for _, bad := range localOnly {
					if strings.Contains(text, bad) {
						t.Errorf("%s mentions %q", where, bad)
					}
				}
			}
		})
	}
}

func TestHostedInstructions(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	flat := func(opts Options) string {
		return strings.Join(strings.Fields(connect(t, svc, "dev", opts).InitializeResult().Instructions), " ")
	}
	write := flat(hostedWrite)
	for _, want := range []string{
		"Development is `ralph loop`, run by the user in a clone connected to this project (`ralph connect <url> --project alpha`); it works TODO tasks in position order.",
		"The receive, articulate, status and search workflows are available",
		"importing files and reconciling a milestone's drift are not offered here, and neither is opening pull requests",
		"`ralph milestone reconcile` and `ralph pr create`",
		"Promote a task to TODO only when",
	} {
		if !strings.Contains(write, want) {
			t.Errorf("write instructions lack %q: %s", want, write)
		}
	}
	if strings.Contains(write, "read-only for this project") {
		t.Errorf("write instructions say read-only: %s", write)
	}
	read := flat(hostedRead)
	for _, want := range []string{
		"This server is read-only for this project: your key may only read it, or the project is archived. Nothing here can change the plan.",
		"(`ralph connect <url> --project alpha`).",
		"The status and search workflows are available",
	} {
		if !strings.Contains(read, want) {
			t.Errorf("read instructions lack %q: %s", want, read)
		}
	}
	for _, bad := range []string{"Promote", "the receive", "articulate", "Receive plans", "Deleting"} {
		if strings.Contains(strings.SplitN(read, "Human review.", 2)[1], bad) {
			t.Errorf("read instructions mention %q: %s", bad, read)
		}
	}
	noticed := hostedRead
	noticed.Notice = "NOTICE"
	if got := flat(noticed); !strings.HasSuffix(got, " NOTICE") {
		t.Errorf("notice lost: %s", got)
	}
}

func TestHostedPromptsUseTheServerKind(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	write, read := connect(t, svc, "dev", hostedWrite), connect(t, svc, "dev", hostedRead)
	if got := getPrompt(t, write, "status"); !strings.Contains(got, "`articulate`") {
		t.Errorf("write status: %s", got)
	}
	if got := getPrompt(t, read, "status"); strings.Contains(got, "`articulate`") || !strings.Contains(got, "someone with write access") {
		t.Errorf("read status: %s", got)
	}
	if got := getPrompt(t, write, "receive"); !strings.Contains(got, "--project alpha") {
		t.Errorf("receive lacks the project: %s", got)
	}
}

func TestHostedToolWording(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	full := listTools(t, connect(t, svc, "dev", Options{}))
	hosted := listTools(t, connect(t, svc, "dev", hostedWrite))
	if got, want := slices.Sorted(maps.Keys(hosted)), slices.Sorted(slices.Values(slices.Concat(readTools, writeTools))); !slices.Equal(got, want) {
		t.Errorf("tools = %v, want %v", got, want)
	}
	const claimed = "a `ralph loop` run holds a claim"
	wording := map[string]string{
		"milestone_get":        "waiting_on is not reported here; `ralph loop` in a connected clone checks them",
		"project_get":          "with `ralph project repo` in a clone connected to the project, not through this server",
		"search":               "When the server's embeddings.provider is none it is keyword-only",
		"initiative_delete":    claimed + " on one of its milestones",
		"initiative_archive":   claimed + " on one of its milestones",
		"initiative_unarchive": claimed + " on one of its milestones",
		"milestone_delete":     claimed + " on it",
		"task_delete":          claimed + " on its milestone",
		"task_convert":         claimed + " on it",
		"note_delete":          claimed + " on the note's milestone",
	}
	for name, tool := range hosted {
		want, reworded := wording[name]
		if reworded != (tool.Description != full[name].Description) {
			t.Errorf("%s: reworded = %v: %s", name, !reworded, tool.Description)
		}
		if reworded && !strings.Contains(tool.Description, want) {
			t.Errorf("%s lacks %q: %s", name, want, tool.Description)
		}
	}

	schema := func(tool *mcp.Tool) string {
		raw, err := json.Marshal(tool.OutputSchema)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	want := strings.Replace(schema(full["milestone_get"]),
		"unsatisfied dependencies and why; omitted when none or when git cannot be checked",
		"not reported by this server, which has no checkout", 1)
	if got := schema(hosted["milestone_get"]); got != want || want == schema(full["milestone_get"]) {
		t.Errorf("milestone_get output schema:\n%s\nwant:\n%s", got, want)
	}
}

func TestUnexpectedErrorIsHiddenFromHostedClients(t *testing.T) {
	t.Parallel()
	app := failingApp{status: errors.New("secret driver failure")}

	var log bytes.Buffer
	res := callStatus(t, connectApp(t, app, slog.New(slog.NewJSONHandler(&log, nil)), hostedWrite), nil)
	if !res.IsError || errText(res) != "internal error (request ID req-1)" {
		t.Errorf("hosted: %q", errText(res))
	}
	for _, want := range []string{`"msg":"request failed"`, `"error":"secret driver failure"`, `"tool":"status"`, `"project":"alpha"`, `"request_id":"req-1"`} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log lacks %s: %s", want, log.String())
		}
	}

	res = callStatus(t, connectApp(t, app, nil, Options{Hosted: true}), nil)
	if errText(res) != "internal error" {
		t.Errorf("without a request ID: %q", errText(res))
	}

	res = callStatus(t, connectApp(t, app, nil, Options{}), nil)
	if !res.IsError || errText(res) != "secret driver failure" {
		t.Errorf("stdio: %q", errText(res))
	}
}

func TestKnownErrorsReachHostedClients(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	ini, err := svc.CreateInitiative(t.Context(), service.InitiativeInput{Title: "Alpha"})
	if err != nil {
		t.Fatal(err)
	}
	cs := connect(t, svc, "dev", hostedWrite)
	text := func(name string, args map[string]any) string {
		res := callTool(t, cs, name, args)
		if !res.IsError {
			t.Fatalf("%s: no error", name)
		}
		return errText(res)
	}
	for _, c := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"task_get", map[string]any{"id": "T-9"}, "find valid IDs"},
		{"task_get", map[string]any{"id": "nine"}, `"nine" is not a task ID`},
		{"task_get", map[string]any{}, `validating "arguments"`},
		{"doc_create", map[string]any{"kind": "poem", "title": "t"}, "unknown document kind"},
		{"initiative_create", map[string]any{"title": " "}, "invalid input"},
	} {
		if got := text(c.tool, c.args); !strings.Contains(got, c.want) {
			t.Errorf("%s %v: %q lacks %q", c.tool, c.args, got, c.want)
		}
	}
	// The test service has no search index, which is the server's configuration.
	if got := text("search", map[string]any{"query": "q"}); got != "internal error (request ID req-1)" {
		t.Errorf("search without an index: %q", got)
	}

	if _, err := svc.ArchiveInitiative(t.Context(), 1, service.DocumentChoice{}); err != nil {
		t.Fatal(err)
	}
	got := text("initiative_update", map[string]any{"id": ini.ID, "title": "Beta"})
	if want := "I-1 is archived; unarchive it first (unarchive it first if the user wants to change it)"; got != want {
		t.Errorf("archived initiative: %q, want %q", got, want)
	}
}

func TestHostedArchivedDocumentHint(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	if _, err := svc.CreateDocument(t.Context(), service.DocumentInput{Kind: "note", Title: "Doc"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ArchiveDocument(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"id": "D-1", "title": "Other"}
	const hint = " (unarchive it first if the user wants to change it)"
	got := errText(callTool(t, connect(t, svc, "dev", hostedWrite), "doc_update", args))
	if want := "D-1 is archived; unarchive it first" + hint; got != want {
		t.Errorf("hosted: %q, want %q", got, want)
	}
	got = errText(callTool(t, connect(t, svc, "dev", Options{}), "doc_update", args))
	if want := "D-1 is archived; unarchive it first (ralph doc unarchive D-1)" + hint; got != want {
		t.Errorf("stdio: %q, want %q", got, want)
	}
}

func TestHostedToolErrorKeepsItsCause(t *testing.T) {
	t.Parallel()
	for _, sentinel := range []error{looplock.ErrLoopRunning, service.ErrArchived, domain.ErrInvalid} {
		if got := hostedToolError(fmt.Errorf("asking: %w", sentinel)); !errors.Is(got, sentinel) {
			t.Errorf("errors.Is(%v, %v) = false", got, sentinel)
		}
	}
	if got := hostedToolError(nil); got != nil {
		t.Errorf("hostedToolError(nil) = %v", got)
	}
}

func TestHostedLoopRunningHint(t *testing.T) {
	t.Parallel()
	app := failingApp{status: fmt.Errorf("busy: %w", looplock.ErrLoopRunning)}
	got := errText(callStatus(t, connectApp(t, app, nil, hostedWrite), nil))
	if !strings.Contains(got, "`ralph loop release <M-n or T-n>` in a clone connected to the project") || strings.Contains(got, "stop it") {
		t.Errorf("hosted: %q", got)
	}
}

func TestHostedSearchNamesTheAdministrator(t *testing.T) {
	t.Parallel()
	const reindex = "ask the server's administrator to run `ralph server reindex alpha`"
	const who = " (tell the user; the server's administrator looks after its search index)"
	args := map[string]any{"query": "q"}
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"not indexed": {
			fmt.Errorf("%w %q; run %q", search.ErrNotIndexed, "m", "ralph server reindex --all"),
			`nothing is embedded for the configured model "m"; ` + reindex + who,
		},
		"embedder": {
			fmt.Errorf("%w: run `ollama pull m`", embed.ErrUnavailable),
			embed.ErrUnavailable.Error() + ": run `ollama pull m`" + who,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cs := connectApp(t, failingApp{search: c.err}, nil, hostedRead)
			if got := errText(callTool(t, cs, "search", args)); got != c.want {
				t.Errorf("error = %q, want %q", got, c.want)
			}
		})
	}
	t.Run("prompt", func(t *testing.T) {
		t.Parallel()
		got := getPrompt(t, connectApp(t, failingApp{}, nil, hostedRead), "search")
		if !strings.Contains(got, "`ralph server reindex alpha`") {
			t.Errorf("search prompt lacks the reindex command: %s", got)
		}
	})
	t.Run("warning", func(t *testing.T) {
		t.Parallel()
		app := failingApp{found: service.SearchView{Mode: search.ModeVector, Hits: []service.HitView{},
			Warnings: []string{`2 chunk(s) are not embedded yet and were not searched; run "ralph server reindex --all"`}}}
		res := callTool(t, connectApp(t, app, nil, hostedRead), "search", args)
		raw, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var v service.SearchView
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		if want := "2 chunk(s) are not embedded yet and were not searched; " + reindex; len(v.Warnings) != 1 || v.Warnings[0] != want {
			t.Errorf("warnings = %q, want %q", v.Warnings, want)
		}
	})
}

func TestHostedReadServerRefusesARegisteredWriteTool(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		opts Options
		runs bool
	}{
		"hosted read":  {hostedRead, false},
		"hosted write": {hostedWrite, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			srv := New(newTestService(t), "dev", nil, c.opts)
			var ran atomic.Bool
			mcp.AddTool(srv, &mcp.Tool{Name: "stray_write"},
				func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
					ran.Store(true)
					return &mcp.CallToolResult{}, nil, nil
				})
			srvT, cliT := mcp.NewInMemoryTransports()
			ss, err := srv.Connect(ctx, srvT, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = ss.Close() })
			cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, cliT, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cs.Close() })

			_, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "stray_write"})
			if refused := err != nil && strings.Contains(err.Error(), `unknown tool "stray_write"`); refused == c.runs {
				t.Errorf("error = %v, want refused %v", err, !c.runs)
			}
			if ran.Load() != c.runs {
				t.Errorf("ran = %v, want %v", ran.Load(), c.runs)
			}
			if res := callStatus(t, cs, nil); res.IsError {
				t.Errorf("status: %s", errText(res))
			}
		})
	}
}

func TestHostedPanicDoesNotStopTheServer(t *testing.T) {
	t.Parallel()
	var log bytes.Buffer
	// The embedded nil interface makes every other method panic.
	app := failingApp{status: errors.New("x")}
	cs := connectApp(t, app, slog.New(slog.NewJSONHandler(&log, nil)), hostedWrite)
	_, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "project_get"})
	if err == nil || !strings.Contains(err.Error(), "internal error (request ID req-1)") || strings.Contains(err.Error(), "nil pointer") {
		t.Errorf("error = %v", err)
	}
	for _, want := range []string{`"msg":"panic serving request"`, `"tool":"project_get"`, "nil pointer", `"stack":`} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log lacks %s: %s", want, log.String())
		}
	}
	if res := callStatus(t, cs, nil); !res.IsError {
		t.Error("the session did not survive")
	}
}

func TestHiderMiddleware(t *testing.T) {
	t.Parallel()
	protocol := &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "unknown tool"}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for name, c := range map[string]struct {
		ctx    context.Context
		err    error
		want   string
		logged bool
	}{
		"protocol":  {t.Context(), protocol, "unknown tool", false},
		"known":     {t.Context(), domain.ErrInvalid, domain.ErrInvalid.Error(), false},
		"other":     {t.Context(), errors.New("secret"), "internal error", true},
		"cancelled": {cancelled, errors.New("secret"), "internal error", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var log bytes.Buffer
			h := &hider{log: slog.New(slog.NewTextHandler(&log, nil))}
			next := func(context.Context, string, mcp.Request) (mcp.Result, error) { return nil, c.err }
			req := &mcp.GetPromptRequest{Params: &mcp.GetPromptParams{Name: "status"}}
			_, err := h.middleware(next)(c.ctx, "prompts/get", req)
			if err == nil || err.Error() != c.want {
				t.Errorf("error = %v, want %q", err, c.want)
			}
			if logged := strings.Contains(log.String(), "prompt=status"); logged != c.logged {
				t.Errorf("logged = %v: %s", logged, log.String())
			}
		})
	}
}
