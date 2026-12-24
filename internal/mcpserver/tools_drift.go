package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/remote"
	"github.com/bengearig/ralph/internal/store"
)

var errDriftUnavailable = errors.New("drift checking is unavailable in this server; run " + names.Binary + " milestone reconcile from the project instead")

const notChangedHint = " (nothing was changed; review the report from milestone_drift, then adjust branch, reopen, reason, or accept)"

type milestoneDriftIn struct {
	MilestoneID string `json:"milestone_id" jsonschema:"milestone ID, for example M-1"`
}

type milestoneReconcileIn struct {
	MilestoneID string   `json:"milestone_id" jsonschema:"milestone ID, for example M-1"`
	Branch      *string  `json:"branch,omitempty" jsonschema:"point the record at this existing local branch, e.g. after a rename"`
	Reopen      []string `json:"reopen,omitempty" jsonschema:"DONE tasks of the milestone to send back to TODO, for example T-3"`
	Reason      string   `json:"reason,omitempty" jsonschema:"why the tasks are reopened; required with reopen and recorded on each task"`
	Accept      bool     `json:"accept,omitempty" jsonschema:"record the branch tip, base and each DONE task's matched commit"`
}

type milestoneReconcileOut struct {
	Before drift.Report `json:"before" jsonschema:"the drift report before any action"`
	After  drift.Report `json:"after" jsonschema:"the drift report after the actions; equal to before when no action was given"`
}

func (t *tools) driftCheckInput(ctx context.Context, milestoneID string) (drift.Input, error) {
	if t.driftInput == nil {
		return drift.Input{}, errDriftUnavailable
	}
	id, err := domain.ParseID(domain.KindMilestone, milestoneID)
	if err != nil {
		return drift.Input{}, err
	}
	in, err := t.driftInput(ctx, id)
	return in, t.toolError(err)
}

func (t *tools) milestoneDrift(ctx context.Context, _ *mcp.CallToolRequest, in milestoneDriftIn) (*mcp.CallToolResult, drift.Report, error) {
	din, err := t.driftCheckInput(ctx, in.MilestoneID)
	if err != nil {
		return nil, drift.Report{}, err
	}
	if _, err := din.Fetch(ctx, drift.FetchApply); err != nil {
		return nil, drift.Report{}, t.toolError(err)
	}
	r, err := drift.Check(ctx, din)
	return nil, r, t.toolError(err)
}

func (t *tools) milestoneReconcile(ctx context.Context, _ *mcp.CallToolRequest, in milestoneReconcileIn) (*mcp.CallToolResult, milestoneReconcileOut, error) {
	din, err := t.driftCheckInput(ctx, in.MilestoneID)
	if err != nil {
		return nil, milestoneReconcileOut{}, err
	}
	var a drift.Actions
	if in.Branch != nil {
		if a.Branch = strings.TrimSpace(*in.Branch); a.Branch == "" {
			return nil, milestoneReconcileOut{}, fmt.Errorf("%w: branch must not be empty; omit it to keep the recorded branch", domain.ErrInvalid)
		}
	}
	for _, s := range in.Reopen {
		id, err := domain.ParseID(domain.KindTask, s)
		if err != nil {
			return nil, milestoneReconcileOut{}, fmt.Errorf("reopen: %w", err)
		}
		if !slices.Contains(a.Reopen, id) {
			a.Reopen = append(a.Reopen, id)
		}
	}
	a.Reason, a.Accept = in.Reason, in.Accept
	mode := drift.FetchApply
	if !a.Empty() {
		mode = drift.FetchResolve
	}
	// A refused branch is what the actions are there to resolve.
	if _, err := din.Fetch(ctx, mode); err != nil {
		if _, refused := errors.AsType[*drift.BranchError](err); !refused || a.Empty() {
			return nil, milestoneReconcileOut{}, t.toolError(err)
		}
	}
	before, after, err := drift.Apply(ctx, din, a)
	if err != nil {
		// toolError's conflict hint is about slugs.
		if !errors.Is(err, store.ErrConflict) {
			err = t.toolError(err)
		}
		// Apply reports a failed re-check after the writes with this prefix.
		if strings.HasPrefix(err.Error(), "reconcile applied, but") {
			return nil, milestoneReconcileOut{}, err
		}
		// A write whose answer was lost may have been made.
		if errors.Is(err, remote.ErrUnreachable) {
			return nil, milestoneReconcileOut{}, err
		}
		return nil, milestoneReconcileOut{}, fmt.Errorf("%w%s", err, notChangedHint)
	}
	return nil, milestoneReconcileOut{Before: before, After: after}, nil
}

func (t *tools) registerDrift(ts toolset) {
	addTool(ts, capCheckout, &mcp.Tool{Name: "milestone_drift", Annotations: readOnly("Check milestone drift"),
		Description: "Check a milestone for drift: the branch no longer matching the recorded branch, base, head and task commits, " +
			"typically after a rebase, squash, amend, reset or rename. The report's state is one of branch_missing, unrecorded, merged, " +
			"unchanged, ahead, behind or diverged, and each DONE task is found by a matcher: present, trailer, patch_id, subject or missing. " +
			"This changes no record. In a clone of a hosted project it first fetches the recorded branch, creating or fast-forwarding the local one. A report that is not unchanged is a result, not an error; to resolve it, ask the user and use milestone_reconcile " +
			"or the /" + names.CommandNamespace + ":reconcile command."}, t.milestoneDrift)
	addTool(ts, capCheckout, &mcp.Tool{Name: "milestone_reconcile", Annotations: destructive("Reconcile milestone drift"),
		Description: "Resolve a milestone's drift and return the drift report before and after. The actions apply in the order branch (point the record at an " +
			"existing local branch, e.g. after a rename), reopen (send DONE tasks back to TODO; needs a reason), accept (record the branch tip, base and each " +
			"DONE task's matched commit). They are validated first and applied in one transaction, so a failure changes nothing. Accepting never reopens a task " +
			"by itself. With no action it only reports. Get the user's approval before calling it; explain the report from milestone_drift first " +
			"(the /" + names.CommandNamespace + ":reconcile command walks through it)."}, t.milestoneReconcile)
}
