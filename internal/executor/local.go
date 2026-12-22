package executor

import (
	"context"

	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/harness"
)

// Local runs sessions as processes on this machine, in the project directory.
type Local struct {
	projectDir string
	h          harness.Harness
}

// NewLocal returns an executor for the project in projectDir, the directory
// that contains the project directory.
func NewLocal(projectDir string, h harness.Harness) *Local {
	return &Local{projectDir: projectDir, h: h}
}

// Open opens the work tree that contains the project directory.
func (l *Local) Open(ctx context.Context) (Workspace, error) {
	repo, err := git.Open(ctx, l.projectDir)
	if err != nil {
		return nil, err
	}
	return &localWorkspace{repo: repo, projectDir: l.projectDir, h: l.h}, nil
}

type localWorkspace struct {
	repo       git.Repo
	projectDir string
	h          harness.Harness
}

func (w *localWorkspace) Repo() git.Repo { return w.repo }

// RunSession runs in the project directory, not the repository root, so the
// harness finds the project's MCP configuration.
func (w *localWorkspace) RunSession(ctx context.Context, s Session) (harness.Result, error) {
	return w.h.Run(ctx, harness.Request{
		Step:       string(s.Step),
		Model:      s.Model,
		Prompt:     s.Prompt,
		WorkDir:    w.projectDir,
		Env:        s.Env,
		Transcript: s.Transcript,
		OnEvent:    s.OnEvent,
	})
}

func (w *localWorkspace) Close() error { return nil }
