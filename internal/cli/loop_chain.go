package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/basebranch"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/loop"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

const (
	chainComplete    = "complete"
	chainStopped     = "stopped"
	chainInterrupted = "interrupted"
	chainFailed      = "error"
)

type chainOverviewFunc func(ctx context.Context, svc *service.Service, cfg *config.Config, projectDir string, initiativeID int64, force bool) ([]loop.ChainEntry, error)

// chainDocument is the JSON result of loop --initiative --merge.
type chainDocument struct {
	Initiative       string      `json:"initiative"`
	InitiativeBranch string      `json:"initiative_branch"`
	Steps            []chainTurn `json:"steps"`
	// Suggestions gathers those of every step's run.
	Suggestions []loop.Suggestion `json:"suggestions"`
	Result      string            `json:"result"`
	Reason      string            `json:"reason,omitempty"`
	Fix         string            `json:"fix,omitempty"`
}

type chainTurn struct {
	Action    string                  `json:"action"`
	Milestone string                  `json:"milestone"`
	Outcome   *loop.Outcome           `json:"outcome,omitempty"`
	Merge     *basebranch.MergeResult `json:"merge,omitempty"`
}

// loopChain runs and merges the initiative's milestones in order until it is
// complete or something stops it.
func (a *app) loopChain(ctx context.Context, id int64, opts loopOptions) error {
	doc := chainDocument{
		Initiative:  domain.FormatID(domain.KindInitiative, id),
		Steps:       []chainTurn{},
		Suggestions: []loop.Suggestion{},
		Result:      chainComplete,
	}
	err := a.runChain(ctx, id, opts, &doc)
	if err != nil && ctx.Err() != nil && !errors.Is(err, errs.ErrInterrupted) {
		err = fmt.Errorf("%w: %w", errs.ErrInterrupted, err)
	}
	if err != nil {
		switch {
		case errors.Is(err, errs.ErrInterrupted):
			doc.Result = chainInterrupted
		case errors.Is(err, errs.ErrNeedsHuman):
			doc.Result = chainStopped
		default:
			doc.Result = chainFailed
		}
		if doc.Reason == "" {
			doc.Reason = strings.TrimPrefix(err.Error(), errs.ErrNeedsHuman.Error()+": ")
		}
	}
	for _, turn := range doc.Steps {
		if turn.Outcome != nil {
			doc.Suggestions = append(doc.Suggestions, turn.Outcome.Suggestions...)
		}
	}
	var werr error
	if a.json {
		werr = writeJSON(a.rt.Out, doc)
	} else {
		werr = loop.WriteSuggestions(a.rt.Out, doc.Suggestions)
	}
	if werr != nil {
		return errors.Join(err, werr)
	}
	return err
}

// chainPrintf writes the chain's own progress, which leaves stdout to the
// document under --json.
func (a *app) chainPrintf(format string, args ...any) error {
	w := a.rt.Out
	if a.json {
		w = a.rt.Err
	}
	_, err := fmt.Fprintf(w, format, args...)
	return err
}

func (a *app) runChain(ctx context.Context, id int64, opts loopOptions, doc *chainDocument) error {
	i, err := a.application.GetInitiative(ctx, id)
	if err != nil {
		return err
	}
	doc.InitiativeBranch = i.Branch
	warnings, err := a.guardInitiativeBase(ctx, id, opts)
	if err != nil {
		return err
	}
	for _, w := range warnings {
		a.warn(w)
	}
	opts.baseChecked, opts.inChain = true, true

	overview := a.chainOverview
	if overview == nil {
		overview = loop.Overview
	}
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("%w: %w", errs.ErrInterrupted, err)
		}
		entries, err := overview(ctx, a.localService(), a.cfg, a.projectDir, id, opts.force)
		if err != nil {
			return a.explainOverview(ctx, id, err)
		}
		step := loop.NextStep(entries, true)
		switch step.Action {
		case loop.ActionComplete:
			return a.printComplete(ctx, id, a.chainPrintf)
		case loop.ActionStop:
			n := newChainNext(step)
			doc.Steps = append(doc.Steps, chainTurn{Action: n.Action, Milestone: n.Milestone})
			doc.Reason, doc.Fix = n.Reason, n.Fix
			msg := "stopped at " + n.stopMessage()
			if err := a.chainPrintf("%s\n", msg); err != nil {
				return err
			}
			return fmt.Errorf("%w: %s", errs.ErrNeedsHuman, msg)
		}
		if len(doc.Steps) >= 2*len(entries)+1 {
			return fmt.Errorf("the chain made no progress after %d steps; check the milestones with %s loop --initiative %s --merge --dry-run",
				len(doc.Steps), names.Binary, doc.Initiative)
		}
		mID, err := parseID(domain.KindMilestone, step.Entry.Milestone)
		if err != nil {
			return err
		}
		if err := a.ensureInitiativeBranch(ctx, id, doc); err != nil {
			return err
		}
		doc.Steps = append(doc.Steps, chainTurn{Action: step.Action, Milestone: step.Entry.Milestone})
		turn := &doc.Steps[len(doc.Steps)-1]
		if step.Action == loop.ActionMerge {
			err = a.chainMerge(ctx, mID, turn)
		} else {
			err = a.chainRun(ctx, mID, opts, turn)
		}
		if err != nil {
			return err
		}
	}
}

// explainOverview prefers the initiative branch's refusal over the drift error
// it causes.
func (a *app) explainOverview(ctx context.Context, id int64, err error) error {
	if !errors.Is(err, domain.ErrInvalid) {
		return err
	}
	if _, cerr := loop.CheckInitiativeBranch(ctx, a.localService(), a.cfg, a.projectDir, id); errors.Is(cerr, errs.ErrNeedsHuman) {
		return cerr
	}
	return err
}

func (a *app) ensureInitiativeBranch(ctx context.Context, id int64, doc *chainDocument) error {
	b, err := loop.EnsureInitiativeBranch(ctx, a.localService(), a.cfg, a.projectDir, id)
	if err != nil {
		return err
	}
	doc.InitiativeBranch = b.Name
	switch {
	case b.Base == "":
		return nil
	case b.Adopted:
		return a.chainPrintf("adopted %s as the initiative branch, at %s\n", b.Name, b.Base)
	}
	return a.chainPrintf("created initiative branch %s from %s\n", b.Name, b.Base)
}

func (a *app) chainRun(ctx context.Context, id int64, opts loopOptions, turn *chainTurn) error {
	if err := a.chainPrintf("running %s\n", turn.Milestone); err != nil {
		return err
	}
	out, err := a.loopMilestone(ctx, id, opts)
	if out.Milestone != "" {
		turn.Outcome = &out
	}
	if err != nil {
		return err
	}
	m, err := a.application.GetMilestone(ctx, id)
	if err != nil {
		return err
	}
	if m.Status != domain.MilestoneDone {
		return fmt.Errorf("%w: %s is %s after its run, not DONE", errs.ErrNeedsHuman, turn.Milestone, m.Status)
	}
	return nil
}

func (a *app) chainMerge(ctx context.Context, id int64, turn *chainTurn) error {
	res, err := basebranch.Merge(ctx, a.localService(), a.cfg, a.projectDir, id, basebranch.MergeOptions{})
	if err != nil {
		if perr := a.chainPrintf("stopped at %s: it could not be merged\n", turn.Milestone); perr != nil {
			return errors.Join(err, perr)
		}
		return err
	}
	turn.Merge = &res
	for _, w := range res.Warnings {
		a.warn(w)
	}
	if res.AlreadyMerged {
		return a.chainPrintf("%s is already merged into %s\n", res.Milestone, res.BaseBranch)
	}
	return a.chainPrintf("merged %s into %s: %s..%s\n", res.Milestone, res.BaseBranch, shortHash(res.From), shortHash(res.To))
}
