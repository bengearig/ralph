package drift

import (
	"context"
	"errors"
	"fmt"

	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

// FetchMode is what Fetch may do to the local branch.
type FetchMode int

const (
	// FetchApply creates or fast-forwards the local branch.
	FetchApply FetchMode = iota
	// FetchPreview moves no local branch; Check then judges the branch as
	// FetchApply would leave it.
	FetchPreview
	// FetchResolve is FetchApply for a person resolving drift: the branch is
	// brought up even when the recorded head is nowhere to be found.
	FetchResolve
)

// BranchError refuses a recorded branch that the clones of a hosted project do
// not agree on. It wraps errs.ErrNeedsHuman.
type BranchError struct{ msg string }

func (e *BranchError) Error() string { return errs.ErrNeedsHuman.Error() + ": " + e.msg }

func (e *BranchError) Unwrap() error { return errs.ErrNeedsHuman }

// Fetch brings the milestone's recorded branch from the remote in a connected
// clone, and returns what it did to the local branch, or "". It only ever
// creates or fast-forwards that branch. A *BranchError says why it could not be
// brought up to date; merged work is never refused. Other clones are not
// involved in a local project, where Fetch does nothing.
func (in *Input) Fetch(ctx context.Context, mode FetchMode) (string, error) {
	if !in.Connected {
		return "", nil
	}
	m, err := in.Service.WorkMilestone(ctx, in.MilestoneID)
	if err != nil || m.Branch == "" {
		return "", err
	}
	work, err := in.Service.WorkOf(ctx, in.MilestoneID)
	if err != nil {
		return "", err
	}
	remote, branch := in.Remote, m.Branch
	upstream := remote + "/" + branch
	failed := func(err error) error {
		var ge *git.Error
		msg := err.Error()
		if errors.As(err, &ge) {
			msg = ge.Msg
		}
		return fmt.Errorf("%w: could not fetch %s: %s", errs.ErrNeedsHuman, upstream, msg)
	}
	onRemote, err := in.Repo.RemoteHasBranch(ctx, remote, branch)
	if err != nil {
		return "", failed(err)
	}
	if onRemote {
		if err := in.Repo.FetchBranch(ctx, remote, branch); err != nil {
			return "", failed(err)
		}
	}
	local, err := in.Repo.BranchExists(ctx, branch)
	if err != nil {
		return "", err
	}

	headFound := m.HeadCommit == ""
	if !headFound {
		if headFound, err = in.Repo.CommitExists(ctx, m.HeadCommit); err != nil {
			return "", err
		}
	}
	var missing error
	if !headFound {
		missing, err = in.refuse(ctx, m, fmt.Sprintf("%s's recorded head %s of branch %s was found neither here nor on %s; "+
			"push the branch from the clone that made it (with remote.push_after_task true there, the loop pushes after each task), then rerun; "+
			"if that work is lost, run: %s milestone reconcile %s --accept",
			work.DisplayID, short(m.HeadCommit), branch, remote, names.Binary, work.DisplayID))
		switch {
		case err != nil:
			return "", err
		case missing == nil:
			return "", nil
		case mode != FetchResolve:
			return "", missing
		}
	}

	var source, done string
	switch {
	case !local && onRemote:
		source = remoteRef(remote, branch)
		done = fmt.Sprintf("created branch %s from %s", branch, upstream)
	case !local && headFound && m.HeadCommit != "" && m.HeadCommit == m.BaseCommit:
		// A branch without commits is never pushed, so its record recreates it.
		source = m.HeadCommit
		done = fmt.Sprintf("created branch %s at its recorded base %s", branch, short(m.HeadCommit))
	case local && onRemote:
		st, err := in.Repo.CompareBase(ctx, remote, branch)
		if err != nil {
			return "", err
		}
		switch st.State {
		case git.BaseDiverged:
			refusal, err := in.refuse(ctx, m, fmt.Sprintf("%s's branch %s and %s have diverged (%d ahead, %d behind), as when a clone commits without pushing "+
				"(see remote.push_after_task); rebase or merge %[2]s onto %[3]s by hand, then run: %[6]s milestone reconcile %[1]s --accept",
				work.DisplayID, branch, upstream, st.Ahead, st.Behind, names.Binary))
			if err != nil {
				return "", err
			}
			if mode == FetchResolve {
				return "", errors.Join(missing, refusal)
			}
			return "", refusal
		case git.BaseBehind:
			source = remoteRef(remote, branch)
			done = fmt.Sprintf("fast-forwarded %s to %s", branch, upstream)
		}
	}
	if source == "" {
		return "", missing
	}

	switch {
	case mode == FetchPreview:
		if local {
			err = in.Repo.CheckFastForwardFrom(ctx, branch, source)
		}
	case local:
		err = in.Repo.FastForwardFrom(ctx, branch, source)
	default:
		err = in.Repo.AddBranch(ctx, branch, source)
	}
	if err != nil {
		if !local {
			return "", err
		}
		refusal, rerr := in.refuse(ctx, m, fmt.Sprintf("%s's branch %s is behind %s and could not be fast-forwarded: %v; "+
			"commit or stash what is in the way, then rerun", work.DisplayID, branch, upstream, err))
		if rerr != nil {
			return "", rerr
		}
		return "", refusal
	}
	if mode == FetchPreview {
		in.previewBranch, in.previewRef = branch, source
		return "", missing
	}
	return done, missing
}

// refuse returns the *BranchError saying msg, or nil for a milestone that is
// merged, which leaves nothing to work on.
func (in *Input) refuse(ctx context.Context, m service.MilestoneView, msg string) (error, error) {
	if m.MergedAt != "" {
		return nil, nil
	}
	r, err := Check(ctx, *in)
	if err != nil {
		return nil, err
	}
	if r.State == StateMerged {
		return nil, nil
	}
	return &BranchError{msg: msg}, nil
}

// BranchRef is the ref that holds branch's tip: the local branch, unless a
// FetchPreview found that it would move.
func (in Input) BranchRef(branch string) string {
	if in.previewRef != "" && branch == in.previewBranch {
		return in.previewRef
	}
	return "refs/heads/" + branch
}
