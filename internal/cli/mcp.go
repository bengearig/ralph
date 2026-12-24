package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/mcpserver"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/version"
)

func (b *builder) mcpCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "mcp",
		Short: "Serve the project's store to an agent harness over MCP (stdio)",
		Long: `Runs an MCP server on stdin/stdout for the project in the current directory.
Agent harnesses launch it themselves; ` + "`" + names.Binary + " init`" + ` registers it with Claude Code.
In a connected clone it works on the server's project. When the server is not approved on this machine
or the API key is missing, it still starts and every tool call reports why. In a loop's session it does not
start unless the server answers, so that the loop counts no failure against the task.
Logs go to stderr because stdout carries the protocol.`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{annotationSkipAuto: "true", annotationAllowUnready: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			fresh := b.freshness(cmd)
			if fresh.warning != "" {
				_, _ = fmt.Fprintln(b.rt.Err, fresh.warning)
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				if err := a.checkLoopSession(ctx); err != nil {
					return err
				}
				if a.unready != nil {
					_, _ = fmt.Fprintf(a.rt.Err, "%s: %v\n", names.Binary, a.unready)
				}
				srv := mcpserver.New(a.application, version.Get().Version, newLogger(a.rt.Err, a.cfg.Log), mcpserver.Options{
					Connected:          connected(a.cfg),
					Unavailable:        a.unready,
					ConfirmOutline:     a.cfg.Receive.ConfirmOutline,
					Notice:             instructionNotice(fresh),
					ProjectRoot:        a.projectDir,
					ImportMaxFileBytes: a.cfg.Import.MaxFileBytes,
					DriftInput: func(ctx context.Context, id int64) (drift.Input, error) {
						return drift.NewInput(ctx, a.application, a.cfg, a.projectDir, id)
					},
				})
				return srv.Run(ctx, &mcp.IOTransport{Reader: io.NopCloser(a.rt.In), Writer: nopWriteCloser{a.rt.Out}})
			})
		},
	}
}

// checkLoopSession fails in a loop's session of a connected clone that cannot
// reach its plan. A session without the tools leaves its task IN_PROGRESS,
// where one that starts with failing tools would count against it.
func (a *app) checkLoopSession(ctx context.Context) error {
	if !connected(a.cfg) {
		return nil
	}
	scope, err := loopScope(a.rt, a.projectDir, a.cfg)
	if err != nil || scope == nil {
		return err
	}
	if a.unready != nil {
		return a.unready
	}
	if _, err := a.application.GetProject(ctx); err != nil {
		return fmt.Errorf("the loop session cannot reach its plan: %w", err)
	}
	return nil
}

// nopWriteCloser leaves the process's standard output open when the session ends.
type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
