package pullrequest

import (
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
)

func (e *openEnv) initiativeBranch(t *testing.T) {
	t.Helper()
	g := domain.InitiativeGit{Branch: "ralph/initiative/single-sign-on", BaseCommit: gitCmd(t, e.dir, "rev-parse", "main")}
	gitCmd(t, e.dir, "branch", g.Branch, g.BaseCommit)
	if err := e.svc.RecordInitiativeGit(t.Context(), e.iID, g); err != nil {
		t.Fatal(err)
	}
}

func TestOpenRefusesInitiativeWithBranch(t *testing.T) {
	t.Parallel()
	for _, force := range []bool{false, true} {
		e := newOpenEnv(t, openOpts{})
		e.initiativeBranch(t)
		_, err := e.open(t, Options{Force: force})
		wantErrorContains(t, err, errs.ErrNeedsHuman, "reviewed through the initiative's pull request", "ralph initiative drop-branch I-1")
		e.wantNoCalls(t)
		if e.remoteHas(t, e.origin, testBranch) {
			t.Error("branch pushed")
		}
	}
}

func TestOpenDryRunReportsInitiativeBranch(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{})
	e.initiativeBranch(t)
	res := e.mustOpen(t, Options{DryRun: true})
	if len(res.InitiativeWarnings) != 1 || !strings.HasPrefix(res.InitiativeWarnings[0], "would refuse: ") ||
		!strings.Contains(res.InitiativeWarnings[0], "ralph initiative drop-branch I-1") {
		t.Errorf("initiative warnings = %q", res.InitiativeWarnings)
	}
	if res.Request.DestinationBranch != "main" || len(res.BaseWarnings) != 0 {
		t.Errorf("destination %q, base warnings %q", res.Request.DestinationBranch, res.BaseWarnings)
	}
}

func TestOpenAfterInitiativeBranchCleared(t *testing.T) {
	t.Parallel()
	e := newOpenEnv(t, openOpts{})
	e.initiativeBranch(t)
	if err := e.svc.ClearInitiativeGit(t.Context(), e.iID); err != nil {
		t.Fatal(err)
	}
	res := e.mustOpen(t, Options{})
	if res.Outcome != OutcomeOpened || res.Request.DestinationBranch != "main" || len(res.InitiativeWarnings) != 0 {
		t.Errorf("result = %+v", res)
	}
}
