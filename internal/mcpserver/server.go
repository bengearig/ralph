// Package mcpserver exposes the service layer as MCP tools so an agent
// harness can read and write initiatives, documents, milestones, and tasks.
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/importer"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/remote"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

const instructions = instructionsIntro + instructionsModel + instructionsPlanning +
	"- The loop works TODO tasks in position order. " + instructionsRules +
	"- The workflows are available as MCP prompts of the same names; run one when the user asks for that phase."

const instructionsIntro = names.Binary + ` stores the plan for work following the RALPH method:
Receive instructions → Articulate a solution → Loop over tasks → Pull request → Human review.

`

const instructionsModel = `- An initiative holds one set of received instructions (its brief) plus its documents and milestones.
- Documents capture architecture, design, decisions, and reference material, project-wide or per initiative.
- A milestone is an ordered group of tasks and becomes one branch and, by default, one pull request.
`

const instructionsPlanning = `- Receive plans at a high level: milestones and unplanned PROPOSED tasks (a title and maybe a summary).
  Articulate works out each task's details with the user and promotes it.
- Tasks start PROPOSED. Promote a task to TODO only when it has a description and acceptance criteria
  that a fresh agent with no other context could implement and verify.
`

const instructionsRules = `Use BLOCKED (with a reason) or PROPOSED to kick work back
  instead of guessing. IDs look like I-1, M-2, T-3, D-4.
- Search before writing new documents or tasks, to build on what already exists.
- Deleting is for mistakes such as duplicates and needs the user's agreement; CANCELLED is the normal way to drop work.
- Archived initiatives and documents are hidden and read-only; list them with include_archived.
`

// Options configures tool behavior that comes from configuration.
type Options struct {
	// ConfirmOutline is receive.confirm_outline: whether Receive asks before creating a new initiative's outline.
	ConfirmOutline bool
	// Notice is appended to the server instructions, after a blank line, when non-empty.
	Notice string
	// ProjectRoot is the project directory that import paths are relative to.
	ProjectRoot string
	// ImportMaxFileBytes is import.max_file_bytes: the largest file import_queue accepts.
	ImportMaxFileBytes int
	// Lister lists the files of an imported directory; nil means importer.GitLister{}.
	Lister importer.FileLister
	// DriftInput builds the drift check input for a milestone. Nil disables milestone_drift and milestone_reconcile.
	// It is not used with NoCheckout.
	DriftInput func(ctx context.Context, milestoneID int64) (drift.Input, error)
	// Connected says the plan is on a server, which runs what a local project
	// runs itself.
	Connected bool
	// Unavailable, when set, is why the plan cannot be reached: every tool call
	// reports it, and svc is not used and may be nil.
	Unavailable error
	// NoWrite leaves out the tools that change the plan and need no checkout.
	NoWrite bool
	// NoCheckout leaves out the tools that need the files or git of a checkout,
	// and keeps the others from running git.
	NoCheckout bool
	// Hosted selects the server of a hosted endpoint: its wording, no checkout
	// whatever NoCheckout says, and no text of an unexpected error.
	Hosted bool
	// ProjectSlug is the hosted server's project, named in its wording and logs.
	ProjectSlug string
	// RequestID identifies the hosted server's request in a hidden error and its log record.
	RequestID string
	// SchemaCache, when set, spares servers that share it from rebuilding the tool schemas.
	SchemaCache *mcp.SchemaCache
}

// New builds an MCP server over svc. A nil log discards the SDK's logs.
func New(svc application.Application, version string, log *slog.Logger, opts Options) *mcp.Server {
	ins := instructions
	if opts.Hosted {
		opts.NoCheckout = true
		ins = hostedInstructions(opts)
	}
	if opts.Notice != "" {
		ins += "\n\n" + opts.Notice
	}
	var unavailable error
	if opts.Unavailable != nil {
		unavailable = fmt.Errorf("%w (tell the user; once it is fixed they need to restart this session or reconnect the %s MCP server, "+
			"and there is no local copy of the plan to work from instead)", opts.Unavailable, names.MCPServerName)
		ins += "\n\nThe plan cannot be reached, so every tool fails: " + unavailable.Error()
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	var capabilities *mcp.ServerCapabilities
	if opts.Hosted {
		// A hosted server lasts one request, so it has no change to announce, and
		// a subscription to changes would hold its request open.
		capabilities = &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}, Prompts: &mcp.PromptCapabilities{}}
	}
	s := mcp.NewServer(&mcp.Implementation{Name: names.MCPServerName, Title: "RALPH workflow store", Version: version}, &mcp.ServerOptions{
		Capabilities: capabilities,
		Instructions: ins,
		Logger:       log,
		SchemaCache:  opts.SchemaCache,
	})
	t := &tools{hosted: opts.Hosted, project: opts.ProjectSlug, connected: opts.Connected, svc: svc, confirmOutline: opts.ConfirmOutline, projectRoot: opts.ProjectRoot, importMaxBytes: opts.ImportMaxFileBytes, lister: opts.Lister, driftInput: opts.DriftInput}
	if opts.NoCheckout {
		t.driftInput = nil
	}
	ts := toolset{server: s, noWrite: opts.NoWrite, noCheckout: opts.NoCheckout, reads: map[string]bool{}}
	var hidden *hider
	if opts.Hosted {
		hidden = &hider{log: log, project: opts.ProjectSlug, requestID: opts.RequestID}
		ts.hide = hidden.tool
	}
	if err := t.register(ts); err != nil {
		panic(err)
	}
	registerPrompts(ts, opts)
	if opts.Hosted && opts.NoWrite {
		s.AddReceivingMiddleware(refuseAllToolsBut(ts.reads))
	}
	if hidden != nil {
		s.AddReceivingMiddleware(hidden.middleware)
	}
	if unavailable != nil {
		s.AddReceivingMiddleware(refuseToolCalls(unavailable))
	}
	return s
}

// refuseToolCalls answers every tool call with err, before the tool runs.
func refuseToolCalls(err error) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != "tools/call" {
				return next(ctx, method, req)
			}
			res := &mcp.CallToolResult{}
			res.SetError(err)
			return res, nil
		}
	}
}

// refuseAllToolsBut keeps a call from running a tool that is not in reads, even
// one that is registered. It answers as the SDK does for an unregistered tool.
func refuseAllToolsBut(reads map[string]bool) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/call" {
				var name string
				if p, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok && p != nil {
					name = p.Name
				}
				if !reads[name] {
					return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf("unknown tool %q", name)}
				}
			}
			return next(ctx, method, req)
		}
	}
}

// capability is what a tool needs, which decides the servers that offer it.
type capability int

const (
	// capRead changes nothing and needs only the plan; every server has it.
	capRead capability = iota
	// capWrite changes the plan and needs only the plan.
	capWrite
	// capCheckout needs the files or git of a checkout, whether or not it writes.
	capCheckout
)

type toolset struct {
	server              *mcp.Server
	noWrite, noCheckout bool
	// reads collects the names of the registered capRead tools.
	reads map[string]bool
	// hide, when set, replaces a tool's error with what the client may see.
	hide func(ctx context.Context, tool string, err error) error
}

func (ts toolset) offers(c capability) bool {
	switch c {
	case capRead:
		return true
	case capWrite:
		return !ts.noWrite
	case capCheckout:
		return !ts.noCheckout
	}
	return false
}

func addTool[In, Out any](ts toolset, c capability, tool *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	if !ts.offers(c) {
		return
	}
	if ts.hide != nil {
		inner := h
		h = func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
			res, out, err := inner(ctx, req, in)
			if err != nil {
				err = ts.hide(ctx, tool.Name, err)
			}
			return res, out, err
		}
	}
	if c == capRead {
		ts.reads[tool.Name] = true
	}
	mcp.AddTool(ts.server, tool, h)
}

type tools struct {
	svc            application.Application
	confirmOutline bool
	projectRoot    string
	importMaxBytes int
	lister         importer.FileLister
	driftInput     func(ctx context.Context, milestoneID int64) (drift.Input, error)
	connected      bool
	hosted         bool
	// project is the hosted server's project slug.
	project string
}

// claimed says, in a tool description, what makes a change wait for a loop.
func (t *tools) claimed() string {
	if t.hosted {
		return "a `" + names.Binary + " loop` run holds a claim"
	}
	return "a loop is running"
}

// describe picks a tool description's wording.
func (t *tools) describe(local, hosted string) string {
	if t.hosted {
		return hosted
	}
	return local
}

// toolError rewrites service errors into guidance an agent can act on.
func toolError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrNotFound):
		return fmt.Errorf("%w (find valid IDs with initiative_list, milestone_list, task_list, or doc_list)", err)
	case errors.Is(err, store.ErrConflict):
		return fmt.Errorf("%w (choose a different slug or omit it to derive one)", err)
	case errors.Is(err, service.ErrNeedsForce):
		return fmt.Errorf("%w (ask the user before retrying with force: true)", err)
	case errors.Is(err, service.ErrArchived):
		return fmt.Errorf("%w (unarchive it first if the user wants to change it)", err)
	case errors.Is(err, looplock.ErrLoopRunning):
		return fmt.Errorf("%w (wait for the loop to finish or stop it)", err)
	case errors.Is(err, remote.ErrUnreachable):
		return fmt.Errorf("%w (tell the user; there is no local copy of the plan to work from instead. "+
			"Once the server answers, read what you were changing before trying a change again)", err)
	case errors.Is(err, remote.ErrUnauthenticated):
		return fmt.Errorf("%w (tell the user; after they set a current key they need to restart this session)", err)
	case errors.Is(err, remote.ErrVersionMismatch):
		return fmt.Errorf("%w (tell the user; after they install a matching version they need to restart this session)", err)
	}
	return err
}

func parseOptionalID(k domain.Kind, s string) (int64, error) {
	if strings.TrimSpace(s) == "" {
		return 0, nil
	}
	return domain.ParseID(k, s)
}

func boolPtr(b bool) *bool { return &b }

// All tools act only on the project's store.
func readOnly(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true, OpenWorldHint: boolPtr(false)}
}

func write(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, DestructiveHint: boolPtr(false), OpenWorldHint: boolPtr(false)}
}

func destructive(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, DestructiveHint: boolPtr(true), OpenWorldHint: boolPtr(false)}
}

const deletePolicy = "Deletes are permanent. To drop work, use task_set_status with CANCELLED instead. " +
	"Delete only mistakes such as duplicates or wrongly created items, and only after the user has agreed. "

const archivePolicy = "Archiving is reversible, unlike deleting; prefer it for work that is finished or no longer relevant. "

const forcePolicy = "Never pass force without the user's explicit approval. "

func (t *tools) register(ts toolset) error {
	addTool(ts, capRead, &mcp.Tool{Name: "status", Annotations: readOnly("Status"),
		Description: "Summarize progress: per initiative, its milestones with derived status and task counts. Tasks outside any initiative (one-off tasks) are listed apart, in one_off_tasks; a one-off task has one_off true and no milestone_id. Archived initiatives are hidden unless include_archived is set."}, t.status)
	if err := t.registerPlanning(ts); err != nil {
		return err
	}
	t.registerTasks(ts)
	t.registerKnowledge(ts)
	t.registerImports(ts)
	t.registerDrift(ts)
	return nil
}
