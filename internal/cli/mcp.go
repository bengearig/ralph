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
or the API key is missing, it still starts and every tool call reports why.
Logs go to stderr because stdout carries the protocol.`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{annotationSkipAuto: "true", annotationAllowUnready: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			fresh := b.freshness(cmd)
			if fresh.warning != "" {
				_, _ = fmt.Fprintln(b.rt.Err, fresh.warning)
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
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

// nopWriteCloser leaves the process's standard output open when the session ends.
type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
