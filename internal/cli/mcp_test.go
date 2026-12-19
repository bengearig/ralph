package cli

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/names"
)

func TestMCPCommandServesStdio(t *testing.T) {
	t.Parallel()
	rt, _, errOut := testRuntime(t)
	initProject(t, rt)

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var raw strings.Builder
	rt.In = inR
	rt.Out = outW
	done := make(chan error, 1)
	go func() {
		err := Execute(context.Background(), rt, []string{"mcp"})
		_ = outW.Close()
		done <- err
	}()

	tee := io.TeeReader(outR, &raw)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).
		Connect(ctx, &mcp.IOTransport{Reader: io.NopCloser(tee), Writer: inW}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tl, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(tl.Tools, func(tool *mcp.Tool) bool { return tool.Name == "status" }) {
		t.Errorf("tools = %v, want status among them", tl.Tools)
	}

	if err := inW.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("mcp returned %v, want nil", err)
		}
	case <-ctx.Done():
		t.Fatal("mcp did not return after the client disconnected")
	}
	_ = cs.Close()

	for _, line := range strings.Split(strings.TrimSpace(raw.String()), "\n") {
		if !strings.HasPrefix(line, "{") || !strings.Contains(line, `"jsonrpc":"2.0"`) {
			t.Errorf("standard output carried a non-protocol line: %q", line)
		}
	}
	if strings.Contains(raw.String(), "level=") {
		t.Errorf("logs reached standard output: %q", raw.String())
	}
	if !strings.Contains(errOut.String(), "server run start") {
		t.Errorf("standard error = %q, want the server's logs", errOut.String())
	}
}

func TestMCPCommandNeedsProject(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	err := Execute(context.Background(), rt, []string{"mcp"})
	if err == nil || !strings.Contains(err.Error(), names.Binary+" init") {
		t.Fatalf("err = %v, want the init hint", err)
	}
	if out.Len() != 0 {
		t.Errorf("standard output = %q, want empty", out.String())
	}
}
