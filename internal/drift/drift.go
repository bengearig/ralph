// Package drift compares a milestone's recorded git state with its branch
// and explains, per task, where the recorded work is now.
package drift

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

// TrailerKey is the commit trailer naming the task a loop commit belongs to.
const TrailerKey = "Ralph-Task"

// State is how a milestone's branch relates to its record.
type State string

const (
	StateBranchMissing State = "branch_missing"
	StateUnrecorded    State = "unrecorded"
	StateMerged        State = "merged"
	StateUnchanged     State = "unchanged"
	StateAhead         State = "ahead"
	StateBehind        State = "behind"
	StateDiverged      State = "diverged"
)

// MergedBy is how a merged milestone was found in the base branch.
const (
	MergedByAncestry = "ancestry"
	MergedByTasks    = "tasks"
	// MergedByRecord is a milestone without commits, merged on the word of its
	// merged_at.
	MergedByRecord = "record"
)

// Match is the matcher that found a DONE task's work on the branch.
type Match string

const (
	MatchPresent Match = "present"
	MatchTrailer Match = "trailer"
	MatchPatchID Match = "patch_id"
	MatchSubject Match = "subject"
	MatchMissing Match = "missing"
)

// Input is what Check needs beyond the store.
type Input struct {
	Service application.Application
	Repo    git.Repo
	// MilestoneID is the milestone to check.
	MilestoneID int64
	// BaseBranch is the milestone's effective base: its initiative's branch
	// when recorded, else RepositoryBase.
	BaseBranch string
	// RepositoryBase is the base branch of the milestone's repository record.
	// A milestone merged into it counts as merged, unless BaseRef is set.
	RepositoryBase string
	// EmptyDoneMerged counts a DONE milestone with no commits of its own as
	// merged once the base ref contains its branch or it is recorded as merged.
	EmptyDoneMerged bool
	// Remote is the git remote whose remote-tracking refs stand in for
	// missing local branches; it is required.
	Remote string
	// BaseRef, when set, replaces the local base ref as the ref merged-ness is
	// judged against. It must resolve to a commit.
	BaseRef string
	// TemplateBranch is the template-derived branch name, used when the
	// milestone has no recorded branch.
	TemplateBranch string
	// Subjects renders the commit subject the loop gives a task; a commit
	// matching it is the task's. Nil disables the subject matcher.
	Subjects func(service.TaskView) []string
	// Connected marks a clone of a hosted project, whose branches other clones
	// also work on.
	Connected bool

	previewBranch, previewRef string
}

// OnRepositoryBase returns a copy of in that judges against the repository
// base instead of the effective base.
func (in Input) OnRepositoryBase() Input {
	in.BaseBranch = in.RepositoryBase
	return in
}

// onInitiativeBranch reports whether the effective base is an initiative
// branch.
func (in Input) onInitiativeBranch() bool {
	return in.RepositoryBase != "" && in.BaseBranch != in.RepositoryBase
}

// Recorded is the milestone's git state as stored.
type Recorded struct {
	Branch     string `json:"branch"`
	BaseCommit string `json:"base_commit"`
	HeadCommit string `json:"head_commit"`
}

// Commit is a commit listed in a report.
type Commit struct {
	Hash    string `json:"hash"`
	Subject string `json:"subject"`
}

// TaskFinding says where a DONE task's work is on the branch.
type TaskFinding struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	RecordedCommit string `json:"recorded_commit"`
	Match          Match  `json:"match"`
	// Commit is the commit holding the task's work, or "" when missing.
	Commit string `json:"commit"`
}

// Report is the result of Check.
type Report struct {
	Milestone string   `json:"milestone"`
	Branch    string   `json:"branch"`
	BaseRef   string   `json:"base_ref"`
	Recorded  Recorded `json:"recorded"`
	// Tip is the branch's current commit, or "" when the branch is missing.
	Tip string `json:"tip"`
	// BranchExists reports whether the local branch exists.
	BranchExists bool  `json:"branch_exists"`
	State        State `json:"state"`
	// MergedBy is, for merged, one of the MergedBy constants.
	MergedBy string `json:"merged_by,omitempty"`
	// RemoteBranchExists reports, for branch_missing, whether
	// <remote>/<branch> exists.
	RemoteBranchExists bool `json:"remote_branch_exists"`
	// ExtraCommits are the commits beyond the recorded head, for ahead.
	ExtraCommits []Commit `json:"extra_commits,omitempty"`
	// LostCommits are the recorded commits no longer on the branch, for
	// behind.
	LostCommits         []Commit      `json:"lost_commits,omitempty"`
	Tasks               []TaskFinding `json:"tasks"`
	UnattributedCommits []Commit      `json:"unattributed_commits"`
	// ProposedBase is the base reconcile --accept would record.
	ProposedBase string `json:"proposed_base,omitempty"`
	// Unstarted reports whether the milestone has no work of its own: an
	// existing branch whose recorded head equals its recorded base and with
	// no DONE tasks. Always present.
	Unstarted bool `json:"unstarted"`

	// remote names the remote RemoteBranchExists was checked against.
	remote string
}

// Clean reports whether the branch is exactly as recorded.
func (r Report) Clean() bool { return r.State == StateUnchanged }

// Summary describes the state in one line.
func (r Report) Summary() string {
	head := short(r.Recorded.HeadCommit)
	switch r.State {
	case StateBranchMissing:
		s := fmt.Sprintf("%s branch %s does not exist locally", r.Milestone, r.Branch)
		if r.RemoteBranchExists {
			s += fmt.Sprintf(" (%s/%s exists)", r.remote, r.Branch)
		}
		return s
	case StateUnrecorded:
		return fmt.Sprintf("%s has no recorded head for branch %s (tip %s)", r.Milestone, r.Branch, short(r.Tip))
	case StateMerged:
		s := fmt.Sprintf("%s branch %s is already merged into %s", r.Milestone, r.Branch, shortRef(r.BaseRef))
		if r.MergedBy == MergedByTasks {
			s += " (squash or rebase merge)"
		}
		if r.MergedBy == MergedByRecord {
			s += " (recorded as merged)"
		}
		if !r.BranchExists {
			s += " (branch deleted)"
		}
		return s
	case StateUnchanged:
		return fmt.Sprintf("%s branch %s is at its recorded head %s", r.Milestone, r.Branch, head)
	case StateAhead:
		return fmt.Sprintf("%s branch %s is %s ahead of its recorded head %s",
			r.Milestone, r.Branch, plural(len(r.ExtraCommits), "commit"), head)
	case StateBehind:
		return fmt.Sprintf("%s branch %s is %s behind its recorded head %s",
			r.Milestone, r.Branch, plural(len(r.LostCommits), "commit"), head)
	case StateDiverged:
		return fmt.Sprintf("%s has diverged from its recorded head %s", r.Milestone, head)
	}
	return fmt.Sprintf("%s is in state %s", r.Milestone, r.State)
}

func short(hash string) string {
	if len(hash) > 12 {
		return hash[:12]
	}
	return hash
}

func shortRef(ref string) string {
	if s, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
		return s
	}
	return strings.TrimPrefix(ref, "refs/remotes/")
}

func plural(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// Check builds the drift report for a milestone. It writes nothing.
func Check(ctx context.Context, in Input) (Report, error) {
	return check(ctx, in, "")
}

// check is Check with the recorded branch replaced by branch when it is
// non-empty, as if the record already pointed there.
func check(ctx context.Context, in Input, branch string) (Report, error) {
	r, err := checkBase(ctx, in, branch)
	if err != nil || r.State == StateMerged || in.BaseRef != "" || !in.onInitiativeBranch() {
		return r, err
	}
	onBase, err := checkBase(ctx, in.OnRepositoryBase(), branch)
	if err != nil || onBase.State == StateMerged {
		return onBase, err
	}
	return r, nil
}

// checkBase is check against in's base only.
func checkBase(ctx context.Context, in Input, branch string) (Report, error) {
	if in.Service == nil {
		return Report{}, errors.New("drift: no service")
	}
	if strings.TrimSpace(in.Remote) == "" {
		return Report{}, fmt.Errorf("%w: drift needs a git remote", domain.ErrInvalid)
	}
	m, err := in.Service.WorkMilestone(ctx, in.MilestoneID)
	if err != nil {
		return Report{}, err
	}
	if branch != "" {
		m.Branch = branch
	}
	tasks, err := in.Service.WorkTasks(ctx, service.TaskFilter{MilestoneID: in.MilestoneID, IncludeArchived: true, Statuses: []domain.Status{domain.StatusDone}, WithOriginIDs: true})
	if err != nil {
		return Report{}, err
	}
	work, err := in.Service.WorkOf(ctx, in.MilestoneID)
	if err != nil {
		return Report{}, err
	}
	r := Report{
		Milestone:           work.DisplayID,
		Recorded:            Recorded{Branch: m.Branch, BaseCommit: m.BaseCommit, HeadCommit: m.HeadCommit},
		remote:              in.Remote,
		Tasks:               []TaskFinding{},
		UnattributedCommits: []Commit{},
	}
	r.Branch = m.Branch
	if r.Branch == "" {
		r.Branch = in.TemplateBranch
	}
	if r.Branch == "" {
		return Report{}, fmt.Errorf("%w: %s has no recorded branch and no template branch was given", domain.ErrInvalid, work.DisplayID)
	}
	if in.BaseRef != "" {
		ok, err := in.Repo.RefExists(ctx, in.BaseRef)
		if err != nil {
			return Report{}, err
		}
		if !ok {
			return Report{}, fmt.Errorf("%w: base ref %q does not resolve to a commit", domain.ErrInvalid, in.BaseRef)
		}
		r.BaseRef = in.BaseRef
	} else if r.BaseRef, err = baseRef(ctx, in.Repo, in.BaseBranch, in.Remote); err != nil {
		if in.onInitiativeBranch() && errors.Is(err, domain.ErrInvalid) {
			err = fmt.Errorf("%w: initiative branch %q of %s exists neither locally nor as %s/%s; restore it, or run: %s initiative drop-branch %s",
				domain.ErrInvalid, in.BaseBranch, work.Initiative.ID, in.Remote, in.BaseBranch, names.Binary, work.Initiative.ID)
		}
		return Report{}, err
	}

	// No commit can show a milestone without any in a base, so its record does.
	recordedMerge := in.EmptyDoneMerged && m.Status == domain.MilestoneDone && m.MergedAt != "" &&
		r.Recorded.HeadCommit != "" && r.Recorded.HeadCommit == r.Recorded.BaseCommit

	tipRef := in.BranchRef(r.Branch)
	exists, err := in.Repo.RefExists(ctx, tipRef)
	if err != nil {
		return Report{}, err
	}
	r.BranchExists = exists
	if !exists {
		if r.RemoteBranchExists, err = in.Repo.RefExists(ctx, remoteRef(in.Remote, r.Branch)); err != nil {
			return Report{}, err
		}
		wasMerged, err := merged(ctx, in.Repo, r.Recorded.HeadCommit, r.Recorded.BaseCommit, r.BaseRef)
		if err != nil {
			return Report{}, err
		}
		if wasMerged {
			r.State = StateMerged
			r.MergedBy = MergedByAncestry
			if err := findTasks(ctx, in, &r, r.Recorded.HeadCommit, tasks); err != nil {
				return Report{}, err
			}
			return r, nil
		}
		found, ok, err := mergedByTasks(ctx, in.Repo, r.Recorded.HeadCommit, r.Recorded.BaseCommit, r.BaseRef, tasks)
		if err != nil {
			return Report{}, err
		}
		if ok {
			r.State, r.MergedBy, r.Tasks = StateMerged, MergedByTasks, found
			return r, nil
		}
		r.State = StateBranchMissing
		if recordedMerge {
			r.State, r.MergedBy = StateMerged, MergedByRecord
		}
		r.listMissing(tasks)
		return r, nil
	}
	if r.Tip, err = in.Repo.RevParse(ctx, tipRef); err != nil {
		return Report{}, err
	}
	r.Unstarted = r.Recorded.HeadCommit != "" && r.Recorded.HeadCommit == r.Recorded.BaseCommit && len(tasks) == 0
	if r.ProposedBase, err = proposedBase(ctx, in.Repo, r.Recorded.BaseCommit, r.Tip, r.BaseRef, r.Unstarted); err != nil {
		return Report{}, err
	}
	emptyDone := in.EmptyDoneMerged && m.Status == domain.MilestoneDone
	if r.State, err = state(ctx, in.Repo, &r, emptyDone); err != nil {
		return Report{}, err
	}
	if r.State == StateMerged {
		r.MergedBy = MergedByAncestry
	} else if r.State != StateUnrecorded {
		found, ok, err := mergedByTasks(ctx, in.Repo, r.Tip, r.Recorded.BaseCommit, r.BaseRef, tasks)
		if err != nil {
			return Report{}, err
		}
		if ok {
			r.State, r.MergedBy, r.Tasks = StateMerged, MergedByTasks, found
			return r, nil
		}
		if recordedMerge && r.Tip == r.Recorded.HeadCommit {
			r.State, r.MergedBy = StateMerged, MergedByRecord
			r.listMissing(tasks)
			return r, nil
		}
	}
	switch r.State {
	case StateAhead:
		if r.ExtraCommits, err = commits(ctx, in.Repo, r.Recorded.HeadCommit+".."+r.Tip); err != nil {
			return Report{}, err
		}
	case StateBehind:
		if r.LostCommits, err = commits(ctx, in.Repo, r.Tip+".."+r.Recorded.HeadCommit); err != nil {
			return Report{}, err
		}
	}
	if err := findTasks(ctx, in, &r, r.Tip, tasks); err != nil {
		return Report{}, err
	}
	return r, nil
}

// listMissing lists tasks as held by no commit.
func (r *Report) listMissing(tasks []service.TaskView) {
	for _, t := range tasks {
		r.Tasks = append(r.Tasks, TaskFinding{ID: t.ID, Title: t.Title, RecordedCommit: t.Commit, Match: MatchMissing})
	}
}

func remoteRef(remote, branch string) string { return "refs/remotes/" + remote + "/" + branch }

// baseRef returns the first of the local and remote-tracking refs for the base
// branch that exists.
func baseRef(ctx context.Context, repo git.Repo, branch, remote string) (string, error) {
	if strings.TrimSpace(branch) == "" {
		return "", fmt.Errorf("%w: the base branch of the repository record is not set", domain.ErrInvalid)
	}
	candidates := []string{"refs/heads/" + branch, remoteRef(remote, branch)}
	for _, ref := range candidates {
		ok, err := repo.RefExists(ctx, ref)
		if err != nil {
			return "", err
		}
		if ok {
			return ref, nil
		}
	}
	return "", fmt.Errorf("%w: base branch %q of the repository record exists neither locally nor as %s/%s",
		domain.ErrInvalid, branch, remote, branch)
}

// proposedBase is the recorded base while it is still an ancestor of the tip,
// otherwise the merge-base of tip and base ref ("" without shared history).
// An unstarted milestone whose tip is in the base ref proposes the tip: the
// branch carries nothing the base branch lacks.
func proposedBase(ctx context.Context, repo git.Repo, recorded, tip, baseRef string, unstarted bool) (string, error) {
	if unstarted {
		ok, err := repo.IsAncestor(ctx, tip, baseRef)
		if err != nil || ok {
			return tip, err
		}
	}
	if recorded != "" {
		ok, err := isAncestor(ctx, repo, recorded, tip)
		if err != nil || ok {
			return recorded, err
		}
	}
	mb, _, err := repo.MergeBase(ctx, tip, baseRef)
	return mb, err
}

// isAncestor is git.Repo.IsAncestor that treats a missing ancestor object as
// not an ancestor.
func isAncestor(ctx context.Context, repo git.Repo, ancestor, descendant string) (bool, error) {
	ok, err := repo.CommitExists(ctx, ancestor)
	if err != nil || !ok {
		return false, err
	}
	return repo.IsAncestor(ctx, ancestor, descendant)
}

// merged reports whether head is already in baseRef: it exists, is not the
// recorded base (a branch with no commits of its own), and is an ancestor of
// baseRef. A missing head is not merged.
func merged(ctx context.Context, repo git.Repo, head, base, baseRef string) (bool, error) {
	if head == "" || (base != "" && head == base) {
		return false, nil
	}
	return isAncestor(ctx, repo, head, baseRef)
}

// mergedByTasks runs the squash/rebase check over lower..baseRef, where lower
// is head if its object exists, else base if it does; with neither it is not
// merged.
func mergedByTasks(ctx context.Context, repo git.Repo, head, base, baseRef string, tasks []service.TaskView) ([]TaskFinding, bool, error) {
	lower := ""
	for _, c := range []string{head, base} {
		if c == "" {
			continue
		}
		ok, err := repo.CommitExists(ctx, c)
		if err != nil {
			return nil, false, err
		}
		if ok {
			lower = c
			break
		}
	}
	if lower == "" || len(tasks) == 0 {
		return nil, false, nil
	}
	found, all, err := tasksInBase(ctx, repo, lower, baseRef, tasks)
	if err != nil || !all {
		return nil, false, err
	}
	return found, true, nil
}

func state(ctx context.Context, repo git.Repo, r *Report, emptyDone bool) (State, error) {
	head := r.Recorded.HeadCommit
	if head == "" {
		return StateUnrecorded, nil
	}
	if emptyDone && head == r.Recorded.BaseCommit {
		ok, err := repo.IsAncestor(ctx, r.Tip, r.BaseRef)
		if err != nil {
			return "", err
		}
		if ok {
			return StateMerged, nil
		}
	}
	base := r.Recorded.BaseCommit
	if base == "" {
		base = r.ProposedBase
	}
	if !r.Unstarted {
		wasMerged, err := merged(ctx, repo, r.Tip, base, r.BaseRef)
		if err != nil {
			return "", err
		}
		if wasMerged {
			return StateMerged, nil
		}
	}
	if r.Tip == head {
		return StateUnchanged, nil
	}
	headExists, err := repo.CommitExists(ctx, head)
	if err != nil {
		return "", err
	}
	if !headExists {
		return StateDiverged, nil
	}
	if ok, err := repo.IsAncestor(ctx, head, r.Tip); err != nil || ok {
		return StateAhead, err
	}
	if ok, err := repo.IsAncestor(ctx, r.Tip, head); err != nil || ok {
		return StateBehind, err
	}
	return StateDiverged, nil
}

func commits(ctx context.Context, repo git.Repo, rangeSpec string) ([]Commit, error) {
	log, err := repo.Log(ctx, rangeSpec)
	if err != nil {
		return nil, err
	}
	out := make([]Commit, 0, len(log))
	for _, c := range log {
		out = append(out, Commit{Hash: c.Hash, Subject: c.Subject})
	}
	return out, nil
}

// findTasks runs the matchers for each DONE task against the candidates
// <base ref>..<head>, newest first, and lists the candidates no task claims.
func findTasks(ctx context.Context, in Input, r *Report, head string, tasks []service.TaskView) error {
	candidates, err := in.Repo.Log(ctx, r.BaseRef+".."+head, TrailerKey)
	if err != nil {
		return err
	}
	patchID := cachedPatchID(ctx, in.Repo.PatchID)

	claimed := map[string]bool{}
	for _, t := range tasks {
		f := TaskFinding{ID: t.ID, Title: t.Title, RecordedCommit: t.Commit, Match: MatchMissing}
		f.Match, f.Commit, err = match(ctx, in, head, t, candidates, patchID)
		if err != nil {
			return fmt.Errorf("matching %s: %w", t.ID, err)
		}
		if f.Commit != "" {
			claimed[f.Commit] = true
		}
		r.Tasks = append(r.Tasks, f)
	}
	for _, c := range candidates {
		if !claimed[c.Hash] {
			r.UnattributedCommits = append(r.UnattributedCommits, Commit{Hash: c.Hash, Subject: c.Subject})
		}
	}
	return nil
}

func match(ctx context.Context, in Input, head string, t service.TaskView, candidates []git.LogCommit,
	patchID func(string) (string, error)) (Match, string, error) {
	recordedExists := false
	if t.Commit != "" {
		ok, err := in.Repo.CommitExists(ctx, t.Commit)
		if err != nil {
			return "", "", err
		}
		recordedExists = ok
		if ok {
			present, err := in.Repo.IsAncestor(ctx, t.Commit, head)
			if err != nil {
				return "", "", err
			}
			if present {
				return MatchPresent, t.Commit, nil
			}
		}
	}

	if hash, err := trailerCommit(t.ID, t.OriginIDs, candidates); err != nil || hash != "" {
		return MatchTrailer, hash, err
	}

	if recordedExists {
		want, err := patchID(t.Commit)
		if err != nil {
			return "", "", err
		}
		if want != "" {
			for _, c := range candidates {
				got, err := patchID(c.Hash)
				if err != nil {
					return "", "", err
				}
				if got == want {
					return MatchPatchID, c.Hash, nil
				}
			}
		}
	}

	if in.Subjects != nil {
		for _, want := range in.Subjects(t) {
			if want == "" {
				continue
			}
			for _, c := range candidates {
				if c.Subject == want {
					return MatchSubject, c.Hash, nil
				}
			}
		}
	}
	return MatchMissing, "", nil
}

// cachedPatchID memoises fn per commit.
func cachedPatchID(ctx context.Context, fn func(context.Context, string) (string, error)) func(string) (string, error) {
	cache := map[string]string{}
	return func(hash string) (string, error) {
		if id, ok := cache[hash]; ok {
			return id, nil
		}
		id, err := fn(ctx, hash)
		if err != nil {
			return "", err
		}
		cache[hash] = id
		return id, nil
	}
}

// trailerCommit returns the first of candidates whose Ralph-Task trailer
// names taskID, or failing that one of origins, or "".
// Another clone's number may be an unrelated task's here, so origins are only a second chance.
func trailerCommit(taskID string, origins []service.OriginIDView, candidates []git.LogCommit) (string, error) {
	ids := []string{taskID}
	for _, o := range origins {
		ids = append(ids, o.ID)
	}
	want := make([]int64, len(ids))
	for i, v := range ids {
		n, err := domain.ParseID(domain.KindTask, v)
		if err != nil {
			return "", err
		}
		want[i] = n
	}
	if hash := namingCommit(want[:1], candidates); hash != "" {
		return hash, nil
	}
	return namingCommit(want[1:], candidates), nil
}

// namingCommit returns the first of candidates with a Ralph-Task trailer
// naming one of ids, or "".
func namingCommit(ids []int64, candidates []git.LogCommit) string {
	for _, c := range candidates {
		for _, v := range c.Trailers[TrailerKey] {
			if n, err := domain.ParseID(domain.KindTask, strings.TrimSpace(v)); err == nil && slices.Contains(ids, n) {
				return c.Hash
			}
		}
	}
	return ""
}
