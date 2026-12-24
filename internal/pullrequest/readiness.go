package pullrequest

import (
	"context"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/service"
)

const maxDirtyListed = 5

// Readiness returns one reason for each way the milestone is not ready for a
// pull request, in a fixed order, and none when it is ready. The error is for
// a failed check, never for a reason. Nothing is changed.
func Readiness(ctx context.Context, repo git.Repo, lockPath string, cfg *config.Config, m service.MilestoneView, tasks []service.TaskView, branch string) ([]string, error) {
	reasons := []string{}

	for _, check := range []func() (string, error){
		func() (string, error) { return lockReason(lockPath) },
		func() (string, error) { return dirtyReason(ctx, repo, branch) },
	} {
		reason, err := check()
		if err != nil {
			return nil, err
		}
		if reason != "" {
			reasons = append(reasons, reason)
		}
	}

	if cfg.Loop.CommitPerTask {
		var uncommitted []string
		for _, t := range tasks {
			if t.Status == string(domain.StatusDone) && t.Commit == "" {
				uncommitted = append(uncommitted, t.ID)
			}
		}
		if len(uncommitted) > 0 {
			reasons = append(reasons, fmt.Sprintf("%s DONE with no recorded commit (%s); this is a false positive if a task changed no files, and --force skips the check",
				pluralTasks(len(uncommitted)), strings.Join(uncommitted, ", ")))
		}
	}

	if m.Status != domain.MilestoneDone {
		reasons = append(reasons, fmt.Sprintf("%s is %s, not DONE", m.ID, m.Status))
	}
	return reasons, nil
}

// claimReasons has a reason for each of the milestones another clone has claimed.
func claimReasons(ctx context.Context, d Deps, milestoneIDs ...int64) ([]string, error) {
	claims, err := application.ForeignClaims(ctx, d.Service, d.Config, d.ProjectDir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, id := range milestoneIDs {
		if c, ok := claims[id]; ok {
			out = append(out, application.ClaimReason(c))
		}
	}
	return out, nil
}

// lockReason is empty when no loop holds the lock.
func lockReason(lockPath string) (string, error) {
	holder, held, err := looplock.Probe(lockPath)
	if err != nil || !held {
		return "", err
	}
	who := "a loop"
	if holder.PID != 0 {
		who = fmt.Sprintf("a loop (pid %d, milestone %s)", holder.PID, holder.Milestone)
	}
	return who + holder.In() + " is running in this project; its last commit may not have landed yet", nil
}

// dirtyReason is empty unless branch is checked out with uncommitted changes.
func dirtyReason(ctx context.Context, repo git.Repo, branch string) (string, error) {
	if branch == "" {
		return "", nil
	}
	current, err := repo.CurrentBranch(ctx)
	if err != nil || current != branch {
		return "", err
	}
	dirty, err := repo.Dirty(ctx)
	if err != nil || len(dirty) == 0 {
		return "", err
	}
	list, more := dirty, ""
	if len(list) > maxDirtyListed {
		more = fmt.Sprintf(" and %d more", len(list)-maxDirtyListed)
		list = list[:maxDirtyListed]
	}
	return fmt.Sprintf("branch %s has uncommitted changes (%s%s)", branch, strings.Join(list, ", "), more), nil
}

func pluralTasks(n int) string {
	if n == 1 {
		return "a task is"
	}
	return "tasks are"
}
