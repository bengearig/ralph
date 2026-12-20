package cli

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/cards"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/service"
)

func (b *builder) cardsCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cards",
		Short: "Work with the cards that mirror the plan in the task manager",
	}
	cmd.AddCommand(b.cardsIDCommand(), b.cardsSyncCommand(), b.cardsReconcileCommand())
	return cmd
}

func (b *builder) cardsIDCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "id",
		Short: "Show the store identifier that stamps this clone's cards",
		Long: "Show the store identifier that tells this clone's cards apart from other clones' in a shared tracker\n" +
			"project, and where it comes from. It never creates one.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				id, source, err := a.svc.StoreID(ctx, false)
				if err != nil {
					return err
				}
				if a.json {
					return writeJSON(a.rt.Out, struct {
						StoreID string `json:"store_id"`
						Source  string `json:"source"`
					}{id, source})
				}
				var line string
				switch source {
				case service.StoreIDSourceConfig:
					line = id + " (configured)"
				case service.StoreIDSourceStore:
					line = id + " (generated, kept in the store)"
				default:
					line = "none yet; one is generated when the first card is created"
				}
				_, err = fmt.Fprintln(a.rt.Out, line)
				return err
			})
		},
	}
}

func (b *builder) cardsSyncCommand() *cobra.Command {
	var initiative string
	var includeArchived, verbose bool
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Create and update the cards of existing work",
		Long: "Create the cards that existing work is missing, retry failed ones and update stale ones, whatever the\n" +
			"processor is doing. It exits with code 3 after printing the report when any item failed.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				return a.cardsSync(ctx, initiative, includeArchived, verbose)
			})
		},
	}
	cmd.Flags().StringVar(&initiative, "initiative", "", "sync only this initiative, such as I-1")
	cmd.Flags().BoolVar(&includeArchived, "include-archived", false, "include archived initiatives and documents")
	cmd.Flags().BoolVar(&verbose, "verbose", false, "list the work already in sync and show progress on standard error")
	return cmd
}

func (b *builder) cardsReconcileCommand() *cobra.Command {
	var createdAfter string
	var apply bool
	cmd := &cobra.Command{
		Use:   "reconcile",
		Short: "Find open cards that nothing in ralph owns and cancel them on request",
		Long: "Search the tracker for open cards that carry every configured label and classify each one. A card is an\n" +
			"orphan when no ralph work owns it. Without --apply nothing changes. --apply moves each orphan to the\n" +
			"cancelled status and needs --created-after and task_manager.jira.canceled_status; it never deletes a card\n" +
			"and exits with code 3 after printing the report when any card failed.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				return a.cardsReconcile(ctx, createdAfter, apply)
			})
		},
	}
	cmd.Flags().StringVar(&createdAfter, "created-after", "", "only cards created on or after this date, as "+reconcileDateLayout)
	cmd.Flags().BoolVar(&apply, "apply", false, "cancel the orphans instead of only listing them")
	return cmd
}

const reconcileDateLayout = "YYYY-MM-DD"

func (a *app) cardsReconcile(ctx context.Context, createdAfter string, apply bool) error {
	opts := cards.ReconcileOptions{Apply: apply}
	if createdAfter != "" {
		t, err := time.Parse(time.DateOnly, createdAfter)
		if err != nil {
			return fmt.Errorf("%w: --created-after %q is not a date in the layout %s", domain.ErrInvalid, createdAfter, reconcileDateLayout)
		}
		opts.CreatedAfter = t
	}
	if apply {
		opts.OnItem = func(it cards.ReconcileItem) {
			if it.Outcome != cards.ReconcileSkipped {
				_, _ = fmt.Fprintln(a.rt.Err, reconcileItemLine(it))
			}
		}
	}
	engine, err := cards.NewEngine(cards.Engine{
		Store:        a.st,
		Source:       a.svc,
		ProviderName: a.cfg.TaskManager.Provider,
		Provider:     a.cardProviderFunc(),
		Config:       a.cfg.TaskManager,
		Now:          func() time.Time { return time.Now().UTC() },
		Log:          a.log,
	})
	if err != nil {
		return err
	}
	report, err := (&cards.Reconciler{Engine: engine, Finder: a.svc}).Reconcile(ctx, opts)
	if err != nil {
		return err
	}
	if a.json {
		err = writeJSON(a.rt.Out, report)
	} else {
		err = writeReconcileText(a.rt.Out, report)
	}
	if err != nil {
		return err
	}
	if report.Failed > 0 {
		return fmt.Errorf("%w: %d card(s) failed to cancel", errs.ErrNeedsHuman, report.Failed)
	}
	return nil
}

func writeReconcileText(w io.Writer, r cards.ReconcileReport) error {
	if _, err := fmt.Fprintf(w, "orphans %d, cancelled %d, skipped %d, failed %d\n",
		r.Orphans, r.Cancelled, r.Skipped, r.Failed); err != nil {
		return err
	}
	for _, it := range r.Items {
		if _, err := fmt.Fprintln(w, reconcileItemLine(it)); err != nil {
			return err
		}
	}
	return nil
}

// reconcileItemLine describes one item's outcome on a line.
func reconcileItemLine(it cards.ReconcileItem) string {
	switch it.Outcome {
	case cards.ReconcileOrphan, cards.ReconcileCancelled:
		return fmt.Sprintf("%s %s: %s", it.Outcome, it.Key, it.Summary)
	default:
		return fmt.Sprintf("%s %s: %s", it.Outcome, it.Key, it.Reason)
	}
}

func (a *app) cardsSync(ctx context.Context, initiative string, includeArchived, verbose bool) error {
	opts := cards.SyncOptions{IncludeArchived: includeArchived, IncludeInSync: verbose}
	if initiative != "" {
		id, err := parseID(domain.KindInitiative, initiative)
		if err != nil {
			return err
		}
		opts.InitiativeID = id
	}
	if verbose {
		opts.Progress = func(it cards.SyncItem) { _, _ = fmt.Fprintln(a.rt.Err, syncItemLine(it)) }
	}
	engine, err := cards.NewEngine(cards.Engine{
		Store:        a.st,
		Source:       a.svc,
		ProviderName: a.cfg.TaskManager.Provider,
		Provider:     a.cardProviderFunc(),
		Config:       a.cfg.TaskManager,
		Now:          func() time.Time { return time.Now().UTC() },
		Log:          a.log,
	})
	if err != nil {
		return err
	}
	report, err := (&cards.Syncer{Engine: engine, Lister: a.svc}).Sync(ctx, opts)
	if err != nil {
		return err
	}
	if err := a.writeSyncReport(report); err != nil {
		return err
	}
	if report.Failed > 0 {
		return fmt.Errorf("%w: %d card(s) failed to sync", errs.ErrNeedsHuman, report.Failed)
	}
	return nil
}

func (a *app) writeSyncReport(r cards.SyncReport) error {
	if a.json {
		return writeJSON(a.rt.Out, r)
	}
	return writeSyncText(a.rt.Out, r)
}

func writeSyncText(w io.Writer, r cards.SyncReport) error {
	if _, err := fmt.Fprintf(w, "created %d, updated %d, in sync %d, skipped %d, failed %d\n",
		r.Created, r.Updated, r.InSync, r.Skipped, r.Failed); err != nil {
		return err
	}
	for _, it := range r.Items {
		if _, err := fmt.Fprintln(w, syncItemLine(it)); err != nil {
			return err
		}
	}
	return nil
}

// syncItemLine describes one item's outcome on a line.
func syncItemLine(it cards.SyncItem) string {
	switch it.Outcome {
	case cards.ResultCreated:
		if it.URL != "" {
			return fmt.Sprintf("created %s -> %s %s", it.ID, it.Key, it.URL)
		}
		return fmt.Sprintf("created %s -> %s", it.ID, it.Key)
	case cards.ResultUpdated:
		return fmt.Sprintf("updated %s -> %s", it.ID, it.Key)
	case cards.ResultInSync:
		return fmt.Sprintf("in sync %s -> %s", it.ID, it.Key)
	default:
		return fmt.Sprintf("%s %s: %s", it.Outcome, it.ID, it.Reason)
	}
}
