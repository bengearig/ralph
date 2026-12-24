package remote

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// workMilestone is the path of the routes that see any work's milestone.
func workMilestone(id int64, rest string) string {
	return "/work" + itemPath(domain.KindMilestone, id) + rest
}

// MilestoneRepository returns the repository a milestone is worked in.
func (c *Client) MilestoneRepository(ctx context.Context, milestoneID int64) (service.RepositoryView, error) {
	return getOne[service.RepositoryView](ctx, c, workMilestone(milestoneID, "/repository"))
}

type initiativeGitBody struct {
	Branch     string `json:"branch"`
	BaseCommit string `json:"base_commit"`
}

func (c *Client) initiativeGit(ctx context.Context, path string) (domain.InitiativeGit, error) {
	b, err := getOne[initiativeGitBody](ctx, c, path)
	return domain.InitiativeGit(b), err
}

// InitiativeGit returns an initiative's recorded branch and base commit.
func (c *Client) InitiativeGit(ctx context.Context, initiativeID int64) (domain.InitiativeGit, error) {
	return c.initiativeGit(ctx, itemPath(domain.KindInitiative, initiativeID)+"/git")
}

// MilestoneInitiativeGit is InitiativeGit for the initiative of a milestone.
func (c *Client) MilestoneInitiativeGit(ctx context.Context, milestoneID int64) (domain.InitiativeGit, error) {
	return c.initiativeGit(ctx, workMilestone(milestoneID, "/initiative-git"))
}

type milestoneGitBody struct {
	Branch     string `json:"branch"`
	BaseCommit string `json:"base_commit"`
	HeadCommit string `json:"head_commit"`
}

// RecordMilestoneGit replaces a milestone's recorded git state.
func (c *Client) RecordMilestoneGit(ctx context.Context, milestoneID int64, g domain.MilestoneGit) error {
	return c.send(ctx, http.MethodPut, workMilestone(milestoneID, "/git"), milestoneGitBody(g), nil)
}

// RecordMilestoneHead replaces the recorded head of a milestone's branch.
func (c *Client) RecordMilestoneHead(ctx context.Context, milestoneID int64, head string) error {
	return c.send(ctx, http.MethodPut, workMilestone(milestoneID, "/head"), struct {
		HeadCommit string `json:"head_commit"`
	}{head}, nil)
}

// RecordInitiativeGit replaces an initiative's recorded branch and base commit;
// an empty record clears them.
func (c *Client) RecordInitiativeGit(ctx context.Context, initiativeID int64, g domain.InitiativeGit) error {
	if strings.TrimSpace(g.Branch) == "" && g.BaseCommit == "" {
		return c.ClearInitiativeGit(ctx, initiativeID)
	}
	return c.send(ctx, http.MethodPut, itemPath(domain.KindInitiative, initiativeID)+"/git", initiativeGitBody(g), nil)
}

// ClearInitiativeGit removes an initiative's recorded branch and base commit.
func (c *Client) ClearInitiativeGit(ctx context.Context, initiativeID int64) error {
	return c.send(ctx, http.MethodDelete, itemPath(domain.KindInitiative, initiativeID)+"/git", nil, nil)
}

// RecordTaskCommit records the commit made for a task; an empty hash clears it.
func (c *Client) RecordTaskCommit(ctx context.Context, taskID int64, hash string) error {
	return c.send(ctx, http.MethodPut, itemPath(domain.KindTask, taskID)+"/commit", struct {
		Commit string `json:"commit"`
	}{hash}, nil)
}

// ReopenTask sends a DONE task back to TODO.
func (c *Client) ReopenTask(ctx context.Context, id int64, reason string) (service.TaskView, error) {
	return post[service.TaskView](ctx, c, itemPath(domain.KindTask, id)+"/reopen", struct {
		Reason string `json:"reason"`
	}{reason})
}

type driftCommitBody struct {
	TaskID int64  `json:"task_id"`
	Commit string `json:"commit"`
	Note   string `json:"note,omitempty"`
}

// ApplyDriftResolution records how a milestone's drift was resolved.
func (c *Client) ApplyDriftResolution(ctx context.Context, milestoneID int64, r service.DriftResolution) error {
	var record *milestoneGitBody
	if r.Record != nil {
		b := milestoneGitBody(*r.Record)
		record = &b
	}
	commits := make([]driftCommitBody, len(r.Commits))
	for i, d := range r.Commits {
		commits[i] = driftCommitBody(d)
	}
	return c.send(ctx, http.MethodPost, workMilestone(milestoneID, "/drift-resolution"), struct {
		Expected milestoneGitBody  `json:"expected"`
		Record   *milestoneGitBody `json:"record,omitempty"`
		Reopen   []int64           `json:"reopen,omitempty"`
		Reason   string            `json:"reason,omitempty"`
		Commits  []driftCommitBody `json:"commits,omitempty"`
	}{milestoneGitBody(r.Expected), record, r.Reopen, r.Reason, commits}, nil)
}

// RecordMilestonePullRequest records a milestone's pull request.
func (c *Client) RecordMilestonePullRequest(ctx context.Context, milestoneID int64, rec domain.PullRequestRecord) error {
	return c.send(ctx, http.MethodPut, workMilestone(milestoneID, "/pull-request"), struct {
		Provider   string `json:"provider"`
		Namespace  string `json:"namespace"`
		Repository string `json:"repository"`
		Number     int    `json:"number"`
	}{rec.Provider, rec.Namespace, rec.Repository, rec.Number}, nil)
}

// ClearMilestonePullRequest removes a milestone's recorded pull request and
// returns it, the zero record when there was none.
func (c *Client) ClearMilestonePullRequest(ctx context.Context, milestoneID int64) (domain.PullRequestRecord, error) {
	var out struct {
		Removed *service.PullRequestView `json:"removed"`
	}
	if err := c.send(ctx, http.MethodDelete, workMilestone(milestoneID, "/pull-request"), nil, &out); err != nil || out.Removed == nil {
		return domain.PullRequestRecord{}, err
	}
	return domain.PullRequestRecord{
		Provider: out.Removed.Provider, Namespace: out.Removed.Namespace,
		Repository: out.Removed.Repository, Number: out.Removed.Number,
	}, nil
}

// RecordMilestoneMerged records when a milestone was merged and reports whether
// this call recorded it.
func (c *Client) RecordMilestoneMerged(ctx context.Context, milestoneID int64, at time.Time) (bool, error) {
	var out struct {
		Recorded bool `json:"recorded"`
	}
	err := c.send(ctx, http.MethodPut, workMilestone(milestoneID, "/merged"), struct {
		MergedAt string `json:"merged_at"`
	}{at.UTC().Format(time.RFC3339Nano)}, &out)
	return out.Recorded && err == nil, err
}

// PullRequestLink returns what a milestone's card links to its pull request
// with, if it has one.
func (c *Client) PullRequestLink(ctx context.Context, milestoneID int64) (taskmanager.PullRequestLink, bool, error) {
	var out struct {
		Link *struct {
			ID    string `json:"id"`
			Title string `json:"title"`
			URL   string `json:"url"`
		} `json:"link"`
	}
	if err := c.get(ctx, itemPath(domain.KindMilestone, milestoneID)+"/pull-request-link", nil, &out); err != nil || out.Link == nil {
		return taskmanager.PullRequestLink{}, false, err
	}
	return taskmanager.PullRequestLink(*out.Link), true, nil
}
