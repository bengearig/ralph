package harness

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"

	"github.com/bengearig/ralph/internal/config"
)

// ErrToolsUnavailable means the session could not reach ralph's MCP server,
// so the agent could neither read its task nor report a status.
var ErrToolsUnavailable = errors.New("ralph tools unavailable in the harness session")

// EventKind classifies progress events.
type EventKind int

const (
	// EventText is something the agent said.
	EventText EventKind = iota
	// EventTool is a tool the agent called.
	EventTool
	// EventInfo is a note from the harness adapter itself.
	EventInfo
)

// Event is one line of progress.
type Event struct {
	Kind EventKind
	Text string
}

// Request is one headless harness invocation.
type Request struct {
	Step    string
	Model   string
	Prompt  string
	WorkDir string
	// Env holds "NAME=value" entries that add to, or replace, those of this
	// process's environment.
	Env []string
	// Transcript receives the harness's raw output; nil discards it.
	Transcript io.Writer
	// OnEvent receives progress as it happens; nil ignores it.
	OnEvent func(Event)
}

// Result is the outcome of a session that ran.
type Result struct {
	ExitCode  int
	SessionID string
	// Completed reports whether the harness emitted a final result.
	Completed bool
	IsError   bool
	// Subtype is the harness's result classification, such as "success" or
	// "error_max_budget_usd".
	Subtype  string
	Summary  string
	CostUSD  float64
	Turns    int
	Duration time.Duration
}

// Harness runs an agent non-interactively.
type Harness interface {
	Name() string
	// Command returns the argv that Run would execute. The prompt is
	// delivered on stdin, so it is not part of the argv.
	Command(req Request) []string
	// Run executes one session. It returns an error only when the session
	// could not do any work: it failed to start, the context was cancelled,
	// or ErrToolsUnavailable. Failures inside a session are in the Result.
	Run(ctx context.Context, req Request) (Result, error)
}

// LaunchRequest is one interactive harness session.
type LaunchRequest struct {
	// Prompt is the session's initial prompt.
	Prompt  string
	WorkDir string
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
}

// Interactive is implemented by harnesses that can hand the terminal to a
// session; callers skip a harness that does not implement it.
type Interactive interface {
	// LaunchCommand returns the argv that Launch would execute.
	LaunchCommand(req LaunchRequest) []string
	// Launch runs the session with the request's streams attached and returns
	// its exit code. The error wraps exec.ErrNotFound when the binary cannot
	// be found, and is non-nil only when the session did not run to an exit.
	Launch(ctx context.Context, req LaunchRequest) (exitCode int, err error)
}

// Factory builds a harness from configuration.
type Factory func(cfg *config.Config) (Harness, error)

var (
	runnersMu sync.RWMutex
	runners   = map[string]Factory{}
)

// Register makes a harness available under name. It panics on a duplicate
// name, which is a programming error.
func Register(name string, f Factory) {
	runnersMu.Lock()
	defer runnersMu.Unlock()
	if _, dup := runners[name]; dup {
		panic("harness: duplicate registration of " + name)
	}
	runners[name] = f
}

// New builds the named harness.
func New(name string, cfg *config.Config) (Harness, error) {
	runnersMu.RLock()
	f, ok := runners[name]
	runnersMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("unknown harness %q (registered: %v)", name, Names())
	}
	return f(cfg)
}

// Names lists the registered harnesses, sorted.
func Names() []string {
	runnersMu.RLock()
	defer runnersMu.RUnlock()
	out := make([]string, 0, len(runners))
	for n := range runners {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// ForStep builds the harness configured for step. The caller passes the
// resolved model in Request.Model.
func ForStep(cfg *config.Config, step config.Step) (Harness, config.StepResolution, error) {
	res, err := cfg.ResolveStep(step)
	if err != nil {
		return nil, res, err
	}
	h, err := New(res.Harness, cfg)
	return h, res, err
}
