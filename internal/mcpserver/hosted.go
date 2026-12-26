package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"runtime/debug"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/publicerr"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/workflow"
)

// hostedInstructions are the instructions of a server without a checkout, one
// that reads only when opts.NoWrite is set.
func hostedInstructions(opts Options) string {
	loop := "Development is `" + names.Binary + " loop`, run by the user in a clone connected to this project (`" +
		workflow.ConnectCommand(opts.ProjectSlug) + "`)"
	if opts.NoWrite {
		return instructionsIntro +
			"This server is read-only for this project: your key may only read it, or the project is archived. Nothing here can change the plan.\n\n" +
			instructionsModel +
			"- Tasks start PROPOSED, are TODO once they can be implemented and verified, and IDs look like I-1, M-2, T-3, D-4.\n" +
			"- " + loop + ".\n" +
			"- Archived initiatives and documents are hidden; list them with include_archived.\n" +
			"- The status and search workflows are available as MCP prompts of the same names; run one when the user asks for that phase. " +
			"This server has no checkout, so importing files and reconciling drift are not offered here."
	}
	return instructionsIntro + instructionsModel + instructionsPlanning +
		"- " + loop + "; it works TODO tasks in position order. " + instructionsRules +
		"- The receive, articulate, status and search workflows are available as MCP prompts of the same names; run one when the user asks for that phase. " +
		"This server has no checkout: importing files and reconciling a milestone's drift are not offered here, and neither is opening pull requests. " +
		"The user does these in a connected clone, with that clone's `" + names.Binary + " mcp` server or with `" +
		names.Binary + " milestone reconcile` and `" + names.Binary + " pr create`."
}

// reworded is an error with a message for a client that has no checkout.
type reworded struct {
	msg   string
	cause error
}

func (e reworded) Error() string { return e.msg }
func (e reworded) Unwrap() error { return e.cause }

var (
	unarchiveCommand = regexp.MustCompile(` \(` + names.Binary + ` (?:doc unarchive D|initiative unarchive I)-\d+\)`)
	reindexCommand   = regexp.MustCompile(`run "` + names.Binary + ` [^"]*"`)
)

func (t *tools) askToReindex(msg string) string {
	return reindexCommand.ReplaceAllLiteralString(msg, "ask the server's administrator to run `"+workflow.ReindexCommand(t.project)+"`")
}

// hostedToolError is toolError for a client that has no checkout.
func hostedToolError(err error) error {
	switch {
	case errors.Is(err, looplock.ErrLoopRunning):
		return fmt.Errorf("%w (wait for the run to finish; if no run of it is left, the user releases the claim with "+
			"`%s loop release <M-n or T-n>` in a clone connected to the project)", err, names.Binary)
	case errors.Is(err, service.ErrArchived):
		return toolError(reworded{unarchiveCommand.ReplaceAllLiteralString(err.Error(), ""), err})
	}
	return toolError(err)
}

func (t *tools) toolError(err error) error {
	if t.hosted {
		return hostedToolError(err)
	}
	return toolError(err)
}

// hider keeps the text of unexpected errors from a hosted client, and logs it.
type hider struct {
	log       *slog.Logger
	project   string
	requestID string
}

func (h *hider) internal() error {
	if h.requestID == "" {
		return errors.New(publicerr.MessageInternal)
	}
	return fmt.Errorf("%s (request ID %s)", publicerr.MessageInternal, h.requestID)
}

func (h *hider) record(ctx context.Context, msg string, attrs ...any) {
	// A cancelled request's client is gone, and its failure is not one of the server.
	if errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	h.log.ErrorContext(ctx, msg, append(attrs, "project", h.project, "request_id", h.requestID)...)
}

// public is err, a public error, without its private parts, which are logged.
func (h *hider) public(ctx context.Context, err error, attrs ...any) error {
	msg := publicerr.Message(err)
	if msg == err.Error() {
		return err
	}
	h.record(ctx, "request failed", append(attrs, "error", err)...)
	return reworded{msg, err}
}

func (h *hider) tool(ctx context.Context, tool string, err error) error {
	if publicerr.Is(err) {
		return h.public(ctx, err, "tool", tool)
	}
	h.record(ctx, "request failed", "error", err, "tool", tool)
	return h.internal()
}

// middleware covers what hider.tool does not: a panic, which would stop the
// process since the SDK does not recover one, and an error the SDK returns
// itself or from a prompt. The SDK's protocol errors pass.
func (h *hider) middleware(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (res mcp.Result, err error) {
		attrs := []any{"method", method}
		switch p := req.GetParams().(type) {
		case *mcp.CallToolParamsRaw:
			attrs = append(attrs, "tool", p.Name)
		case *mcp.GetPromptParams:
			attrs = append(attrs, "prompt", p.Name)
		}
		defer func() {
			if v := recover(); v != nil {
				h.record(ctx, "panic serving request", append(attrs, "panic", v, "stack", string(debug.Stack()))...)
				res, err = nil, h.internal()
			}
		}()
		res, err = next(ctx, method, req)
		var protocol *jsonrpc.Error
		if err == nil || errors.As(err, &protocol) {
			return res, err
		}
		if publicerr.Is(err) {
			return res, h.public(ctx, err, attrs...)
		}
		h.record(ctx, "request failed", append(attrs, "error", err)...)
		return nil, h.internal()
	}
}
