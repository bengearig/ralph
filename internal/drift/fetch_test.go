package drift

import (
	"context"
	"errors"
	"testing"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

type changedRecord struct{ application.Application }

func (changedRecord) ApplyDriftResolution(context.Context, int64, service.DriftResolution) error {
	return store.ErrConflict
}

func TestApplyConflictInAConnectedCloneNeedsAPerson(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "login")
	e.do(0, true)
	e.recordHere()
	in := e.input()
	in.Service = changedRecord{in.Service}

	for _, connected := range []bool{false, true} {
		in.Connected = connected
		_, _, err := Apply(t.Context(), in, Actions{Accept: true})
		if !errors.Is(err, store.ErrConflict) || errors.Is(err, errs.ErrNeedsHuman) != connected {
			t.Errorf("connected %v: %v", connected, err)
		}
	}
}

func TestFetchDoesNothingInALocalProject(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "login")
	e.record(domain.MilestoneGit{Branch: branch, BaseCommit: e.base, HeadCommit: e.base})

	// The environment has no remote, so anything that asked one would fail.
	in := e.input()
	if done, err := in.Fetch(t.Context(), FetchApply); err != nil || done != "" {
		t.Errorf("Fetch = %q, %v", done, err)
	}
}
