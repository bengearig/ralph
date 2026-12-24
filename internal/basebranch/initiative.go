package basebranch

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

const maxCommitsListed = 10

// DropResult is what DropInitiativeBranch did.
type DropResult struct {
	Initiative string `json:"initiative"`
	// Branch is empty when the initiative recorded none.
	Branch  string `json:"branch"`
	Dropped bool   `json:"dropped"`
	// Unmerged lists the milestones that dropping leaves unmerged.
	Unmerged []string `json:"unmerged"`
	// RecordedMerged lists the commit-less milestones dropping recorded as
	// merged.
	RecordedMerged []string `json:"recorded_merged"`
	BranchExists   bool     `json:"-"`
	Warnings       []string `json:"-"`
}

// DropInitiativeBranch clears an initiative's recorded branch and keeps the git
// branch. Unless force is set, it refuses while a milestone not recorded as
// merged has a pull request, and a branch holding work that the local
// repository base lacks. The commit-less milestones of a branch retirable
// against that base are recorded as merged first.
func DropInitiativeBranch(ctx context.Context, svc *service.Service, cfg *config.Config, projectDir string, initiativeID int64, force bool) (DropResult, error) {
	return dropInitiativeBranch(ctx, svc, cfg, projectDir, initiativeID, force, nil)
}

func dropInitiativeBranch(ctx context.Context, svc *service.Service, cfg *config.Config, projectDir string, initiativeID int64, force bool, record recordFunc) (DropResult, error) {
	res := DropResult{Initiative: domain.FormatID(domain.KindInitiative, initiativeID), Unmerged: []string{}, RecordedMerged: []string{}, Warnings: []string{}}
	if err := svc.CheckInitiativeWritable(ctx, initiativeID); err != nil {
		return res, err
	}
	recorded, err := initiativeGit(ctx, svc, initiativeID)
	if err != nil || recorded.Branch == "" {
		return res, err
	}
	res.Branch = recorded.Branch
	if err := checkLoopLock(cfg, projectDir, "dropping an initiative branch changes what the loop works from"); err != nil {
		return res, err
	}
	repo, err := git.Open(ctx, projectDir)
	if err != nil {
		return res, err
	}
	if res.BranchExists, err = repo.BranchExists(ctx, recorded.Branch); err != nil {
		return res, err
	}
	// Judged before the record goes, so a failure leaves it in place.
	if err := res.findUnmerged(ctx, svc, cfg, projectDir, repo, initiativeID); err != nil {
		return res, err
	}
	if !force {
		if err := res.checkPullRequest(ctx, svc, initiativeID); err != nil {
			return res, err
		}
		if err := res.checkDroppable(ctx, svc, cfg, projectDir, repo, initiativeID, recorded); err != nil {
			return res, err
		}
	}
	if err := res.recordCommitless(ctx, svc, cfg, projectDir, repo, initiativeID, force, record); err != nil {
		return res, err
	}
	if err := svc.ClearInitiativeGit(ctx, initiativeID); err != nil {
		return res, err
	}
	res.Dropped = true
	return res, nil
}

// Retirable reports whether the initiative's branch has had work that baseRef,
// a ref of the repository base, now holds. An initiative without a local branch
// has nothing to judge and is not retirable.
//
// A commit-less milestone (DONE, head equal to base commit, with
// loop.commit_per_task on) is neither required to be merged nor enough on its
// own, as a squash or rebase merge leaves nothing of it to find. When the branch
// is retirable by its milestones rather than by ancestry, commitless holds those
// the branch added that are not recorded as merged; record them before clearing
// the branch's record.
func Retirable(ctx context.Context, svc *service.Service, cfg *config.Config, projectDir string, initiativeID int64, baseRef string) (retirable bool, commitless []int64, err error) {
	record, err := initiativeGit(ctx, svc, initiativeID)
	if err != nil || record.Branch == "" {
		return false, nil, err
	}
	repo, err := git.Open(ctx, projectDir)
	if err != nil {
		return false, nil, err
	}
	exists, err := repo.BranchExists(ctx, record.Branch)
	if err != nil || !exists {
		return false, nil, err
	}
	tip, err := repo.RevParse(ctx, "refs/heads/"+record.Branch)
	if err != nil || tip == record.BaseCommit {
		return false, nil, err
	}
	if ok, err := repo.IsAncestor(ctx, tip, baseRef); err != nil || ok {
		return ok, nil, err
	}
	if ok, err := repo.CommitExists(ctx, record.BaseCommit); err != nil || !ok {
		return false, nil, err
	}
	ms, err := svc.ListMilestones(ctx, initiativeID, service.ListOptions{})
	if err != nil {
		return false, nil, err
	}
	worked := false
	for _, m := range ms {
		if m.Status != domain.MilestoneDone || m.HeadCommit == "" {
			continue
		}
		on, err := addedSince(ctx, repo, m.HeadCommit, record.BaseCommit, tip)
		if err != nil {
			return false, nil, err
		}
		if !on {
			continue
		}
		id, err := domain.ParseID(domain.KindMilestone, m.ID)
		if err != nil {
			return false, nil, err
		}
		if cfg.Loop.CommitPerTask && m.HeadCommit == m.BaseCommit {
			if m.MergedAt == "" {
				commitless = append(commitless, id)
			}
			continue
		}
		merged, err := mergedInto(ctx, svc, cfg, projectDir, id, baseRef)
		if err != nil || !merged {
			return false, nil, err
		}
		worked = true
	}
	if !worked {
		return false, nil, nil
	}
	return true, commitless, nil
}

func initiativeGit(ctx context.Context, svc *service.Service, initiativeID int64) (domain.InitiativeGit, error) {
	// The service read limits the store read to this project.
	if _, err := svc.GetInitiative(ctx, initiativeID); err != nil {
		return domain.InitiativeGit{}, err
	}
	i, err := svc.Store().GetInitiative(ctx, initiativeID)
	if err != nil {
		return domain.InitiativeGit{}, err
	}
	return i.Git, nil
}

// addedSince reports whether commit is reachable from tip but not from base.
func addedSince(ctx context.Context, repo git.Repo, commit, base, tip string) (bool, error) {
	if ok, err := repo.CommitExists(ctx, commit); err != nil || !ok {
		return false, err
	}
	if ok, err := repo.IsAncestor(ctx, commit, tip); err != nil || !ok {
		return false, err
	}
	old, err := repo.IsAncestor(ctx, commit, base)
	return !old, err
}

// mergedInto reports whether the milestone is merged into ref, or with an empty
// ref into its repository base.
func mergedInto(ctx context.Context, svc *service.Service, cfg *config.Config, projectDir string, milestoneID int64, ref string) (bool, error) {
	in, err := drift.NewInput(ctx, svc, cfg, projectDir, milestoneID)
	if err != nil {
		return false, err
	}
	in = in.OnRepositoryBase()
	in.BaseRef = ref
	report, err := drift.Check(ctx, in)
	if err != nil {
		return false, err
	}
	return report.State == drift.StateMerged, nil
}

// findUnmerged lists the milestones merged into the initiative branch and not
// into the repository base. With no ref of the branch left to judge by, it lists
// the DONE milestones the repository base lacks. A milestone whose check fails
// is skipped with a warning.
func (r *DropResult) findUnmerged(ctx context.Context, svc *service.Service, cfg *config.Config, projectDir string, repo git.Repo, initiativeID int64) error {
	branchRef := ""
	for _, ref := range []string{"refs/heads/" + r.Branch, "refs/remotes/" + cfg.Git.Remote + "/" + r.Branch} {
		ok, err := repo.RefExists(ctx, ref)
		if err != nil {
			return err
		}
		if ok {
			branchRef = ref
			break
		}
	}
	ms, err := svc.ListMilestones(ctx, initiativeID, service.ListOptions{})
	if err != nil {
		return err
	}
	for _, m := range ms {
		if m.Status == domain.MilestoneCancelled || m.MergedAt != "" || (branchRef == "" && m.Status != domain.MilestoneDone) {
			continue
		}
		id, err := domain.ParseID(domain.KindMilestone, m.ID)
		if err != nil {
			return err
		}
		onBranch := true
		if branchRef != "" {
			onBranch, err = mergedInto(ctx, svc, cfg, projectDir, id, branchRef)
		}
		onBase := false
		if err == nil && onBranch {
			onBase, err = mergedInto(ctx, svc, cfg, projectDir, id, "")
		}
		// Another repository's milestone is not on this branch.
		if otherRepository(err) {
			continue
		}
		if err != nil {
			r.Warnings = append(r.Warnings, fmt.Sprintf("could not check %s: %v", m.ID, err))
			continue
		}
		if onBranch && !onBase {
			r.Unmerged = append(r.Unmerged, m.ID)
		}
	}
	return nil
}

// checkPullRequest returns an errs.ErrNeedsHuman while a milestone not recorded
// as merged has a pull request.
func (r *DropResult) checkPullRequest(ctx context.Context, svc *service.Service, initiativeID int64) error {
	ms, err := svc.ListMilestones(ctx, initiativeID, service.ListOptions{})
	if err != nil {
		return err
	}
	var recorded []string
	for _, m := range ms {
		if m.PullRequest != nil && m.MergedAt == "" {
			recorded = append(recorded, m.ID)
		}
	}
	if len(recorded) == 0 {
		return nil
	}
	return fmt.Errorf("%w: a pull request is still recorded on %s of %s, not recorded as merged; if it has merged, run %s sync, otherwise run %s pr unlink --initiative %s, or pass --force to drop the branch anyway",
		errs.ErrNeedsHuman, strings.Join(recorded, ", "), r.Initiative, names.Binary, names.Binary, r.Initiative)
}

// recordCommitless records as merged the commit-less milestones of a branch
// retirable against the local repository base, and takes them out of Unmerged.
// With force, a failure is a warning.
func (r *DropResult) recordCommitless(ctx context.Context, svc *service.Service, cfg *config.Config, projectDir string, repo git.Repo, initiativeID int64, force bool, record recordFunc) error {
	if !cfg.Loop.CommitPerTask {
		return nil
	}
	fail := func(err error) error {
		if !force {
			return err
		}
		r.Warnings = append(r.Warnings, err.Error())
		return nil
	}
	judge := func() ([]int64, error) {
		base, err := primaryBase(ctx, svc)
		if err != nil {
			return nil, err
		}
		baseRef := "refs/heads/" + base
		if ok, err := repo.RefExists(ctx, baseRef); err != nil || !ok {
			return nil, err
		}
		_, commitless, err := Retirable(ctx, svc, cfg, projectDir, initiativeID, baseRef)
		return commitless, err
	}
	commitless, err := judge()
	if err != nil {
		return fail(fmt.Errorf("could not judge whether %s is retirable: %w", r.Branch, err))
	}
	recordMerged, now := recorderFor(svc, record, time.Time{})
	for _, id := range commitless {
		ref := domain.FormatID(domain.KindMilestone, id)
		done, err := recordMerged(ctx, id, now)
		if err != nil {
			if err := fail(fmt.Errorf("could not record %s as merged: %w", ref, err)); err != nil {
				return err
			}
			continue
		}
		r.Unmerged = slices.DeleteFunc(r.Unmerged, func(m string) bool { return m == ref })
		if done {
			r.RecordedMerged = append(r.RecordedMerged, ref)
		}
	}
	return nil
}

// checkDroppable returns nil when dropping the branch leaves no work behind,
// and otherwise an errs.ErrNeedsHuman saying what it would leave.
func (r *DropResult) checkDroppable(ctx context.Context, svc *service.Service, cfg *config.Config, projectDir string, repo git.Repo, initiativeID int64, record domain.InitiativeGit) error {
	refuse := func(why string) error {
		return fmt.Errorf("%w: %s; pass --force to drop it anyway", errs.ErrNeedsHuman, why)
	}
	if !r.BranchExists {
		return refuse(fmt.Sprintf("initiative branch %s of %s does not exist locally, so what it holds cannot be checked", r.Branch, r.Initiative))
	}
	branchRef := "refs/heads/" + r.Branch
	tip, err := repo.RevParse(ctx, branchRef)
	if err != nil || tip == record.BaseCommit {
		return err
	}
	base, err := primaryBase(ctx, svc)
	if err != nil {
		return err
	}
	baseRef := "refs/heads/" + base
	if ok, err := repo.RefExists(ctx, baseRef); err != nil {
		return err
	} else if !ok {
		return refuse(fmt.Sprintf("base branch %s does not exist locally, so the work on %s cannot be checked against it", base, r.Branch))
	}
	if ok, err := repo.IsAncestor(ctx, tip, baseRef); err != nil || ok {
		return err
	}
	if ok, _, err := Retirable(ctx, svc, cfg, projectDir, initiativeID, baseRef); err != nil || ok {
		return err
	}
	commits, err := repo.Log(ctx, baseRef+".."+branchRef)
	if err != nil {
		return err
	}
	var left strings.Builder
	if len(r.Unmerged) > 0 {
		fmt.Fprintf(&left, "\n  unmerged milestones: %s", strings.Join(r.Unmerged, ", "))
	}
	for i, c := range commits {
		if i == maxCommitsListed {
			fmt.Fprintf(&left, "\n  and %d more commit(s)", len(commits)-i)
			break
		}
		fmt.Fprintf(&left, "\n  %.12s %s", c.Hash, c.Subject)
	}
	return refuse(fmt.Sprintf("dropping %s of %s would leave behind work that %s lacks:%s\nmerge it into %s first", r.Branch, r.Initiative, base, left.String(), base))
}
