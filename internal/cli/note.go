package cli

import (
	"context"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

func (b *builder) noteCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "note",
		Short: "Manage task notes",
	}
	cmd.AddCommand(b.noteDeleteCommand())
	return cmd
}

func (b *builder) noteDeleteCommand() *cobra.Command {
	var opts deleteOptions
	cmd := &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete a task note by its N-n ID",
		Long: "Delete a task note by its N-n ID.\n\n" +
			"To drop work you may want back, prefer \"task status <id> CANCELLED\"; delete is for mistakes.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID(domain.KindNote, args[0])
			if err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				del := func(ctx context.Context, id int64, _ bool) (service.DeleteView, error) {
					return a.application.DeleteNote(ctx, id)
				}
				return runDelete(ctx, a, domain.KindNote, id, opts, del)
			})
		},
	}
	opts.addFlags(cmd.Flags())
	return cmd
}
