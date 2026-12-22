package drift

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
)

const initiativeBranch = "ralph/initiative/sso"

// initiativeInput is input for a milestone whose initiative has a branch,
// which starts at the initial commit.
func (e *env) initiativeInput() Input {
	e.t.Helper()
	gitCmd(e.t, e.root, "branch", initiativeBranch, e.base)
	in := e.input()
	in.BaseBranch, in.RepositoryBase = initiativeBranch, "main"
	return in
}

func (e *env) mergeInto(target string) {
	e.t.Helper()
	gitCmd(e.t, e.root, "switch", "--quiet", target)
	gitCmd(e.t, e.root, "merge", "--quiet", "--ff-only", branch)
}

func TestMergedByEffectiveBase(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		target  string
		baseRef string
		state   State
		ref     string
	}{
		"not merged":                 {"", "", StateUnchanged, "refs/heads/" + initiativeBranch},
		"initiative branch":          {initiativeBranch, "", StateMerged, "refs/heads/" + initiativeBranch},
		"repository base only":       {"main", "", StateMerged, "refs/heads/main"},
		"explicit ref, no fallback":  {"main", "refs/heads/" + initiativeBranch, StateUnchanged, "refs/heads/" + initiativeBranch},
		"explicit repository base":   {"main", "refs/heads/main", StateMerged, "refs/heads/main"},
		"explicit ref, other merged": {initiativeBranch, "refs/heads/main", StateUnchanged, "refs/heads/main"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, "login")
			e.do(0, true)
			e.recordHere()
			in := e.initiativeInput()
			if tc.target != "" {
				e.mergeInto(tc.target)
			}
			in.BaseRef = tc.baseRef

			r := e.check(in)
			wantState(t, r, tc.state)
			if r.BaseRef != tc.ref {
				t.Errorf("base_ref = %q, want %q", r.BaseRef, tc.ref)
			}
		})
	}
}

func TestMergedIntoRepositoryBaseWithBranchDeleted(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "login")
	e.do(0, true)
	e.recordHere()
	in := e.initiativeInput()
	e.mergeInto("main")
	gitCmd(t, e.root, "branch", "--quiet", "-D", branch)

	r := e.check(in)
	wantState(t, r, StateMerged)
	if r.BaseRef != "refs/heads/main" || r.BranchExists {
		t.Errorf("report = %+v", r)
	}
}

func TestEmptyDoneMilestone(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		done, flag bool
		state      State
	}{
		"done, flag on":       {true, true, StateMerged},
		"done, flag off":      {true, false, StateUnchanged},
		"unstarted, flag on":  {false, true, StateUnchanged},
		"unstarted, flag off": {false, false, StateUnchanged},
	} {
		for _, onInitiative := range []bool{false, true} {
			t.Run(name+map[bool]string{true: ", initiative"}[onInitiative], func(t *testing.T) {
				t.Parallel()
				e := newEnv(t, "login")
				if tc.done {
					e.done(0)
				}
				e.recordHere()
				in := e.input()
				if onInitiative {
					in = e.initiativeInput()
				}
				in.EmptyDoneMerged = tc.flag

				r := e.check(in)
				wantState(t, r, tc.state)
				if tc.state == StateMerged {
					wantMergedBy(t, r, MergedByAncestry)
				}
			})
		}
	}
}

func TestEmptyDoneMilestoneWithCommitsOutsideBaseIsNotMerged(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "login")
	e.done(0)
	e.recordHere()
	e.commit("later.txt", "x\n", "later")
	in := e.input()
	in.EmptyDoneMerged = true

	wantState(t, e.check(in), StateAhead)
}

func TestEmptyDoneMilestoneRecordedMerged(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		unrecorded, flagOff, deleted, moved bool

		state State
	}{
		"at the head":           {state: StateMerged},
		"branch missing":        {deleted: true, state: StateMerged},
		"moved past the head":   {moved: true, state: StateAhead},
		"no merged_at":          {unrecorded: true, state: StateUnchanged},
		"no merged_at, missing": {unrecorded: true, deleted: true, state: StateBranchMissing},
		"flag off":              {flagOff: true, state: StateUnchanged},
	} {
		for _, onInitiative := range []bool{false, true} {
			t.Run(name+map[bool]string{true: ", initiative"}[onInitiative], func(t *testing.T) {
				t.Parallel()
				e := newEnv(t, "login")
				// A head no base holds, as after a squash merge.
				head := e.commit("earlier.txt", "x\n", "earlier")
				e.done(0)
				e.record(domain.MilestoneGit{Branch: branch, BaseCommit: head, HeadCommit: head})
				if !tc.unrecorded {
					if _, err := e.svc.RecordMilestoneMerged(context.Background(), e.mID, time.Now()); err != nil {
						t.Fatal(err)
					}
				}
				in := e.input()
				if onInitiative {
					in = e.initiativeInput()
				}
				in.EmptyDoneMerged = !tc.flagOff
				if tc.moved {
					e.commit("later.txt", "y\n", "later")
				}
				if tc.deleted {
					gitCmd(t, e.root, "switch", "--quiet", "main")
					gitCmd(t, e.root, "branch", "--quiet", "-D", branch)
				}

				r := e.check(in)
				wantState(t, r, tc.state)
				if tc.state != StateMerged {
					return
				}
				wantMergedBy(t, r, MergedByRecord)
				wantTasks(t, r, want{match: MatchMissing})
				if !strings.HasSuffix(r.Summary(), map[bool]string{false: "(recorded as merged)", true: "(recorded as merged) (branch deleted)"}[tc.deleted]) {
					t.Errorf("summary = %q", r.Summary())
				}
			})
		}
	}
}

func TestMissingInitiativeBranch(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "login")
	e.recordHere()
	in := e.input()
	in.BaseBranch, in.RepositoryBase = initiativeBranch, "main"

	_, err := Check(context.Background(), in)
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), `initiative branch "`+initiativeBranch+`"`) ||
		!strings.Contains(err.Error(), "initiative drop-branch I-1") {
		t.Errorf("err = %v", err)
	}
}

func TestNewInputEffectiveBase(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "login")
	ctx := context.Background()
	cfg := loadConfig(t)

	in, err := e.newInput(cfg, e.root, e.mID)
	if err != nil {
		t.Fatal(err)
	}
	if in.BaseBranch != "main" || in.RepositoryBase != "main" || !in.EmptyDoneMerged {
		t.Errorf("without a branch: base %q, repository base %q, empty %t", in.BaseBranch, in.RepositoryBase, in.EmptyDoneMerged)
	}

	m, err := e.svc.GetMilestone(ctx, e.mID)
	if err != nil {
		t.Fatal(err)
	}
	iID, err := domain.ParseID(domain.KindInitiative, m.InitiativeID)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RecordInitiativeGit(ctx, iID, domain.InitiativeGit{Branch: initiativeBranch, BaseCommit: e.base}); err != nil {
		t.Fatal(err)
	}
	off := *cfg
	off.Loop.CommitPerTask = false
	if in, err = e.newInput(&off, e.root, e.mID); err != nil {
		t.Fatal(err)
	}
	if in.BaseBranch != initiativeBranch || in.RepositoryBase != "main" || in.EmptyDoneMerged {
		t.Errorf("with a branch: base %q, repository base %q, empty %t", in.BaseBranch, in.RepositoryBase, in.EmptyDoneMerged)
	}
	if got := in.OnRepositoryBase(); got.BaseBranch != "main" || in.BaseBranch != initiativeBranch {
		t.Errorf("OnRepositoryBase = %q, original %q", got.BaseBranch, in.BaseBranch)
	}
}
