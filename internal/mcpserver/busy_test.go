package mcpserver

import (
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/postgres"
	"github.com/bengearig/ralph/internal/store/postgres/postgrestest"
)

func TestToolsReportABusyPostgresDatabase(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	url, schema := postgrestest.Schema(t)
	options := []postgres.Option{postgres.WithSchema(schema), postgres.WithMaxConns(postgrestest.MaxConns)}
	if _, err := postgres.Migrate(ctx, url, append(options, postgres.WithLockTimeout(postgrestest.MigrateLockTimeout))...); err != nil {
		t.Fatal(err)
	}
	open := func(more ...postgres.Option) *postgres.Store {
		st, err := postgres.Open(ctx, url, append(more, options...)...)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		return st
	}
	writer, st := open(), open(postgres.WithLockTimeout(50*time.Millisecond))
	p, err := store.EnsureProject(ctx, writer, "alpha", "Project")
	if err != nil {
		t.Fatal(err)
	}
	svc, err := service.New(st, service.Options{ProjectID: p.Project.ID})
	if err != nil {
		t.Fatal(err)
	}
	cs := connect(t, svc, "dev", Options{})

	err = writer.InTx(ctx, func(store.Store) error {
		res := callTool(t, cs, "initiative_create", map[string]any{"title": "Alpha"})
		if !res.IsError || len(res.Content) != 1 {
			t.Fatalf("initiative_create = %+v, want a tool error", res)
		}
		if text, ok := res.Content[0].(*mcp.TextContent); !ok || !strings.Contains(text.Text, store.ErrBusy.Error()) {
			t.Errorf("initiative_create error = %+v, want it to report the database busy", res.Content[0])
		}
		if res := callStatus(t, cs, map[string]any{}); res.IsError {
			t.Errorf("status while another process writes: %+v", res.Content[0])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
