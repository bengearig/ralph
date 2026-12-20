package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/service"
)

func (b *builder) cardsCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cards",
		Short: "Work with the cards that mirror the plan in the task manager",
	}
	cmd.AddCommand(b.cardsIDCommand())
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
