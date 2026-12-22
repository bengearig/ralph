package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/loop"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

// scopeEnv is a project with milestones M-1 and M-2, as seen outside a loop.
func scopeEnv(t *testing.T) *planEnv {
	t.Helper()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Init")
	e.mustRun("milestone", "create", "I-1", "Looped")
	e.mustRun("milestone", "create", "I-1", "Other")
	return e
}

func (e *planEnv) store() string { return config.StoreIdentity(e.rt.WorkDir, &config.Config{}) }

func (e *planEnv) mark(value string) {
	e.rt.Environ = []string{names.LoopSessionEnv + "=" + value}
}

// mcpSession serves `ralph mcp` for the runtime and connects a client to it.
func (e *planEnv) mcpSession() *mcp.ClientSession {
	e.t.Helper()
	rt := e.rt
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	rt.In, rt.Out, rt.Err = inR, outW, io.Discard
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	done := make(chan error, 1)
	go func() {
		err := Execute(ctx, rt, []string{"mcp"})
		_ = outW.CloseWithError(err)
		done <- err
	}()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).
		Connect(ctx, &mcp.IOTransport{Reader: outR, Writer: inW}, nil)
	if err != nil {
		cancel()
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() {
		defer cancel()
		_ = cs.Close()
		_ = inW.Close()
		select {
		case err := <-done:
			if err != nil {
				e.t.Errorf("mcp returned %v", err)
			}
		case <-ctx.Done():
			e.t.Error("mcp did not return after the client disconnected")
		}
	})
	return cs
}

// scopeCall returns whether the tool call succeeded and the text of its result.
func scopeCall(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (bool, string) {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	return !res.IsError, text.String()
}

func TestLoopSessionLimitsCreation(t *testing.T) {
	t.Parallel()
	e := scopeEnv(t)
	e.mark(loop.SessionMarker(e.store(), 1, false))

	for _, args := range [][]string{
		{"task", "quick", "Quick"},
		{"task", "create", "M-2", "Elsewhere"},
		{"milestone", "create", "I-1", "New"},
		{"initiative", "create", "New"},
	} {
		_, err := e.run(args...)
		requireExitOne(t, err)
		if !errors.Is(err, service.ErrOutsideLoop) || !strings.Contains(err.Error(), "M-1") {
			t.Errorf("%v: error = %v, want ErrOutsideLoop naming M-1", args, err)
		}
	}
	e.mustRun("task", "create", "M-1", "Found by CLI")

	cs := e.mcpSession()
	for name, args := range map[string]map[string]any{
		"task_quick":  {"title": "Quick"},
		"task_create": {"milestone_id": "M-2", "title": "Elsewhere"},
	} {
		if ok, text := scopeCall(t, cs, name, args); ok || !strings.Contains(text, "task_create") || !strings.Contains(text, "M-1") {
			t.Errorf("%s: ok = %t, %q; want a refusal naming task_create in M-1", name, ok, text)
		}
	}
	if ok, text := scopeCall(t, cs, "task_create", map[string]any{"milestone_id": "M-1", "title": "Found by MCP"}); !ok {
		t.Errorf("task_create in the looped milestone: %s", text)
	}

	var tasks []service.TaskView
	e.mustJSON(&tasks, "task", "list")
	var titles []string
	for _, v := range tasks {
		titles = append(titles, v.Title)
	}
	if got := strings.Join(titles, ", "); got != "Found by CLI, Found by MCP" {
		t.Errorf("tasks = %q, want only those in the looped milestone", got)
	}
}

func TestLoopSessionOneOff(t *testing.T) {
	t.Parallel()
	e := scopeEnv(t)
	e.mark(loop.SessionMarker(e.store(), 1, true))

	for _, args := range [][]string{
		{"task", "quick", "Quick"},
		{"task", "create", "M-1", "New"},
	} {
		if _, err := e.run(args...); !errors.Is(err, service.ErrOutsideLoop) || !strings.Contains(err.Error(), "task_add_note") {
			t.Errorf("%v: error = %v, want ErrOutsideLoop naming task_add_note", args, err)
		}
	}
}

func TestLoopSessionDoesNotLimitOtherStores(t *testing.T) {
	t.Parallel()
	for name, mark := range map[string]func(*planEnv){
		"no marker": func(*planEnv) {},
		"another store": func(e *planEnv) {
			e.mark(loop.SessionMarker(filepath.Join(e.t.TempDir(), names.ProjectDir, "ralph.db"), 1, false))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := scopeEnv(t)
			mark(e)

			e.mustRun("task", "quick", "Quick")
			e.mustRun("task", "create", "M-2", "Elsewhere")
			e.mustRun("task", "create", "M-1", "Here")

			cs := e.mcpSession()
			for tool, args := range map[string]map[string]any{
				"task_quick":  {"title": "Quick by MCP"},
				"task_create": {"milestone_id": "M-2", "title": "Elsewhere by MCP"},
			} {
				if ok, text := scopeCall(t, cs, tool, args); !ok {
					t.Errorf("%s: %s", tool, text)
				}
			}
		})
	}
}

func TestLoopSessionMarkerForSymlinkedProject(t *testing.T) {
	t.Parallel()
	e := scopeEnv(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(e.rt.WorkDir, link); err != nil {
		t.Skip("symlinks are not available:", err)
	}
	e.mark(loop.SessionMarker(e.store(), 1, false))
	e.rt.WorkDir = link

	if _, err := e.run("task", "quick", "Quick"); !errors.Is(err, service.ErrOutsideLoop) {
		t.Errorf("error = %v, want ErrOutsideLoop", err)
	}
}

func TestLoopSessionMarkerUnreadable(t *testing.T) {
	t.Parallel()
	e := scopeEnv(t)
	e.mark("garbled@" + e.store())

	_, err := e.run("task", "create", "M-1", "New")
	requireExitOne(t, err)
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), names.LoopSessionEnv) {
		t.Errorf("error = %v, want one naming %s", err, names.LoopSessionEnv)
	}
}

func TestLoopSessionRefusesReceiveBeforeReading(t *testing.T) {
	t.Parallel()
	for _, extra := range [][]string{nil, {"--task"}} {
		t.Run(strings.Join(append([]string{"receive"}, extra...), " "), func(t *testing.T) {
			t.Parallel()
			e, _, fk := receiveEnv(t, issuetracker.StateOpen)
			fk.SetReadError(receiveRef, errors.New("the tracker was read"))
			e.mark(loop.SessionMarker(e.store(), 1, false))
			b := newBuilder(e.rt)
			b.tracker = fk

			_, err := e.runWith(b, append([]string{"receive", "--issue", "owner/repo#12"}, extra...)...)
			if !errors.Is(err, service.ErrOutsideLoop) {
				t.Errorf("error = %v, want ErrOutsideLoop", err)
			}
		})
	}
}
