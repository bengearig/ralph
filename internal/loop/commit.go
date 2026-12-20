package loop

import (
	"context"
	"fmt"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/gitnaming"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

const cardTrailerKey = "Card"

// commitTask commits a finished task's changes and records the commit. It
// returns "" when nothing was committed, because per-task commits are off or
// the task changed no files. A failure is reported and returned, and nothing
// is recorded.
func commitTask(ctx context.Context, r branchRun, task service.TaskView) (string, error) {
	if !r.cfg.Loop.CommitPerTask {
		return "", nil
	}
	taskRef := gitnaming.LookupTask(ctx, r.svc, gitnaming.TaskRef{ID: task.ID, Title: task.Title})
	msg, err := gitnaming.CommitMessage(r.cfg.Git.CommitTemplate,
		taskRef,
		gitnaming.Ref{ID: r.plan.Initiative.ID, Slug: r.plan.Initiative.Slug, Title: r.plan.Initiative.Title},
		gitnaming.Ref{ID: r.plan.Milestone.ID, Slug: r.plan.Milestone.Slug, Title: r.plan.Milestone.Title})
	if err != nil {
		return "", fmt.Errorf("rendering the commit message for %s: %w", task.ID, err)
	}
	var trailers []string
	if r.cfg.Git.CommitTrailer {
		trailers = append(trailers, drift.TrailerKey+": "+task.ID)
	}
	if r.cfg.Git.CommitCardTrailer && taskRef.CardKey != "" {
		trailers = append(trailers, cardTrailerKey+": "+taskRef.CardKey)
	}
	hash, committed, err := r.repo.CommitAll(ctx, msg, trailers...)
	if err != nil {
		r.feed.printf("■ committing %s failed: %v\n", task.ID, err)
		return "", fmt.Errorf("committing %s: %w", task.ID, err)
	}
	if !committed {
		r.feed.printf("  no changes to commit for %s\n", task.ID)
		return "", nil
	}
	id, err := domain.ParseID(domain.KindTask, task.ID)
	if err != nil {
		return "", err
	}
	if err := r.svc.RecordTaskCommit(ctx, id, hash); err != nil {
		return "", fmt.Errorf("recording the commit of %s: %w", task.ID, err)
	}
	r.feed.printf("  committed %s %q\n", shortHash(hash), msg)
	return hash, nil
}

// stashLeftover sets aside the unfinished work of previous before a different
// task starts, and returns the stash message, or "" when nothing was stashed.
// Retrying the same task keeps its work in the tree.
func stashLeftover(ctx context.Context, r branchRun, previous, next service.TaskView) (string, error) {
	if previous.ID == next.ID {
		return "", nil
	}
	msg := fmt.Sprintf("%s: unfinished work on %s (%s)", names.Binary, previous.ID, r.plan.Milestone.ID)
	saved, err := r.repo.Stash(ctx, msg)
	if err != nil {
		return "", fmt.Errorf("setting aside unfinished work from %s: %w", previous.ID, err)
	}
	if !saved {
		return "", nil
	}
	r.feed.printf("  stashed unfinished work from %s as %q (see `git stash list`)\n", previous.ID, msg)
	return msg, nil
}
