package cli

import (
	"context"
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

func (b *builder) loopReleaseCommand() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "release <M-n|T-n>",
		Short: "Release the claim on a milestone or one-off task",
		Long: fmt.Sprintf(`Ends the claim on a milestone (M-n) or one-off task (T-n) of a connected clone's
project, whoever holds it, after naming the holder. It asks for confirmation
unless --yes is passed. A task that belongs to a milestone is refused with the
milestone to use instead.

Release a claim only when no run of it is left: a claim keeps a second run off
the work, and a clone that lost its claim is not stopped. A rerun of
%[1]s loop in the checkout that made a claim takes it back without this.

A local project has no claims: its loop holds a lock only while it runs.`, names.Binary),
		Example: fmt.Sprintf("  %s loop release M-1", names.Binary),
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				w, wa, err := a.workArg(ctx, args[0])
				if err != nil {
					return err
				}
				return wa.releaseClaim(ctx, w, yes)
			})
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "release without asking for confirmation")
	return cmd
}

// releaseResult is what loop release did; Released is nil when there was no
// claim.
type releaseResult struct {
	Work     string             `json:"work"`
	Released *service.ClaimView `json:"released"`
}

func (a *app) releaseClaim(ctx context.Context, w service.Work, yes bool) error {
	res := releaseResult{Work: w.DisplayID}
	if !connected(a.cfg) {
		return a.printRelease(res, "there is no claim to release: only a connected clone claims work, and a local loop holds its lock only while it runs")
	}
	claims, err := a.application.ListClaims(ctx)
	if err != nil {
		return err
	}
	mID := domain.FormatID(domain.KindMilestone, w.MilestoneID)
	i := slices.IndexFunc(claims, func(c service.ClaimView) bool { return c.MilestoneID == mID })
	none := fmt.Sprintf("there is no claim to release: %s is not claimed", w.DisplayID)
	if i < 0 {
		return a.printRelease(res, none)
	}
	if err := confirm(a.rt, claims[i].Describe()+"; release the claim?", yes); err != nil {
		return err
	}
	if res.Released, err = a.application.ForceReleaseClaim(ctx, w.MilestoneID); err != nil {
		return err
	}
	if res.Released == nil {
		return a.printRelease(res, none)
	}
	return a.printRelease(res, "released: "+res.Released.Describe())
}

func (a *app) printRelease(res releaseResult, message string) error {
	if a.json {
		return writeJSON(a.rt.Out, res)
	}
	_, err := fmt.Fprintln(a.rt.Out, message)
	return err
}
