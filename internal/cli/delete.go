package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

// deleteOptions are the flags shared by the delete commands.
type deleteOptions struct {
	force, yes, dryRun bool
}

func (o *deleteOptions) addFlags(flags *pflag.FlagSet) {
	flags.BoolVar(&o.dryRun, "dry-run", false, "show what would be deleted without deleting")
	flags.BoolVar(&o.force, "force", false, "delete even when it removes more than the target or discards progressed work")
	flags.BoolVarP(&o.yes, "yes", "y", false, "skip the confirmation prompt")
}

// runDelete previews the delete, shows what it removes, asks for confirmation and deletes.
// With --json only the final view is written, so the output stays one value.
func runDelete(ctx context.Context, a *app, kind domain.Kind, id int64, o deleteOptions,
	del func(context.Context, int64, bool) (service.DeleteView, error)) error {
	preview, err := a.application.PreviewDelete(ctx, kind, id, o.force)
	if err != nil {
		if errors.Is(err, service.ErrNeedsForce) {
			return fmt.Errorf("%w\nhint: pass --force to delete it anyway", err)
		}
		return err
	}
	if !a.json {
		verb := "Will delete"
		if o.dryRun {
			verb = "Would delete"
		}
		if err := writeDeleteView(a.rt.Out, verb, preview); err != nil {
			return err
		}
	}
	if o.dryRun {
		if a.json {
			return writeJSON(a.rt.Out, preview)
		}
		return nil
	}
	if err := confirm(a.rt, "Delete "+preview.ID+"?", o.yes); err != nil {
		return err
	}
	done, err := del(ctx, id, o.force)
	if err != nil {
		return err
	}
	if a.json {
		return writeJSON(a.rt.Out, done)
	}
	return writeDeleteView(a.rt.Out, "Deleted", done)
}

func writeDeleteView(w io.Writer, verb string, v service.DeleteView) error {
	line := fmt.Sprintf("%s %s", verb, v.ID)
	if c := formatCounts(v.Deleted); c != "" {
		line += ": " + c
	}
	if _, err := fmt.Fprintln(w, line); err != nil {
		return err
	}
	for _, d := range v.Dependents {
		if _, err := fmt.Fprintf(w, "  dependent: %s\n", d); err != nil {
			return err
		}
	}
	return nil
}

// formatCounts renders counts as "key n" pairs in key order.
func formatCounts(counts map[string]int) string {
	keys := make([]string, 0, len(counts))
	for k, n := range counts {
		if n > 0 {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%d %s", counts[k], k)
	}
	return strings.Join(parts, ", ")
}
