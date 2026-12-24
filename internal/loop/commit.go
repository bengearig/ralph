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

// commitTask commits a finished task's changes and records the commit, keeping
// in u what the server does not have yet. It returns "" when nothing was
// committed, because per-task commits are off or the task changed no files. A
// failure is reported and returned.
func commitTask(ctx context.Context, r branchRun, task service.TaskView, u *unreported) (string, error) {
	if !r.cfg.Loop.CommitPerTask {
		return "", nil
	}
	if r.box != nil {
		// Kept even when interrupted, so that the next run can commit.
		err := r.snapshot(context.WithoutCancel(ctx), u)
		if err == nil {
			u.add(stepCommit, stepRecordCommit, stepRecordHead)
			err = r.box.save(u)
		}
		if err != nil {
			return "", fmt.Errorf("keeping the result of %s: %w", task.ID, err)
		}
	}
	hash, msg, committed, err := r.commit(ctx, task)
	if err != nil {
		// An interrupted commit is left for the next run to make.
		if ctx.Err() == nil {
			u.drop(stepCommit, stepRecordCommit)
			r.keep(u)
		}
		return "", err
	}
	u.drop(stepCommit)
	if !committed {
		r.feed.printf("  no changes to commit for %s\n", task.ID)
		u.drop(stepRecordCommit)
		r.keep(u)
		return "", nil
	}
	u.Commit, u.Head = hash, hash
	r.keep(u)
	id, err := domain.ParseID(domain.KindTask, task.ID)
	if err != nil {
		return "", err
	}
	if err := r.svc.RecordTaskCommit(ctx, id, hash); err != nil {
		return "", fmt.Errorf("recording the commit of %s: %w", task.ID, err)
	}
	u.drop(stepRecordCommit)
	r.keep(u)
	r.feed.printf("  committed %s %q\n", shortHash(hash), msg)
	return hash, nil
}

// commit commits the work tree as task's, returning committed=false when there
// is nothing to commit.
func (r branchRun) commit(ctx context.Context, task service.TaskView) (hash, msg string, committed bool, err error) {
	taskRef := gitnaming.LookupTask(ctx, r.svc, gitnaming.TaskRef{ID: task.ID, Title: task.Title})
	msg, err = gitnaming.CommitMessage(r.cfg.Git.CommitTemplate,
		taskRef,
		gitnaming.Ref{ID: r.plan.Initiative.ID, Slug: r.plan.Initiative.Slug, Title: r.plan.Initiative.Title},
		gitnaming.Ref{ID: r.plan.Milestone.ID, Slug: r.plan.Milestone.Slug, Title: r.plan.Milestone.Title})
	if err != nil {
		return "", "", false, fmt.Errorf("rendering the commit message for %s: %w", task.ID, err)
	}
	var trailers []string
	if r.cfg.Git.CommitTrailer {
		trailers = append(trailers, drift.TrailerKey+": "+task.ID)
	}
	if r.cfg.Git.CommitCardTrailer && taskRef.CardKey != "" {
		trailers = append(trailers, cardTrailerKey+": "+taskRef.CardKey)
	}
	hash, committed, err = r.repo.CommitAll(ctx, msg, trailers...)
	if err != nil {
		r.feed.printf("■ committing %s failed: %v\n", task.ID, err)
		return "", "", false, fmt.Errorf("committing %s: %w", task.ID, err)
	}
	return hash, msg, committed, nil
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
