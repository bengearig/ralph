package remote

import (
	"context"
	"net/http"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/service"
)

// The server reads issues with its own tracker and clock, so the tracker and
// the time these methods are given are not used.

const serverRuns = "only the server's issue write-back asks"

func (c *Client) fromIssue(ctx context.Context, path string, issue issuetracker.Issue, out any) error {
	ref := issue.URL
	if ref == "" {
		ref = issue.Ref.String()
	}
	_, err := c.do(ctx, request{method: http.MethodPost, path: path, kind: trackerRoute, body: struct {
		Issue string `json:"issue"`
	}{ref}}, out)
	return err
}

// CreateInitiativeFromIssue creates an initiative from an issue, which the
// server reads again.
func (c *Client) CreateInitiativeFromIssue(ctx context.Context, issue issuetracker.Issue) (service.InitiativeView, error) {
	if err := c.loopScope.Refuse("an initiative"); err != nil {
		return service.InitiativeView{}, err
	}
	var v service.InitiativeView
	if err := c.fromIssue(ctx, "/initiatives/from-issue", issue, &v); err != nil {
		return service.InitiativeView{}, err
	}
	return v, nil
}

// CreateOneOffFromIssue creates a one-off task from an issue, which the server
// reads again.
func (c *Client) CreateOneOffFromIssue(ctx context.Context, issue issuetracker.Issue) (service.TaskView, error) {
	if err := c.loopScope.Refuse("a one-off task"); err != nil {
		return service.TaskView{}, err
	}
	var v service.TaskView
	if err := c.fromIssue(ctx, "/one-off-tasks/from-issue", issue, &v); err != nil {
		return service.TaskView{}, err
	}
	return v, nil
}

// GetSource returns an initiative's source link, if it has one.
func (c *Client) GetSource(ctx context.Context, initiativeID int64) (service.SourceView, bool, error) {
	v, err := c.GetInitiative(ctx, initiativeID)
	if err != nil || v.Source == nil {
		return service.SourceView{}, false, err
	}
	return *v.Source, true, nil
}

type sourceTargetBody struct {
	InitiativeID string `json:"initiative_id"`
	TaskID       string `json:"task_id"`
	Display      string `json:"display"`
}

func (b sourceTargetBody) target() (service.SourceTarget, error) {
	t := service.SourceTarget{Display: b.Display}
	var err error
	if t.InitiativeID, err = optionalID(domain.KindInitiative, b.InitiativeID); err != nil {
		return service.SourceTarget{}, err
	}
	if t.TaskID, err = optionalID(domain.KindTask, b.TaskID); err != nil {
		return service.SourceTarget{}, err
	}
	return t, nil
}

// ResolveSource turns "I-n" or "T-n" into the owner of a source link.
func (c *Client) ResolveSource(ctx context.Context, id string) (service.SourceTarget, error) {
	path, err := userPath("/sources/", id)
	if err != nil {
		return service.SourceTarget{}, err
	}
	b, err := getOne[sourceTargetBody](ctx, c, path)
	if err != nil {
		return service.SourceTarget{}, err
	}
	return b.target()
}

// SourceInitiatives returns the IDs of the initiatives written from an issue.
func (c *Client) SourceInitiatives(ctx context.Context, opts service.ListOptions) ([]int64, error) {
	items, err := listAll[sourceTargetBody](ctx, c, "/sources/initiatives", listQuery(opts))
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(items))
	for i, b := range items {
		t, err := b.target()
		if err != nil {
			return nil, err
		}
		ids[i] = t.InitiativeID
	}
	return ids, nil
}

// SourceOneOffs returns the one-off tasks written from an issue.
func (c *Client) SourceOneOffs(ctx context.Context) ([]service.SourceTarget, error) {
	items, err := listAll[sourceTargetBody](ctx, c, "/sources/one-off-tasks", nil)
	if err != nil {
		return nil, err
	}
	targets := make([]service.SourceTarget, len(items))
	for i, b := range items {
		if targets[i], err = b.target(); err != nil {
			return nil, err
		}
	}
	return targets, nil
}

func (c *Client) sourceAction(ctx context.Context, initiativeID int64, action string, out any) error {
	path := c.workPrefix() + itemPath(domain.KindInitiative, initiativeID) + "/source/" + action
	_, err := c.do(ctx, request{method: http.MethodPost, path: path, kind: trackerRoute}, out)
	return err
}

// CheckSource compares an initiative's source issue with what was read.
func (c *Client) CheckSource(ctx context.Context, initiativeID int64, _ issuetracker.Tracker, _ time.Time) (service.CheckResult, error) {
	var v service.CheckResult
	if err := c.sourceAction(ctx, initiativeID, "check", &v); err != nil {
		return service.CheckResult{}, err
	}
	return v, nil
}

// AcceptSource accepts the source issue as it now is.
func (c *Client) AcceptSource(ctx context.Context, initiativeID int64, _ issuetracker.Tracker, _ time.Time) (service.SourceView, error) {
	var v service.SourceView
	if err := c.sourceAction(ctx, initiativeID, "accept", &v); err != nil {
		return service.SourceView{}, err
	}
	return v, nil
}

// RefreshSourceKeepingBrief takes the source issue's text, returning what it
// replaced.
func (c *Client) RefreshSourceKeepingBrief(ctx context.Context, initiativeID int64, _ issuetracker.Tracker, _ time.Time) (service.RefreshResult, error) {
	var v service.RefreshResult
	if err := c.sourceAction(ctx, initiativeID, "refresh", &v); err != nil {
		return service.RefreshResult{}, err
	}
	return v, nil
}

// IssueFullyMerged is not served.
func (c *Client) IssueFullyMerged(context.Context, issuetracker.Ref) (bool, error) {
	return false, notServed("IssueFullyMerged", serverRuns)
}

// StatusComment is not served.
func (c *Client) StatusComment(context.Context, int64) (service.StatusComment, error) {
	return service.StatusComment{}, notServed("StatusComment", serverRuns)
}

// InitiativeOf is not served.
func (c *Client) InitiativeOf(context.Context, event.Event) (int64, bool, error) {
	return 0, false, notServed("InitiativeOf", serverRuns)
}
