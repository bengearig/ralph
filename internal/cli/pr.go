package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/pr"
	_ "github.com/bengearig/ralph/internal/pr/bitbucketcloud" // registers the bitbucket_cloud provider
	_ "github.com/bengearig/ralph/internal/pr/github"         // registers the github provider
	"github.com/bengearig/ralph/internal/pullrequest"
	"github.com/bengearig/ralph/internal/service"
)

// newPRProvider builds the configured pull request provider; tests replace it.
var newPRProvider = pr.Open

func (b *builder) prCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "pr",
		Short: "Open pull requests for milestones, initiatives and one-off tasks",
	}
	cmd.AddCommand(b.prCreateCommand(), b.prUnlinkCommand())
	return cmd
}

func (b *builder) prCreateCommand() *cobra.Command {
	var milestone, task, initiative string
	var dryRun, force bool
	cmd := &cobra.Command{
		Use:   "create (--milestone M-n | --task T-n | --initiative I-n)",
		Short: "Open the pull request for a milestone's, one-off task's or initiative's branch",
		Long: fmt.Sprintf(`Pushes the milestone's branch to git.remote (never forced), opens the pull
request for it, and records it on the milestone.

If the milestone already records a pull request, pr create prints "exists" and
the link and does nothing else; use %[1]s pr unlink to open another. Otherwise
it pushes the branch (a failed push exits with code 3 and opens nothing), then
asks the provider for an open pull request from the branch into the base
branch: if there is one it is recorded and printed as "adopted", and if not a
new one is created, recorded, and printed as "opened". Rerunning after a
failure is safe.

--dry-run pushes nothing, calls no provider API, and shows the request that
would be sent, plus the recorded pull request when there is one.

A connected clone opens pull requests only for milestones and one-off tasks of
its own repository (remote.repository), from that repository's base branch and
on its remote URL, and refuses others, naming the repository they need.

Before judging the branch, a connected clone fetches it from git.remote,
creating the local branch or fast-forwarding it. It refuses (exit code 3) when
the fetch fails, when the two have diverged, when the recorded head is found
neither here nor on the remote, or when the branch is checked out with
uncommitted changes; --force does not skip this, and --dry-run moves no local
branch and reports it as a warning.

The milestone's branch must match its recorded git state: otherwise pr create
refuses (exit code 3) and points at %[1]s milestone reconcile. --dry-run
reports the drift instead of refusing.

It refuses (exit code 3) a milestone whose initiative has a branch: such
milestones are reviewed through the initiative's pull request. --force does not
skip this.

It also refuses (exit code 3) while a milestone this one depends on is not
merged, and while the local base branch is behind or diverged from its remote
(git.stale_base sync fast-forwards a behind branch instead); --force skips
both checks, and --dry-run reports them as warnings.

It also refuses (exit code 3) while the milestone is not ready: a loop is
running in the project, the milestone's branch is checked out with uncommitted
changes, a DONE task has no recorded commit (when loop.commit_per_task is on),
the milestone is not DONE, or, in a connected clone, another clone has claimed
it. Every reason is listed. Wait for the loop to finish and rerun, or pass
--force; --dry-run reports the reasons as warnings.
A milestone that already records a pull request is not checked.

With --task T-n the pull request is for a one-off task (one created without a
milestone, for example with %[1]s task quick) and is titled and described by
the task. A task that belongs to a milestone is refused with the milestone to
use instead. The dependency check does not apply to a one-off.

With --initiative I-n the pull request is from the initiative's branch (see
%[1]s loop --initiative --merge) into the base branch. It contains the DONE
milestones merged into that branch and not yet into the base branch, and is
recorded on each of them; no record is kept on the initiative. It is titled by
the initiative and has a section per milestone, shortened when it would be too
long. The branch is pushed without force, never fetched. Initiative branches are
kept in the primary repository only, so a clone of another one refuses (exit
code 3).

It refuses (exit code 3), listing every reason, unless the initiative has a
branch, it contains at least one milestone, every milestone that is not
cancelled is merged into one of the two branches, no loop is running, no other
clone has claimed one of its milestones, the initiative branch is not checked
out with uncommitted changes, the contained milestones' dependencies on other
initiatives are merged, and the base branch is not stale. --force skips all of
these except the need for a branch and a contained milestone, and opens a draft
when a milestone is unfinished.

Rerun it after more milestones are merged: it pushes the branch and records the
pull request on them, and prints "updated", or "exists" when there was nothing
new.`, names.Binary),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				opts := pullrequest.Options{DryRun: dryRun, Force: force}
				if cmd.Flags().Changed("initiative") {
					id, err := parseID(domain.KindInitiative, initiative)
					if err != nil {
						return fmt.Errorf("--initiative: %w", err)
					}
					return a.prCreateInitiative(ctx, id, opts)
				}
				w, wa, err := a.prWork(ctx, milestone, task)
				if err != nil {
					return err
				}
				return wa.prCreate(ctx, w, opts)
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&milestone, "milestone", "", "milestone ID, e.g. M-1")
	f.StringVar(&task, "task", "", "one-off task ID, e.g. T-12")
	f.StringVar(&initiative, "initiative", "", "initiative ID with a branch, e.g. I-1")
	f.BoolVar(&force, "force", false, "skip the unmerged-dependency check, the stale-base check, and the readiness check")
	f.BoolVar(&dryRun, "dry-run", false, "show what would happen without pushing or calling the provider")
	cmd.MarkFlagsOneRequired("milestone", "task", "initiative")
	cmd.MarkFlagsMutuallyExclusive("milestone", "task", "initiative")
	return cmd
}

func (b *builder) prUnlinkCommand() *cobra.Command {
	var milestone, task, initiative string
	cmd := &cobra.Command{
		Use:   "unlink (--milestone M-n | --task T-n | --initiative I-n)",
		Short: "Forget a recorded pull request",
		Long: `Clears the pull request recorded for a milestone or one-off task, so pr create can open a new
one, for example after the old one was declined or closed. It changes nothing
on the hosting service and needs no provider, token, or network.

With --initiative I-n it clears the record from each of the initiative's
milestones that is not recorded as merged.

A connected clone clears records only of its own repository's work: it refuses
another's milestone or one-off task, and --initiative leaves them alone.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				if cmd.Flags().Changed("initiative") {
					id, err := parseID(domain.KindInitiative, initiative)
					if err != nil {
						return fmt.Errorf("--initiative: %w", err)
					}
					return a.prUnlinkInitiative(ctx, id)
				}
				w, wa, err := a.prWork(ctx, milestone, task)
				if err != nil {
					return err
				}
				return wa.prUnlink(ctx, w)
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&milestone, "milestone", "", "milestone ID, e.g. M-1")
	f.StringVar(&task, "task", "", "one-off task ID, e.g. T-12")
	f.StringVar(&initiative, "initiative", "", "initiative ID, e.g. I-1")
	cmd.MarkFlagsOneRequired("milestone", "task", "initiative")
	cmd.MarkFlagsMutuallyExclusive("milestone", "task", "initiative")
	return cmd
}

func (a *app) prCreate(ctx context.Context, w service.Work, opts pullrequest.Options) error {
	res, err := pullrequest.Open(ctx, pullrequest.Deps{
		Service: a.application, Config: a.cfg, ProjectDir: a.projectDir, Provider: newPRProvider,
	}, w.MilestoneID, opts)
	if err != nil {
		return err
	}
	if opts.DryRun {
		return a.writePRDryRun(res)
	}
	if a.json {
		return writeJSON(a.rt.Out, struct {
			Outcome     string                   `json:"outcome"`
			Pushed      bool                     `json:"pushed"`
			Remote      string                   `json:"remote"`
			PullRequest *service.PullRequestView `json:"pull_request"`
		}{res.Outcome, res.Pushed, res.Remote, res.PullRequest})
	}
	_, err = fmt.Fprintf(a.rt.Out, "%s %s\n", res.Outcome, pullRequestLine(*res.PullRequest))
	return err
}

func (a *app) prCreateInitiative(ctx context.Context, id int64, opts pullrequest.Options) error {
	res, err := pullrequest.OpenInitiative(ctx, pullrequest.Deps{
		Service: a.application, Config: a.cfg, ProjectDir: a.projectDir, Provider: newPRProvider,
	}, id, opts)
	if err != nil {
		return err
	}
	if opts.DryRun {
		return a.writeInitiativePRDryRun(res)
	}
	if a.json {
		return writeJSON(a.rt.Out, struct {
			Outcome     string                   `json:"outcome"`
			Pushed      bool                     `json:"pushed"`
			Remote      string                   `json:"remote"`
			PullRequest *service.PullRequestView `json:"pull_request"`
			Initiative  string                   `json:"initiative"`
			Milestones  []string                 `json:"milestones"`
			NotIncluded []string                 `json:"not_included"`
			Recorded    []string                 `json:"recorded"`
		}{res.Outcome, res.Pushed, res.Remote, res.PullRequest, res.Initiative, res.Milestones, res.NotIncluded, res.Recorded})
	}
	_, err = fmt.Fprintf(a.rt.Out, "%s %s\n", res.Outcome, pullRequestLine(*res.PullRequest))
	return err
}

func (a *app) writeInitiativePRDryRun(res pullrequest.InitiativeResult) error {
	if a.json {
		return writeJSON(a.rt.Out, res)
	}
	if res.ValidationError != "" {
		a.warn("provider is not ready:\n" + res.ValidationError)
	}
	for _, ws := range [][]string{res.BaseWarnings, res.DependencyWarnings, res.ReadinessWarnings} {
		for _, w := range ws {
			a.warn(w)
		}
	}
	list := func(ids []string) string {
		if len(ids) == 0 {
			return "none"
		}
		return strings.Join(ids, ", ")
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "provider:     %s\ntitle:        %s\nbranches:     %s → %s\nmilestones:   %s\nnot included: %s\ndraft:        %t\npush:         %s %s (not pushed in a dry run)\n",
		res.Provider, res.Request.Title, res.Request.SourceBranch, res.Request.DestinationBranch,
		list(res.Milestones), list(res.NotIncluded), res.Request.Draft, res.Remote, res.Branch)
	if res.PullRequest != nil {
		fmt.Fprintf(&sb, "pull request: %s (already recorded; none would be opened)\n", pullRequestLine(*res.PullRequest))
	}
	fmt.Fprintf(&sb, "\n%s", res.Request.Body)
	_, err := fmt.Fprint(a.rt.Out, sb.String())
	return err
}

func (a *app) prUnlinkInitiative(ctx context.Context, id int64) error {
	unlinked, err := pullrequest.UnlinkInitiative(ctx, a.application, a.cfg, id)
	if err != nil {
		return err
	}
	ref := domain.FormatID(domain.KindInitiative, id)
	if a.json {
		return writeJSON(a.rt.Out, struct {
			Initiative string                 `json:"initiative"`
			Unlinked   []pullrequest.Unlinked `json:"unlinked"`
		}{ref, unlinked})
	}
	if len(unlinked) == 0 {
		_, err = fmt.Fprintln(a.rt.Out, "nothing to unlink")
		return err
	}
	var order []string
	from := map[string][]string{}
	for _, u := range unlinked {
		line := pullRequestLine(u.PullRequest)
		if from[line] == nil {
			order = append(order, line)
		}
		from[line] = append(from[line], u.Milestone)
	}
	for _, line := range order {
		if _, err := fmt.Fprintf(a.rt.Out, "unlinked %s from %s\n", line, strings.Join(from[line], ", ")); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) writePRDryRun(res pullrequest.Result) error {
	if a.json {
		return writeJSON(a.rt.Out, res)
	}
	if res.ValidationError != "" {
		a.warn("provider is not ready:\n" + res.ValidationError)
	}
	for _, ws := range [][]string{res.InitiativeWarnings, res.BaseWarnings, res.BranchWarnings, res.DependencyWarnings, res.ReadinessWarnings} {
		for _, w := range ws {
			a.warn(w)
		}
	}
	driftLine := "not checked"
	if res.DriftError != "" {
		a.warn("drift check failed: " + res.DriftError)
	} else if res.Drift != nil {
		driftLine = fmt.Sprintf("%s (%s)", res.Drift.State, res.Drift.Summary())
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "provider: %s\ntitle:    %s\nbranches: %s → %s\ndrift:    %s\ndraft:    %t\npush:     %s %s (not pushed in a dry run)\n",
		res.Provider, res.Request.Title, res.Request.SourceBranch, res.Request.DestinationBranch, driftLine, res.Request.Draft, res.Remote, res.Branch)
	if res.PullRequest != nil {
		fmt.Fprintf(&sb, "pull request: %s (already recorded; nothing would be pushed or opened)\n", pullRequestLine(*res.PullRequest))
	}
	if res.Drift != nil && !res.Drift.Clean() {
		sb.WriteString("\n")
		writeDriftReport(&sb, *res.Drift, res.Remote)
	}
	fmt.Fprintf(&sb, "\n%s", res.Request.Body)
	_, err := fmt.Fprint(a.rt.Out, sb.String())
	return err
}

func (a *app) prUnlink(ctx context.Context, w service.Work) error {
	removed, err := pullrequest.Unlink(ctx, a.application, a.cfg, w.MilestoneID)
	if err != nil {
		return err
	}
	var view *service.PullRequestView
	if !removed.IsZero() {
		view = withPullRequestURL(&service.PullRequestView{
			Provider: removed.Provider, Namespace: removed.Namespace, Repository: removed.Repository, Number: removed.Number,
		})
	}
	if a.json {
		return writeJSON(a.rt.Out, struct {
			Milestone string                   `json:"milestone"`
			Unlinked  *service.PullRequestView `json:"unlinked"`
		}{w.DisplayID, view})
	}
	if view == nil {
		_, err = fmt.Fprintln(a.rt.Out, "nothing to unlink")
		return err
	}
	_, err = fmt.Fprintf(a.rt.Out, "unlinked %s\n", pullRequestLine(*view))
	return err
}

// withPullRequestURL fills in v's URL from its provider when it has none.
func withPullRequestURL(v *service.PullRequestView) *service.PullRequestView {
	if v != nil && v.URL == "" {
		if u, ok := pr.Link(v.Provider, v.Namespace, v.Repository, v.Number); ok {
			v.URL = u
		}
	}
	return v
}

// pullRequestLine names a pull request by its URL, or by provider and number
// when the provider has no link builder.
func pullRequestLine(v service.PullRequestView) string {
	if v.URL != "" {
		return v.URL
	}
	return fmt.Sprintf("%s %s/%s#%d", v.Provider, v.Namespace, v.Repository, v.Number)
}

// prWork is work with each flag's ID kind checked first.
func (a *app) prWork(ctx context.Context, milestone, task string) (service.Work, *app, error) {
	if milestone != "" {
		if _, err := parseID(domain.KindMilestone, milestone); err != nil {
			return service.Work{}, nil, fmt.Errorf("--milestone: %w", err)
		}
	}
	if task != "" {
		if _, err := parseID(domain.KindTask, task); err != nil {
			return service.Work{}, nil, fmt.Errorf("--task: %w", err)
		}
	}
	return a.work(ctx, milestone, task)
}
