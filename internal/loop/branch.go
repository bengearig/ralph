package loop

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/names"
)

const dirtyListMax = 10

// branchRun holds what preparing and recording the milestone branch needs.
type branchRun struct {
	plan Plan
	repo git.Repo
	svc  application.Application
	cfg  *config.Config
	feed feed
	// box keeps what the server has not been told; only iterations use it.
	box *outbox
}

func (r branchRun) milestoneID() (int64, error) {
	return r.plan.MilestoneID, nil
}

// prepareBranch checks out the milestone branch, creating it from the base
// branch when needed, and records the branch when the milestone has no record
// yet. An initiative branch is first caught up with the repository base, and a
// recorded branch must pass the drift check. Uncommitted changes are allowed
// only when already on the milestone branch, where they are the previous run's
// unfinished work.
func prepareBranch(ctx context.Context, r branchRun) error {
	id, err := r.milestoneID()
	if err != nil {
		return err
	}
	m, err := r.svc.GetMilestone(ctx, id)
	if err != nil {
		return err
	}
	recorded, branch := m.Branch, r.plan.Branch
	if recorded != "" && recorded != branch {
		return fmt.Errorf("%s's recorded branch %s differs from the planned %s; plan again", r.plan.Milestone.ID, recorded, branch)
	}

	current, err := r.repo.CurrentBranch(ctx)
	if err != nil {
		return err
	}
	// Before the catch-up and the drift check, which both read the local branch.
	if recorded != "" {
		if err := r.fetch(ctx, id); err != nil {
			return err
		}
	}
	// Before the drift check, which judges against the initiative branch.
	if r.plan.InitiativeBranch != "" {
		if err := r.catchUp(ctx, id, m, current); err != nil {
			return err
		}
	}

	var report *drift.Report
	if recorded != "" {
		if report, err = r.checkDrift(ctx, id); err != nil {
			return err
		}
	}
	start, err := r.checkout(ctx, branch, current)
	if err != nil {
		return err
	}
	switch {
	case start != "":
		base, err := r.repo.RevParse(ctx, start)
		if err != nil {
			return err
		}
		return r.recordBranch(ctx, id, domain.MilestoneGit{Branch: branch, BaseCommit: base, HeadCommit: base})
	case recorded == "":
		g, err := r.adoptBranch(ctx, branch)
		if err != nil {
			return err
		}
		return r.recordBranch(ctx, id, g)
	}
	if report != nil {
		return r.fastForwardStale(ctx, id, *report)
	}
	return nil
}

// fetch brings in what other clones of a hosted project committed to the
// recorded branch.
func (r branchRun) fetch(ctx context.Context, id int64) error {
	in, err := drift.NewInput(ctx, r.svc, r.cfg, r.repo.Dir, id)
	if err != nil {
		return err
	}
	in.Repo = r.repo
	done, err := in.Fetch(ctx, drift.FetchApply)
	if errors.Is(err, errs.ErrNeedsHuman) {
		r.feed.printf("■ %v\n", err)
	}
	if done != "" {
		r.feed.printf("%s\n", done)
	}
	return err
}

// fastForwardStale brings an unstarted branch that carries nothing of its own
// up to the base ref when the base branch is ahead, recording the new tip as
// base and head. The branch must be checked out. It never creates a merge
// commit or moves a branch backwards, and it leaves a dirty tree alone.
func (r branchRun) fastForwardStale(ctx context.Context, id int64, report drift.Report) error {
	ownless := report.State == drift.StateUnchanged ||
		(report.State == drift.StateAhead && report.ProposedBase == report.Tip)
	if !report.Unstarted || !ownless || report.BaseRef == "" || report.Tip == "" {
		return nil
	}
	baseTip, err := r.repo.RevParse(ctx, report.BaseRef)
	if err != nil {
		return err
	}
	if baseTip == report.Tip {
		return nil
	}
	behind, err := r.repo.IsAncestor(ctx, report.Tip, baseTip)
	if err != nil {
		return err
	}
	if !behind {
		return nil
	}
	baseName := refName(report.BaseRef)
	dirty, err := r.repo.Dirty(ctx)
	if err != nil {
		return err
	}
	if len(dirty) > 0 {
		r.feed.printf("! %s branch %s had no work of its own and is behind %s, but the working tree has uncommitted changes; not fast-forwarding\n",
			report.Milestone, report.Branch, baseName)
		return nil
	}
	if err := r.repo.MergeFFOnly(ctx, report.BaseRef); err != nil {
		return fmt.Errorf("fast-forwarding %s to %s: %w", report.Branch, baseName, err)
	}
	tip, err := r.repo.RevParse(ctx, "HEAD")
	if err != nil {
		return err
	}
	r.feed.printf("! %s branch %s had no work of its own and was behind %s; fast-forwarded to %s\n",
		report.Milestone, report.Branch, baseName, tip[:min(len(tip), 10)])
	g := domain.MilestoneGit{Branch: report.Branch, BaseCommit: tip, HeadCommit: tip}
	if err := r.svc.RecordMilestoneGit(ctx, id, g); err != nil {
		return fmt.Errorf("recording the milestone base and head: %w", err)
	}
	return nil
}

// checkDrift applies the loop's drift policy to a recorded branch before
// anything touches the working tree: unchanged and unrecorded proceed, ahead
// is adopted as the new head, and every other state needs a person.
func (r branchRun) checkDrift(ctx context.Context, id int64) (*drift.Report, error) {
	in, err := drift.NewInput(ctx, r.svc, r.cfg, r.repo.Dir, id)
	if err != nil {
		return nil, err
	}
	in.Repo = r.repo
	report, err := drift.Check(ctx, in)
	if err != nil {
		return nil, fmt.Errorf("checking the milestone branch for drift: %w", err)
	}
	switch report.State {
	case drift.StateUnchanged, drift.StateUnrecorded:
		return &report, nil
	case drift.StateAhead:
		if report.Unstarted && report.ProposedBase == report.Tip {
			g := domain.MilestoneGit{Branch: report.Recorded.Branch, BaseCommit: report.Tip, HeadCommit: report.Tip}
			r.feed.printf("! %s branch %s was moved to %s, which is in %s; recording it as the base\n",
				report.Milestone, g.Branch, report.Tip[:min(len(report.Tip), 10)], refName(report.BaseRef))
			if err := r.svc.RecordMilestoneGit(ctx, id, g); err != nil {
				return nil, fmt.Errorf("recording the milestone base and head: %w", err)
			}
			return &report, nil
		}
		r.feed.printf("! %s branch has %d commit(s) beyond the recorded head:\n", report.Milestone, len(report.ExtraCommits))
		for _, c := range report.ExtraCommits {
			r.feed.printf("  %s %s\n", c.Hash[:min(len(c.Hash), 12)], c.Subject)
		}
		if err := r.svc.RecordMilestoneHead(ctx, id, report.Tip); err != nil {
			return nil, fmt.Errorf("recording the milestone head: %w", err)
		}
		return &report, nil
	}
	msg := fmt.Sprintf("%s; run: %s milestone reconcile %s", report.Summary(), names.Binary, report.Milestone)
	r.feed.printf("■ %s\n", msg)
	return nil, fmt.Errorf("%w: %s", errs.ErrNeedsHuman, msg)
}

// checkout puts the work tree on branch. It returns the start ref when it
// created the branch, or "" when the branch already existed.
func (r branchRun) checkout(ctx context.Context, branch, current string) (string, error) {
	if current == branch {
		return "", nil
	}
	dirty, err := r.repo.Dirty(ctx)
	if err != nil {
		return "", err
	}
	if len(dirty) > 0 {
		shown := dirty
		if len(shown) > dirtyListMax {
			shown = append(shown[:dirtyListMax:dirtyListMax], fmt.Sprintf("… and %d more", len(dirty)-dirtyListMax))
		}
		return "", fmt.Errorf("%w: the working tree has uncommitted changes; commit or stash them, or switch to %s to resume:\n  %s",
			errs.ErrNeedsHuman, branch, strings.Join(shown, "\n  "))
	}
	exists, err := r.repo.BranchExists(ctx, branch)
	if err != nil {
		return "", err
	}
	if exists {
		r.feed.printf("switching to %s\n", branch)
		return "", r.repo.Switch(ctx, branch)
	}
	start, err := r.baseRef(ctx)
	if err != nil {
		return "", err
	}
	if start == "" {
		return "", fmt.Errorf("base branch %q not found locally or on %s", r.plan.BaseBranch, r.cfg.Git.Remote)
	}
	r.feed.printf("creating %s from %s\n", branch, refName(start))
	if err := r.repo.CreateBranch(ctx, branch, start); err != nil {
		return "", err
	}
	return start, nil
}

// adoptBranch builds the first record for an existing branch the loop did
// not create, trusting it as the milestone's branch.
func (r branchRun) adoptBranch(ctx context.Context, branch string) (domain.MilestoneGit, error) {
	g := domain.MilestoneGit{Branch: branch}
	head, err := r.repo.RevParse(ctx, "HEAD")
	if err != nil {
		return g, err
	}
	g.HeadCommit = head
	base, err := r.baseRef(ctx)
	if err != nil {
		return g, err
	}
	if base == "" {
		r.feed.printf("! base branch %q not found locally or on %s; recording %s without a base commit\n", r.plan.BaseBranch, r.cfg.Git.Remote, branch)
		return g, nil
	}
	hash, found, err := r.repo.MergeBase(ctx, "HEAD", base)
	if err != nil {
		return g, err
	}
	if !found {
		r.feed.printf("! %s shares no history with %s; recording it without a base commit\n", branch, r.plan.BaseBranch)
		return g, nil
	}
	g.BaseCommit = hash
	return g, nil
}

func (r branchRun) recordBranch(ctx context.Context, id int64, g domain.MilestoneGit) error {
	if err := r.svc.RecordMilestoneGit(ctx, id, g); err != nil {
		return fmt.Errorf("recording branch %s: %w", g.Branch, err)
	}
	return nil
}

// baseRef returns the first of the local and remote-tracking base branch refs
// that exists, or "" when neither does.
func (r branchRun) baseRef(ctx context.Context) (string, error) {
	return firstRef(ctx, r.repo, r.cfg.Git.Remote, r.plan.BaseBranch)
}

func firstRef(ctx context.Context, repo git.Repo, remote, branch string) (string, error) {
	for _, ref := range []string{"refs/heads/" + branch, "refs/remotes/" + remote + "/" + branch} {
		ok, err := repo.RefExists(ctx, ref)
		if err != nil {
			return "", err
		}
		if ok {
			return ref, nil
		}
	}
	return "", nil
}

// recordHead records the branch tip as the milestone's head after an
// iteration, even when ctx is cancelled, keeping it in u until the server has
// it. A failure is reported and returned.
func recordHead(ctx context.Context, r branchRun, u *unreported) error {
	ctx = context.WithoutCancel(ctx)
	id, err := r.milestoneID()
	if err == nil {
		var head string
		if head, err = r.repo.RevParse(ctx, "HEAD"); err == nil {
			u.Head = head
			u.add(stepRecordHead)
			r.keep(u)
			if err = r.svc.RecordMilestoneHead(ctx, id, head); err == nil {
				u.drop(stepRecordHead)
				r.keep(u)
			}
		}
	}
	if err != nil {
		r.feed.printf("■ could not record head: %v\n", err)
	}
	return err
}

func refName(ref string) string {
	return strings.TrimPrefix(strings.TrimPrefix(ref, "refs/heads/"), "refs/remotes/")
}
