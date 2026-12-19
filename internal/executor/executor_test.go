package executor

import (
	"context"
	"os/exec"
	"testing"

	"github.com/bengearig/ralph/internal/harness"
)

var (
	_ Executor  = (*Local)(nil)
	_ Workspace = (*localWorkspace)(nil)
)

type fakeHarness struct {
	got    harness.Request
	events []harness.Event
	result harness.Result
	err    error
}

func (f *fakeHarness) Name() string                     { return "fake" }
func (f *fakeHarness) Command(harness.Request) []string { return nil }

func (f *fakeHarness) Run(_ context.Context, req harness.Request) (harness.Result, error) {
	f.got = req
	for _, e := range f.events {
		req.OnEvent(e)
	}
	return f.result, f.err
}

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
}
