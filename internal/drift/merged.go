package drift

import (
	"context"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/service"
)

// tasksInBase finds each DONE task's work among the commits of lower..baseRef
// by Ralph-Task trailer, then by the patch-id of its recorded commit, then by a
// trailer a squash message lists above its trailer block. Subjects never
// count. The findings follow tasks' order, and all is true only when
// there are tasks and none is missing.
func tasksInBase(ctx context.Context, repo git.Repo, lower, baseRef string, tasks []service.TaskView) ([]TaskFinding, bool, error) {
	return findInBase(ctx, repo, repo.PatchID, lower, baseRef, tasks)
}

func findInBase(ctx context.Context, repo git.Repo, patchIDFn func(context.Context, string) (string, error),
	lower, baseRef string, tasks []service.TaskView) ([]TaskFinding, bool, error) {
	candidates, err := repo.Log(ctx, lower+".."+baseRef, TrailerKey)
	if err != nil {
		return nil, false, err
	}
	patchID := cachedPatchID(ctx, patchIDFn)
	found := make([]TaskFinding, 0, len(tasks))
	all := len(tasks) > 0
	for _, t := range tasks {
		f := TaskFinding{ID: t.ID, Title: t.Title, RecordedCommit: t.Commit, Match: MatchMissing}
		if len(candidates) > 0 {
			if err := findInRange(ctx, repo, patchID, t, candidates, &f); err != nil {
				return nil, false, fmt.Errorf("matching %s: %w", t.ID, err)
			}
		}
		if f.Match == MatchMissing {
			all = false
		}
		found = append(found, f)
	}
	if all || len(tasks) == 0 || len(candidates) == 0 {
		return found, all, nil
	}
	return findListed(ctx, repo, lower+".."+baseRef, tasks, found)
}

// findListed fills in the missing findings from listedTrailers.
func findListed(ctx context.Context, repo git.Repo, rangeSpec string, tasks []service.TaskView, found []TaskFinding) ([]TaskFinding, bool, error) {
	messages, err := repo.Messages(ctx, rangeSpec)
	if err != nil {
		return nil, false, err
	}
	listed := make([]git.LogCommit, len(messages))
	for i, m := range messages {
		listed[i] = git.LogCommit{Hash: m.Hash, Trailers: map[string][]string{TrailerKey: listedTrailers(m.Text)}}
	}
	all := true
	for i, t := range tasks {
		if found[i].Match != MatchMissing {
			continue
		}
		hash, err := trailerCommit(t.ID, t.OriginIDs, listed)
		if err != nil {
			return nil, false, fmt.Errorf("matching %s: %w", t.ID, err)
		}
		if hash == "" {
			all = false
			continue
		}
		found[i].Match, found[i].Commit = MatchTrailer, hash
	}
	return found, all, nil
}

// listedTrailers returns the Ralph-Task values of every paragraph below the
// subject that holds only trailer lines. A squash message that lists the
// messages of its commits leaves their trailers outside git's trailer block.
func listedTrailers(message string) []string {
	paragraphs := strings.Split(strings.ReplaceAll(message, "\r\n", "\n"), "\n\n")
	var values []string
	for _, p := range paragraphs[1:] {
		var named []string
		trailersOnly := true
		for _, line := range strings.Split(strings.Trim(p, "\n"), "\n") {
			key, value, ok := strings.Cut(line, ":")
			if !ok || key == "" || strings.ContainsAny(key, " \t") {
				trailersOnly = false
				break
			}
			if strings.EqualFold(key, TrailerKey) {
				named = append(named, strings.TrimSpace(value))
			}
		}
		if trailersOnly {
			values = append(values, named...)
		}
	}
	return values
}

func findInRange(ctx context.Context, repo git.Repo, patchID func(string) (string, error),
	t service.TaskView, candidates []git.LogCommit, f *TaskFinding) error {
	hash, err := trailerCommit(t.ID, t.OriginIDs, candidates)
	if err != nil {
		return err
	}
	if hash != "" {
		f.Match, f.Commit = MatchTrailer, hash
		return nil
	}
	if t.Commit == "" {
		return nil
	}
	ok, err := repo.CommitExists(ctx, t.Commit)
	if err != nil || !ok {
		return err
	}
	want, err := patchID(t.Commit)
	if err != nil || want == "" {
		return err
	}
	for _, c := range candidates {
		got, err := patchID(c.Hash)
		if err != nil {
			return err
		}
		if got == want {
			f.Match, f.Commit = MatchPatchID, c.Hash
			return nil
		}
	}
	return nil
}
