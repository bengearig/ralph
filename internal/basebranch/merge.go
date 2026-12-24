// Package basebranch brings a finished milestone into its base branch: the
// repository's, or its initiative's branch.
package basebranch

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/names"
)

// MergeOptions selects optional parts of Merge.
type MergeOptions struct {
	// DeleteBranch removes the milestone's branch after the merge, only when
	// the base branch contains it.
	DeleteBranch bool
	// DryRun makes every check and reports the plan without changing anything.
	DryRun bool
	// Now is the time recorded for the merge; zero means the current time.
	Now time.Time

	record recordFunc
}

// MergeResult is what Merge did, or with DryRun would do.
type MergeResult struct {
	// Milestone is the work's display ID: the task ID for a one-off.
	Milestone  string `json:"milestone"`
	OneOff     bool   `json:"one_off,omitempty"`
	Branch     string `json:"branch"`
	BaseBranch string `json:"base_branch"`
	// BaseIsInitiativeBranch is set when BaseBranch is the initiative's branch.
	BaseIsInitiativeBranch bool `json:"base_is_initiative_branch"`
	// From is the base branch's tip before the merge, To its tip after.
	From          string `json:"from"`
	To            string `json:"to"`
	DryRun        bool   `json:"dry_run"`
	AlreadyMerged bool   `json:"already_merged"`
	Merged        bool   `json:"merged"`
	// MergedRecorded is set when this call recorded the milestone as merged.
	MergedRecorded bool     `json:"merged_recorded"`
	BranchDeleted  bool     `json:"branch_deleted"`
	Warnings       []string `json:"warnings"`
}

const maxDirtyListed = 5

// Merge fast-forwards the effective base to a finished milestone's branch.
// Every check runs before anything changes, and no merge commit is ever created.
// A repository base is switched to; an initiative branch moves without switching.
// Only work in the repository base is recorded as merged.
func Merge(ctx context.Context, svc application.Application, cfg *config.Config, projectDir string, milestoneID int64, opts MergeOptions) (MergeResult, error) {
	res := MergeResult{DryRun: opts.DryRun, Warnings: []string{}}
	if err := svc.CheckMilestoneWritable(ctx, milestoneID); err != nil {
		return res, err
	}
	m, err := svc.GetMilestone(ctx, milestoneID)
	if err != nil {
		return res, err
	}
	work, err := svc.WorkOf(ctx, milestoneID)
	if err != nil {
		return res, err
	}
	res.Milestone, res.OneOff = work.DisplayID, work.OneOff
	current, err := drift.CurrentRepository(cfg)
	if err != nil {
		return res, err
	}
	if _, err := drift.CheckRepository(ctx, svc, milestoneID, current); err != nil {
		return res, err
	}
	if m.Status != domain.MilestoneDone {
		kind := "milestone"
		if work.OneOff {
			kind = "one-off"
		}
		return res, fmt.Errorf("%w: %s is %s, not DONE; only a finished %s can be merged", errs.ErrNeedsHuman, work.DisplayID, m.Status, kind)
	}

	if err := checkLoopLock(cfg, projectDir, "merging moves branches"); err != nil {
		return res, err
	}
	claims, err := application.ForeignClaims(ctx, svc, cfg, projectDir)
	if err != nil {
		return res, err
	}
	if c, ok := claims[milestoneID]; ok {
		return res, fmt.Errorf("%w: cannot merge %s: %s", errs.ErrNeedsHuman, work.DisplayID, application.ClaimReason(c))
	}

	in, err := drift.NewInput(ctx, svc, cfg, projectDir, milestoneID)
	if err != nil {
		return res, err
	}
	res.BaseBranch = in.BaseBranch
	res.BaseIsInitiativeBranch = in.BaseBranch != in.RepositoryBase
	mode := drift.FetchApply
	if opts.DryRun {
		mode = drift.FetchPreview
	}
	if _, err := in.Fetch(ctx, mode); err != nil {
		return res, err
	}
	report, err := drift.Check(ctx, in)
	if err != nil {
		return res, err
	}
	res.Branch = report.Branch
	if report.State == drift.StateMerged {
		res.AlreadyMerged = true
		if res.BaseIsInitiativeBranch && !res.inRepositoryBase(ctx, in, report) {
			return res, nil
		}
		if !opts.DryRun {
			res.recordMerged(ctx, svc, milestoneID, opts)
		}
		return res, nil
	}
	if !report.Clean() {
		return res, fmt.Errorf("%w: %s; run: %s milestone reconcile %s", errs.ErrNeedsHuman, report.Summary(), names.Binary, work.DisplayID)
	}

	repo := in.Repo
	dirty, err := repo.Dirty(ctx)
	if err != nil {
		return res, err
	}
	if len(dirty) > 0 {
		list, more := dirty, ""
		if len(list) > maxDirtyListed {
			more = fmt.Sprintf(" and %d more", len(list)-maxDirtyListed)
			list = list[:maxDirtyListed]
		}
		return res, fmt.Errorf("%w: the working tree has uncommitted changes (%s%s); commit or stash them first", errs.ErrNeedsHuman, strings.Join(list, ", "), more)
	}

	base, branch := in.BaseBranch, report.Branch
	baseExists, err := repo.BranchExists(ctx, base)
	if err != nil {
		return res, err
	}
	if !baseExists {
		return res, fmt.Errorf("base branch %s does not exist locally; merging needs a local %s branch", base, base)
	}
	source := in.BranchRef(branch)
	branchExists, err := repo.RefExists(ctx, source)
	if err != nil {
		return res, err
	}
	if !branchExists {
		return res, fmt.Errorf("branch %s does not exist locally", branch)
	}
	if res.From, err = repo.RevParse(ctx, "refs/heads/"+base); err != nil {
		return res, err
	}
	if res.To, err = repo.RevParse(ctx, source); err != nil {
		return res, err
	}
	ff, err := repo.IsAncestor(ctx, res.From, res.To)
	if err != nil {
		return res, err
	}
	if !ff {
		return res, fmt.Errorf("%w: %s has commits that %s lacks; rebase the branch onto %s, then merge", errs.ErrNeedsHuman, base, branch, base)
	}
	if res.BaseIsInitiativeBranch {
		// Refuses a base checked out in another work tree, in a dry run too.
		if err := repo.CheckFastForwardFrom(ctx, base, source); err != nil {
			return res, fmt.Errorf("%w: could not fast-forward %s: %w", errs.ErrNeedsHuman, base, err)
		}
	}
	if opts.DryRun {
		return res, nil
	}

	if res.BaseIsInitiativeBranch {
		if err := moveInPlace(ctx, repo, base, source, res.From); err != nil {
			return res, err
		}
		res.Merged = true
	} else {
		if err := switchAndMerge(ctx, repo, base, source, res.From); err != nil {
			return res, err
		}
		res.Merged = true
		res.recordMerged(ctx, svc, milestoneID, opts)
	}

	if opts.DeleteBranch {
		if err := res.deleteBranch(ctx, repo, in.RepositoryBase); err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("branch %s was kept: %v", branch, err))
		} else {
			res.BranchDeleted = true
		}
	}
	return res, nil
}

// checkLoopLock refuses while a loop holds the lock; why says what waiting protects.
func checkLoopLock(cfg *config.Config, projectDir, why string) error {
	lockPath := config.LoopLockPath(projectDir, cfg)
	holder, held, err := looplock.Probe(lockPath)
	if err != nil || !held {
		return err
	}
	who := "another process"
	if holder.PID != 0 {
		who = fmt.Sprintf("pid %d (%s)", holder.PID, holder.Milestone)
	}
	who += holder.In()
	return fmt.Errorf("a %s loop holds %s: %s; %s, so wait for it to finish", names.Binary, lockPath, who, why)
}

// inRepositoryBase reports whether an already merged milestone of an initiative
// with a branch is in the repository base too. When that is the only place
// report found it, the result names the repository base.
func (r *MergeResult) inRepositoryBase(ctx context.Context, in drift.Input, report drift.Report) bool {
	onBase, err := drift.Check(ctx, in.OnRepositoryBase())
	if err != nil {
		r.Warnings = append(r.Warnings, fmt.Sprintf("could not check %s against %s: %v", r.Milestone, in.RepositoryBase, err))
		return false
	}
	if report.BaseRef == onBase.BaseRef {
		r.BaseBranch, r.BaseIsInitiativeBranch = in.RepositoryBase, false
	}
	return onBase.State == drift.StateMerged
}

// switchAndMerge fast-forwards base to source and leaves base checked out,
// returning to the starting point if that fails.
func switchAndMerge(ctx context.Context, repo git.Repo, base, source, from string) error {
	startBranch, startCommit, err := repo.HeadState(ctx)
	if err != nil {
		return err
	}
	restore := func() error {
		if startBranch != "" {
			return repo.Switch(ctx, startBranch)
		}
		return repo.SwitchDetached(ctx, startCommit)
	}
	if err := repo.Switch(ctx, base); err != nil {
		return err
	}
	if err := repo.MergeFFOnly(ctx, source); err != nil {
		dropPartialMerge(ctx, repo, from)
		if rerr := restore(); rerr != nil {
			return fmt.Errorf("%w (and returning to the starting point failed: %w)", err, rerr)
		}
		return err
	}
	return nil
}

// moveInPlace fast-forwards base to source without switching branches.
func moveInPlace(ctx context.Context, repo git.Repo, base, source, from string) error {
	current, err := repo.CurrentBranch(ctx)
	if err != nil {
		return err
	}
	if err := repo.FastForwardFrom(ctx, base, source); err != nil {
		if current == base {
			dropPartialMerge(ctx, repo, from)
		}
		return err
	}
	return nil
}

// dropPartialMerge cleans up after a fast-forward that failed while moving the
// ref, which can leave the branch's files checked out; the tree was clean, so
// drop them.
func dropPartialMerge(ctx context.Context, repo git.Repo, from string) {
	if head, err := repo.RevParse(ctx, "HEAD"); err == nil && head == from {
		_ = repo.ResetHard(ctx, from)
	}
}

func (r *MergeResult) deleteBranch(ctx context.Context, repo git.Repo, repositoryBase string) error {
	if !r.BaseIsInitiativeBranch {
		return repo.DeleteBranch(ctx, r.Branch)
	}
	// The ancestry check alone would let the repository base through.
	if r.Branch == repositoryBase {
		return errors.New("it is the base branch")
	}
	return repo.DeleteBranchMergedInto(ctx, r.Branch, r.BaseBranch)
}

// recordMerged never fails the merge: an error becomes a warning.
func (r *MergeResult) recordMerged(ctx context.Context, svc application.Application, milestoneID int64, opts MergeOptions) {
	record, now := recorderFor(svc, opts.record, opts.Now)
	done, err := record(ctx, milestoneID, now)
	if err != nil {
		r.Warnings = append(r.Warnings, fmt.Sprintf("could not record %s as merged: %v", r.Milestone, err))
		return
	}
	r.MergedRecorded = done
}
