package basebranch

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

// SyncOptions selects optional parts of Sync.
type SyncOptions struct {
	// DryRun makes every check, the fetch included, but never moves the branch.
	DryRun bool
	// DeleteBranches removes, with git's safe delete, the local branches of the
	// milestones the sync brought in and of the initiatives it retired.
	DeleteBranches bool
	// Now is the time recorded for merges; zero means the current time.
	Now time.Time

	record recordFunc
}

type recordFunc func(ctx context.Context, milestoneID int64, at time.Time) (bool, error)

func (o SyncOptions) recorder(svc application.Application) (recordFunc, time.Time) {
	return recorderFor(svc, o.record, o.Now)
}

func recorderFor(svc application.Application, record recordFunc, now time.Time) (recordFunc, time.Time) {
	if record == nil {
		record = svc.RecordMilestoneMerged
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return record, now
}

// SyncResult is what Sync did, or with DryRun would do.
type SyncResult struct {
	Remote     string        `json:"remote"`
	BaseBranch string        `json:"base_branch"`
	State      git.BaseState `json:"state"`
	Behind     int           `json:"behind"`
	Ahead      int           `json:"ahead"`
	// From is the local base branch's tip before the sync, To its tip after;
	// in a dry run To is the fetched remote tip.
	From     string   `json:"from"`
	To       string   `json:"to"`
	DryRun   bool     `json:"dry_run"`
	Synced   bool     `json:"synced"`
	Warnings []string `json:"warnings"`
	// NewlyMerged lists the milestones the sync brought into the base branch.
	NewlyMerged []MergedMilestone `json:"newly_merged"`
	// RecordedMerges lists the milestones the sync recorded as merged.
	RecordedMerges []string `json:"recorded_merges"`
	// RetiredBranches lists the initiative branches whose record the sync
	// cleared.
	RetiredBranches []RetiredBranch `json:"retired_initiative_branches"`
}

// RetiredBranch is an initiative branch whose work the base branch holds.
type RetiredBranch struct {
	Initiative string `json:"initiative"`
	Branch     string `json:"branch"`
	// Deleted is set when DeleteBranches removed the local branch; DeleteError
	// is git's message when it refused.
	Deleted     bool   `json:"deleted"`
	DeleteError string `json:"delete_error,omitempty"`
}

// MergedMilestone is a milestone a sync merged into the base branch.
type MergedMilestone struct {
	ID           string `json:"id"`
	OneOff       bool   `json:"one_off,omitempty"`
	Branch       string `json:"branch"`
	BranchExists bool   `json:"branch_exists"`
	MergedBy     string `json:"merged_by"`
	// BranchDeleted is set when DeleteBranches removed the local branch;
	// DeleteError is git's message when it refused.
	BranchDeleted bool   `json:"branch_deleted"`
	DeleteError   string `json:"delete_error,omitempty"`
}

func gitMessage(err error) string {
	var ge *git.Error
	if errors.As(err, &ge) && ge.Msg != "" {
		return ge.Msg
	}
	return err.Error()
}

func otherRepository(err error) bool {
	_, ok := errors.AsType[*drift.OtherRepositoryError](err)
	return ok
}

// primaryBase is the base branch of the project's primary repository.
func primaryBase(ctx context.Context, svc application.Application) (string, error) {
	proj, err := svc.GetProject(ctx)
	if err != nil {
		return "", err
	}
	for _, r := range proj.Repositories {
		if b := strings.TrimSpace(r.BaseBranch); r.Primary && b != "" {
			return b, nil
		}
	}
	return "", fmt.Errorf("%w: the project has no primary repository with a base branch", domain.ErrInvalid)
}

// Sync fetches the base branch of the work tree's repository from git.remote and
// fast-forwards the local one to it. It records merges of that repository's
// milestones only, and retires initiative branches only in the primary one. It
// never pushes, merges, rewrites, or switches branches, and deletes only when
// opts.DeleteBranches is set: the local branches of the milestones it brought in
// and of the initiatives it retired, with git's safe delete. It clears the record
// of each initiative branch that is retirable, first recording as merged the
// commit-less milestones Retirable hands back.
// What another clone has claimed is neither recorded nor retired.
func Sync(ctx context.Context, svc application.Application, cfg *config.Config, projectDir string, opts SyncOptions) (SyncResult, error) {
	remote := cfg.Git.Remote
	res := SyncResult{Remote: remote, DryRun: opts.DryRun, Warnings: []string{}, NewlyMerged: []MergedMilestone{}, RecordedMerges: []string{}, RetiredBranches: []RetiredBranch{}}

	repository, err := drift.WorkTreeRepository(ctx, svc, cfg)
	if err != nil {
		return res, err
	}
	branch := strings.TrimSpace(repository.BaseBranch)
	if branch == "" {
		return res, fmt.Errorf("%w: repository %q has no base branch", domain.ErrInvalid, repository.Name)
	}
	res.BaseBranch = branch

	if err := checkLoopLock(cfg, projectDir, "syncing can move the checked-out branch"); err != nil {
		return res, err
	}

	repo, err := git.Open(ctx, projectDir)
	if err != nil {
		return res, err
	}
	if err := repo.FetchBranch(ctx, remote, branch); err != nil {
		return res, fmt.Errorf("%w: could not fetch %s/%s: %s", errs.ErrNeedsHuman, remote, branch, gitMessage(err))
	}
	st, err := repo.CompareBase(ctx, remote, branch)
	if errors.Is(err, git.ErrNoLocalBase) {
		return res, fmt.Errorf("base branch %s does not exist locally; create it with git before syncing", branch)
	}
	if err != nil {
		return res, err
	}
	res.State, res.Behind, res.Ahead, res.From, res.To = st.State, st.Behind, st.Ahead, st.Local, st.Local

	switch st.State {
	case git.BaseAhead:
		res.Warnings = append(res.Warnings, fmt.Sprintf("%s is %d commit(s) ahead of %s/%s; nothing to sync", branch, st.Ahead, remote, branch))
		if !opts.DryRun {
			res.recordMerges(ctx, svc, cfg, projectDir, st.Local, opts)
		}
	case git.BaseDiverged:
		return res, fmt.Errorf("%w: local %s and %s/%s have diverged (%d ahead, %d behind); sync only fast-forwards, so reconcile them by hand, for example git pull --rebase %s %s",
			errs.ErrNeedsHuman, branch, remote, branch, st.Ahead, st.Behind, remote, branch)
	case git.BaseBehind:
		if opts.DryRun {
			res.To = st.Remote
			if err := res.reportMerged(ctx, svc, cfg, projectDir); err != nil {
				return res, err
			}
			break
		}
		if err := repo.FastForwardBranch(ctx, remote, branch); err != nil {
			return res, fmt.Errorf("%w: could not fast-forward %s: %s", errs.ErrNeedsHuman, branch, gitMessage(err))
		}
		if res.To, err = repo.RevParse(ctx, "refs/heads/"+branch); err != nil {
			return res, err
		}
		res.Synced = true
		if err := res.reportMerged(ctx, svc, cfg, projectDir); err != nil {
			return res, err
		}
		res.recordMerges(ctx, svc, cfg, projectDir, res.To, opts)
		if opts.DeleteBranches {
			res.deleteBranches(ctx, repo)
		}
	}
	if st.State == git.BaseCurrent && !opts.DryRun {
		res.recordMerges(ctx, svc, cfg, projectDir, st.Local, opts)
	}
	if repository.Primary {
		res.retireBranches(ctx, svc, cfg, projectDir, repo, opts)
	}
	return res, nil
}

// recordMerges never fails the sync: an error becomes a warning.
func (r *SyncResult) recordMerges(ctx context.Context, svc application.Application, cfg *config.Config, projectDir, head string, opts SyncOptions) {
	record, now := opts.recorder(svc)
	ids, warnings, err := recordMerges(ctx, svc, record, cfg, projectDir, head, now)
	r.RecordedMerges = append(r.RecordedMerges, ids...)
	r.Warnings = append(r.Warnings, warnings...)
	if err != nil {
		r.Warnings = append(r.Warnings, fmt.Sprintf("could not record merges: %v", err))
	}
}

func (r *SyncResult) reportMerged(ctx context.Context, svc application.Application, cfg *config.Config, projectDir string) error {
	merged, warnings, err := NewlyMerged(ctx, svc, cfg, projectDir, r.From, r.To)
	if err != nil {
		return err
	}
	r.NewlyMerged = merged
	r.Warnings = append(r.Warnings, warnings...)
	return nil
}

func (r *SyncResult) deleteBranches(ctx context.Context, repo git.Repo) {
	for i := range r.NewlyMerged {
		m := &r.NewlyMerged[i]
		if !m.BranchExists {
			continue
		}
		m.BranchDeleted, m.DeleteError = r.deleteBranch(ctx, repo, m.Branch)
	}
}

// deleteBranch removes a local branch with git's safe delete and warns when it
// is kept; refusal is git's message.
func (r *SyncResult) deleteBranch(ctx context.Context, repo git.Repo, branch string) (deleted bool, refusal string) {
	if branch == r.BaseBranch {
		r.Warnings = append(r.Warnings, fmt.Sprintf("kept branch %s: it is the base branch", branch))
		return false, ""
	}
	if err := repo.DeleteBranch(ctx, branch); err != nil {
		refusal = gitMessage(err)
		r.Warnings = append(r.Warnings, fmt.Sprintf("kept branch %s: %s", branch, refusal))
		return false, refusal
	}
	return true, ""
}

// retireBranches clears the record of every initiative branch retirable
// against r.To. Like recordMerges it never fails the sync; a branch whose
// commit-less milestones cannot be recorded is kept for a later one.
func (r *SyncResult) retireBranches(ctx context.Context, svc application.Application, cfg *config.Config, projectDir string, repo git.Repo, opts SyncOptions) {
	initiatives, err := svc.ListInitiatives(ctx, service.ListOptions{})
	if err != nil {
		r.Warnings = append(r.Warnings, fmt.Sprintf("could not retire initiative branches: %v", err))
		return
	}
	for _, i := range initiatives {
		if err := r.retireBranch(ctx, svc, cfg, projectDir, repo, i.ID, opts); err != nil {
			r.Warnings = append(r.Warnings, fmt.Sprintf("could not retire the initiative branch of %s: %v", i.ID, err))
		}
	}
}

func (r *SyncResult) retireBranch(ctx context.Context, svc application.Application, cfg *config.Config, projectDir string, repo git.Repo, initiative string, opts SyncOptions) error {
	id, err := domain.ParseID(domain.KindInitiative, initiative)
	if err != nil {
		return err
	}
	record, err := svc.InitiativeGit(ctx, id)
	if err != nil || record.Branch == "" {
		return err
	}
	exists, err := repo.BranchExists(ctx, record.Branch)
	if err != nil {
		return err
	}
	if !exists {
		r.Warnings = append(r.Warnings, fmt.Sprintf("initiative branch %s of %s does not exist locally, so its record is kept; restore it, or run: %s initiative drop-branch %s",
			record.Branch, initiative, names.Binary, initiative))
		return nil
	}
	ok, commitless, err := Retirable(ctx, svc, cfg, projectDir, id, r.To)
	if err != nil || !ok {
		return err
	}
	claim, err := initiativeClaim(ctx, svc, cfg, projectDir, id)
	if err != nil {
		return err
	}
	if claim != nil {
		r.Warnings = append(r.Warnings, fmt.Sprintf("kept initiative branch %s of %s: %s",
			record.Branch, initiative, application.ClaimReason(*claim)))
		return nil
	}
	retired := RetiredBranch{Initiative: initiative, Branch: record.Branch}
	if !opts.DryRun {
		recordMerged, now := opts.recorder(svc)
		for _, mid := range commitless {
			ref := domain.FormatID(domain.KindMilestone, mid)
			done, err := recordMerged(ctx, mid, now)
			if err != nil {
				return fmt.Errorf("could not record %s as merged: %w", ref, err)
			}
			if done {
				r.RecordedMerges = append(r.RecordedMerges, ref)
			}
		}
		if err := svc.ClearInitiativeGit(ctx, id); err != nil {
			return err
		}
		if opts.DeleteBranches {
			retired.Deleted, retired.DeleteError = r.deleteBranch(ctx, repo, record.Branch)
		}
	}
	r.RetiredBranches = append(r.RetiredBranches, retired)
	return nil
}

// initiativeClaim returns the first claim another clone holds on a milestone of
// the initiative, or nil.
func initiativeClaim(ctx context.Context, svc application.Application, cfg *config.Config, projectDir string, initiativeID int64) (*service.ClaimView, error) {
	claims, err := application.ForeignClaims(ctx, svc, cfg, projectDir)
	if err != nil || len(claims) == 0 {
		return nil, err
	}
	ms, err := svc.ListMilestones(ctx, initiativeID, service.ListOptions{})
	if err != nil {
		return nil, err
	}
	for _, m := range ms {
		id, err := domain.ParseID(domain.KindMilestone, m.ID)
		if err != nil {
			return nil, err
		}
		if c, ok := claims[id]; ok {
			return &c, nil
		}
	}
	return nil, nil
}

// NewlyMerged lists the DONE milestones, in initiatives that are not archived,
// merged into the commit to but not into the commit from, in ascending
// milestone ID order. A one-off is listed by its task ID. A milestone of
// another repository is skipped, and one whose check fails is skipped with a
// warning.
func NewlyMerged(ctx context.Context, svc application.Application, cfg *config.Config, projectDir, from, to string) ([]MergedMilestone, []string, error) {
	out, warnings := []MergedMilestone{}, []string{}
	ms, err := svc.WorkMilestones(ctx, 0, service.ListOptions{})
	if err != nil {
		return nil, nil, err
	}
	type candidate struct {
		n  int64
		id string
	}
	var cands []candidate
	for _, m := range ms {
		if m.Status != domain.MilestoneDone {
			continue
		}
		n, err := domain.ParseID(domain.KindMilestone, m.ID)
		if err != nil {
			return nil, nil, err
		}
		cands = append(cands, candidate{n, m.ID})
	}
	slices.SortFunc(cands, func(a, b candidate) int { return cmp.Compare(a.n, b.n) })
	for _, c := range cands {
		display := c.id
		w, err := svc.WorkOf(ctx, c.n)
		if err == nil {
			display = w.DisplayID
			var in drift.Input
			in, err = drift.NewWorkInput(ctx, svc, cfg, projectDir, c.n)
			if err == nil {
				var after, before drift.Report
				in.BaseRef = to
				after, err = drift.Check(ctx, in)
				if err == nil && after.State == drift.StateMerged {
					in.BaseRef = from
					before, err = drift.Check(ctx, in)
					if err == nil && before.State != drift.StateMerged {
						out = append(out, MergedMilestone{ID: display, OneOff: w.OneOff, Branch: after.Branch, BranchExists: after.BranchExists, MergedBy: after.MergedBy})
					}
				}
			}
		}
		if err != nil && !otherRepository(err) {
			warnings = append(warnings, fmt.Sprintf("could not check %s: %v", display, err))
		}
	}
	return out, warnings, nil
}

// RecordMerges records, in ascending ID order, the DONE milestones of
// initiatives that are not archived and not yet recorded as merged, that are
// merged into baseRef, and returns their IDs. A milestone of another
// repository is skipped, and one whose check or recording fails is skipped with
// a warning. It writes nothing to git.
func RecordMerges(ctx context.Context, svc application.Application, cfg *config.Config, projectDir, baseRef string, now time.Time) ([]string, []string, error) {
	return recordMerges(ctx, svc, svc.RecordMilestoneMerged, cfg, projectDir, baseRef, now)
}

func recordMerges(ctx context.Context, svc application.Application, record recordFunc, cfg *config.Config, projectDir, baseRef string, now time.Time) ([]string, []string, error) {
	recorded, warnings := []string{}, []string{}
	ms, err := svc.WorkMilestones(ctx, 0, service.ListOptions{})
	if err != nil {
		return nil, nil, err
	}
	type candidate struct {
		n  int64
		id string
	}
	var cands []candidate
	for _, m := range ms {
		if m.Status != domain.MilestoneDone || m.MergedAt != "" {
			continue
		}
		n, err := domain.ParseID(domain.KindMilestone, m.ID)
		if err != nil {
			return nil, nil, err
		}
		cands = append(cands, candidate{n, m.ID})
	}
	slices.SortFunc(cands, func(a, b candidate) int { return cmp.Compare(a.n, b.n) })
	claims, err := application.ForeignClaims(ctx, svc, cfg, projectDir)
	if err != nil {
		return nil, nil, err
	}
	for _, c := range cands {
		display := c.id
		w, err := svc.WorkOf(ctx, c.n)
		if err == nil {
			display = w.DisplayID
			var in drift.Input
			in, err = drift.NewWorkInput(ctx, svc, cfg, projectDir, c.n)
			if err == nil {
				var report drift.Report
				in.BaseRef = baseRef
				report, err = drift.Check(ctx, in)
				if err == nil && report.State != drift.StateMerged {
					continue
				}
			}
		}
		if otherRepository(err) {
			continue
		}
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("could not check %s: %v", display, err))
			continue
		}
		if claim, ok := claims[c.n]; ok {
			warnings = append(warnings, fmt.Sprintf("did not record %s as merged: %s", display, application.ClaimReason(claim)))
			continue
		}
		done, err := record(ctx, c.n, now)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("could not record %s as merged: %v", display, err))
			continue
		}
		if done {
			recorded = append(recorded, display)
		}
	}
	return recorded, warnings, nil
}
