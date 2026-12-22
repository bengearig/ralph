// Package executor is the port the loop engine uses to reach the place where
// an agent works: a git work tree and a way to run one agent session in it.
package executor

import (
	"context"
	"io"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/harness"
)

// Session is one fresh agent session to run in a workspace.
type Session struct {
	Step   config.Step
	Model  string
	Prompt string
	// Env holds "NAME=value" entries added to the harness's environment.
	Env []string
	// Transcript receives the harness's raw output; nil discards it.
	Transcript io.Writer
	// OnEvent receives progress as it happens; nil ignores it.
	OnEvent func(harness.Event)
}

// Workspace is an opened place to work.
type Workspace interface {
	// Repo is the git work tree the engine inspects and commits in.
	Repo() git.Repo
	// RunSession runs one fresh agent session and returns the harness result.
	// Errors, including harness.ErrToolsUnavailable and a cancelled context's
	// error, are returned unchanged.
	RunSession(ctx context.Context, s Session) (harness.Result, error)
	// Close releases the workspace; it is called once.
	Close() error
}

// Executor opens workspaces.
type Executor interface {
	Open(ctx context.Context) (Workspace, error)
}
