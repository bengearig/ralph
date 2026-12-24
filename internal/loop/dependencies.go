package loop

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

// Dependency states reported by DependencyCheck.
const (
	DependencySatisfied = "satisfied"
	DependencyCancelled = "cancelled"
	DependencyNotDone   = "not_done"
	DependencyNotMerged = "not_merged"
	DependencyBaseStale = "base_stale"
	DependencyUnknown   = "unknown"
)

// DependencyFinding is the outcome of checking one milestone dependency.
type DependencyFinding struct {
	ID        string `json:"id"`
	Satisfied bool   `json:"satisfied"`
	State     string `json:"state"`
	Reason    string `json:"reason,omitempty"`
	Fix       string `json:"fix,omitempty"`
}

// Message describes an unsatisfied dependency of the named milestone.
func (f DependencyFinding) Message(dependent string) string {
	return fmt.Sprintf("%s depends on %s, which %s; %s", dependent, f.ID, f.Reason, f.Fix)
}

// Unsatisfied returns the findings that are not satisfied.
func Unsatisfied(fs []DependencyFinding) []DependencyFinding {
	var out []DependencyFinding
	for _, f := range fs {
		if !f.Satisfied {
			out = append(out, f)
		}
	}
	return out
}

// DependencyMessages renders a message per unsatisfied finding.
func DependencyMessages(dependent string, fs []DependencyFinding) []string {
	var out []string
	for _, f := range Unsatisfied(fs) {
		out = append(out, f.Message(dependent))
	}
	return out
}

// DependencyCheck reports whether each of a milestone's dependencies is
// satisfied, in ascending ID order. Git is touched only for DONE dependencies.
func DependencyCheck(ctx context.Context, svc application.Application, cfg *config.Config, projectDir string, milestoneID int64) ([]DependencyFinding, error) {
	m, err := svc.GetMilestone(ctx, milestoneID)
	if err != nil {
		return nil, err
	}
	type dep struct {
		id  int64
		ref string
	}
	deps := make([]dep, 0, len(m.DependsOn))
	for _, ref := range m.DependsOn {
		id, err := domain.ParseID(domain.KindMilestone, ref)
		if err != nil {
			return nil, err
		}
		deps = append(deps, dep{id, ref})
	}
	slices.SortFunc(deps, func(a, b dep) int { return int(a.id - b.id) })

	findings := []DependencyFinding{}
	for _, d := range deps {
		f, err := CheckDependency(ctx, svc, cfg, projectDir, m, d.id)
		if err != nil {
			return nil, err
		}
		findings = append(findings, f)
	}
	return findings, nil
}

// CheckDependency reports whether the milestone with the given ID is
// satisfied as a dependency of dependent. Git is touched only when it is DONE.
func CheckDependency(ctx context.Context, svc application.Application, cfg *config.Config, projectDir string, dependent service.MilestoneView, id int64) (DependencyFinding, error) {
	dm, err := svc.GetMilestone(ctx, id)
	if err != nil {
		return DependencyFinding{}, err
	}
	return ClassifyDependency(ctx, dependent, dm, func(ctx context.Context) (drift.Input, error) {
		in, err := drift.NewInput(ctx, svc, cfg, projectDir, id)
		if errors.Is(err, git.ErrNotGitRepo) {
			return drift.Input{}, errors.New("checking dependencies needs a git repository")
		}
		return in, err
	})
}

// ClassifyDependency turns a dependency of dependent into a finding. input
// builds the dependency's drift input and is called only when the milestone is
// DONE. A dependency in dependent's initiative is judged against its effective
// base, any other one (a one-off has an initiative to itself) against the
// repository base. A dependency not merged is checked once more against the
// last fetched remote-tracking repository base; nothing is fetched.
func ClassifyDependency(ctx context.Context, dependent, dm service.MilestoneView, input func(context.Context) (drift.Input, error)) (DependencyFinding, error) {
	f := DependencyFinding{ID: dm.ID}
	switch {
	case dm.Status == domain.MilestoneCancelled:
		f.Satisfied, f.State = true, DependencyCancelled
	case dm.Status != domain.MilestoneDone:
		f.State = DependencyNotDone
		f.Reason = fmt.Sprintf("is %s, not DONE", dm.Status)
		f.Fix = fmt.Sprintf("%s loop --milestone %s", names.Binary, dm.ID)
	default:
		in, err := input(ctx)
		if other, ok := errors.AsType[*drift.OtherRepositoryError](err); ok {
			return classifyElsewhere(f, dm, other), nil
		}
		if err != nil {
			return f, err
		}
		own := in
		external := dependent.InitiativeID != dm.InitiativeID
		if external {
			in = in.OnRepositoryBase()
		}
		r, err := drift.Check(ctx, in)
		if err != nil {
			return f, err
		}
		if r.State != drift.StateMerged {
			base := in.OnRepositoryBase()
			stale, err := mergedOnlyRemotely(ctx, base)
			if err != nil {
				return f, err
			}
			if stale {
				f.State = DependencyBaseStale
				f.Reason = fmt.Sprintf("is merged into %s/%s, but local %s is behind", base.Remote, base.BaseBranch, base.BaseBranch)
				f.Fix = names.Binary + " sync"
				return f, nil
			}
			if external {
				onBranch, err := mergedIntoInitiativeBranch(ctx, own)
				if err != nil {
					return f, err
				}
				if onBranch {
					f.State = DependencyNotMerged
					f.Reason = fmt.Sprintf("is on branch %s and not yet in %s", own.BaseBranch, in.BaseBranch)
					f.Fix = fmt.Sprintf("%s pr create --initiative %s, then merge its pull request into %s", names.Binary, dm.InitiativeID, in.BaseBranch)
					return f, nil
				}
			}
		}
		switch r.State {
		case drift.StateMerged:
			f.Satisfied, f.State = true, DependencySatisfied
		case drift.StateUnrecorded, drift.StateBranchMissing:
			f.State = DependencyUnknown
			f.Reason = "its merge cannot be confirmed: no git record, or its branch is missing"
			f.Fix = fmt.Sprintf("%s milestone reconcile %s, or use --force", names.Binary, dm.ID)
		default:
			f.State = DependencyNotMerged
			f.Reason = fmt.Sprintf("branch %s is not merged into %s", r.Branch, in.BaseBranch)
			f.Fix = fmt.Sprintf("%s milestone merge %s", names.Binary, dm.ID)
		}
	}
	return f, nil
}

// classifyElsewhere judges a DONE dependency of another repository, which git
// here cannot check, by its merge record.
func classifyElsewhere(f DependencyFinding, dm service.MilestoneView, other *drift.OtherRepositoryError) DependencyFinding {
	if dm.MergedAt != "" {
		f.Satisfied, f.State = true, DependencySatisfied
		return f
	}
	f.State = DependencyUnknown
	if other.Current == drift.PrimaryRepository {
		f.Reason = fmt.Sprintf("is in repository %q, which this work tree cannot check", other.Repository)
		f.Fix = "once it is merged there, use --force"
		return f
	}
	f.Reason = fmt.Sprintf("is in repository %q and not recorded as merged", other.Repository)
	f.Fix = fmt.Sprintf("in a clone of %q, run %s milestone merge %s, or %[2]s sync once its pull request is merged",
		other.Repository, names.Binary, dm.ID)
	return f
}

// mergedIntoInitiativeBranch reports whether the milestone is merged into its
// initiative's branch. A branch that no longer exists holds nothing.
func mergedIntoInitiativeBranch(ctx context.Context, in drift.Input) (bool, error) {
	if in.BaseBranch == in.RepositoryBase {
		return false, nil
	}
	r, err := drift.Check(ctx, in)
	if errors.Is(err, domain.ErrInvalid) {
		return false, nil
	}
	return r.State == drift.StateMerged, err
}

// mergedOnlyRemotely reports whether the dependency is merged into the
// remote-tracking base although the local base lacks it.
func mergedOnlyRemotely(ctx context.Context, in drift.Input) (bool, error) {
	if in.Remote == "" || in.BaseBranch == "" {
		return false, nil
	}
	remoteRef := fmt.Sprintf("refs/remotes/%s/%s", in.Remote, in.BaseBranch)
	ok, err := in.Repo.RefExists(ctx, remoteRef)
	if err != nil || !ok {
		return false, err
	}
	localRef := "refs/heads/" + in.BaseBranch
	if ok, err := in.Repo.RefExists(ctx, localRef); err != nil || !ok {
		return false, err
	}
	if behind, err := in.Repo.IsAncestor(ctx, remoteRef, localRef); err != nil || behind {
		return false, err
	}
	in.BaseRef = remoteRef
	r, err := drift.Check(ctx, in)
	if err != nil {
		return false, err
	}
	return r.State == drift.StateMerged, nil
}

// DependencyRefusal is the ErrNeedsHuman error listing unsatisfied messages.
func DependencyRefusal(messages []string) error {
	return fmt.Errorf("%w: %s", errs.ErrNeedsHuman, strings.Join(messages, "\n"))
}

// UnmetDependencies returns the messages for a milestone's unsatisfied
// dependencies.
func UnmetDependencies(ctx context.Context, svc application.Application, cfg *config.Config, projectDir string, milestoneID int64) ([]string, error) {
	m, err := svc.GetMilestone(ctx, milestoneID)
	if err != nil {
		return nil, err
	}
	fs, err := DependencyCheck(ctx, svc, cfg, projectDir, milestoneID)
	if err != nil {
		return nil, err
	}
	return DependencyMessages(m.ID, fs), nil
}

// PlanDependencies binds UnmetDependencies to its arguments, for
// Planner.Dependencies.
func PlanDependencies(svc application.Application, cfg *config.Config, projectDir string) func(ctx context.Context, milestoneID int64) ([]string, error) {
	return func(ctx context.Context, milestoneID int64) ([]string, error) {
		return UnmetDependencies(ctx, svc, cfg, projectDir, milestoneID)
	}
}
