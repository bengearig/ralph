package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/service"
)

const embeddingsProviderSetting = "embeddings.provider"

func (b *builder) searchCommand() *cobra.Command {
	var kinds []string
	var initiative string
	var limit int
	var archived bool
	cmd := &cobra.Command{
		Use:   "search <query>",
		Short: "Search initiatives, milestones, tasks and documents",
		Long: "Search by meaning when embeddings are on, or by keyword when " + embeddingsProviderSetting + " is none.\n" +
			"Archived items are left out unless --archived is given.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in := service.SearchInput{Query: strings.Join(args, " "), Limit: limit, IncludeArchived: archived}
			if strings.TrimSpace(in.Query) == "" {
				return fmt.Errorf("%w: a search needs a query", domain.ErrInvalid)
			}
			if limit < 0 {
				return fmt.Errorf("%w: --limit must not be negative", domain.ErrInvalid)
			}
			for _, name := range kinds {
				k, err := domain.ParseKind(name)
				if err != nil {
					return err
				}
				in.Kinds = append(in.Kinds, k)
			}
			if initiative != "" {
				id, err := parseID(domain.KindInitiative, initiative)
				if err != nil {
					return err
				}
				in.InitiativeID = id
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				view, err := a.application.Search(ctx, in)
				if err != nil {
					// The server's embedding settings are not this clone's to change.
					if connected(a.cfg) {
						return err
					}
					return withSearchHint(err, a.cfg.Embeddings.Provider)
				}
				return a.writeSearch(view)
			})
		},
	}
	f := cmd.Flags()
	f.StringSliceVar(&kinds, "kind", nil, "only these kinds: initiative, milestone, task, document")
	f.StringVar(&initiative, "initiative", "", "only this initiative's items")
	f.IntVar(&limit, "limit", 0, "most hits to return (default: search.limit)")
	f.BoolVar(&archived, "archived", false, "include archived items")
	return cmd
}

// withSearchHint adds the way out of an embedding failure to err.
func withSearchHint(err error, provider string) error {
	if !errors.Is(err, embed.ErrUnavailable) {
		return err
	}
	var fix string
	switch provider {
	case "ollama":
		fix = "start Ollama"
	case "vertex":
		fix = "check the Google credentials and the embeddings.vertex settings"
	default:
		return err
	}
	return fmt.Errorf("%w; %s, or set %s to none for keyword-only search", err, fix, embeddingsProviderSetting)
}

func (a *app) writeSearch(v service.SearchView) error {
	for _, w := range v.Warnings {
		_, _ = fmt.Fprintf(a.rt.Err, "warning: %s\n", w)
	}
	if v.Pending > 0 && connected(a.cfg) {
		_, _ = fmt.Fprintf(a.rt.Err, "%d chunk(s) are not embedded yet and cannot match; the server embeds them\n", v.Pending)
	} else if v.Pending > 0 {
		_, _ = fmt.Fprintf(a.rt.Err, "%d chunk(s) are not embedded yet and cannot match; run \"%s index\"\n", v.Pending, names.Binary)
	}
	if a.json {
		return writeJSON(a.rt.Out, v)
	}
	return writeHits(a.rt.Out, v)
}

func writeHits(w io.Writer, v service.SearchView) error {
	if _, err := fmt.Fprintf(w, "mode: %s\n", v.Mode); err != nil {
		return err
	}
	if len(v.Hits) == 0 {
		_, err := fmt.Fprintln(w, "no results")
		return err
	}
	for _, h := range v.Hits {
		scope := ""
		if h.InitiativeID != "" {
			scope = "  (" + h.InitiativeID + ")"
		}
		if _, err := fmt.Fprintf(w, "%s  %s  %s%s  %.2f\n", h.ID, h.Kind, h.Title, scope, h.Score); err != nil {
			return err
		}
		if snippet := strings.Join(strings.Fields(h.Snippet), " "); snippet != "" {
			if _, err := fmt.Fprintf(w, "    %s\n", snippet); err != nil {
				return err
			}
		}
	}
	return nil
}

func (b *builder) indexCommand() *cobra.Command {
	var rebuild bool
	var noProgress *bool
	cmd := &cobra.Command{
		Annotations: map[string]string{annotationNotConnected: refusedServerDoes},
		Use:         "index",
		Short:       "Embed every chunk that is not embedded yet",
		Long: "Embed the chunks written while the embedding provider was down, or after " +
			"the model changed. With --rebuild, first rewrite every chunk from the current text.\n\n" +
			"A connected clone refuses it: the server does this work.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				local, err := a.localOnly()
				if err != nil {
					return err
				}
				rep := a.newReporter(*noProgress)
				report, err := func() (service.IndexReport, error) {
					defer rep.Finish()
					started := false
					return local.svc.Reindex(ctx, rebuild, func(done, total int) {
						if !started {
							started = true
							rep.Start("embedding chunks", total)
						}
						rep.Set(done, "")
					})
				}()
				if err != nil {
					if werr := a.writeIndexReport(report); werr != nil {
						return errors.Join(withSearchHint(err, a.cfg.Embeddings.Provider), werr)
					}
					return withSearchHint(err, a.cfg.Embeddings.Provider)
				}
				return a.writeIndexReport(report)
			})
		},
	}
	cmd.Flags().BoolVar(&rebuild, "rebuild", false, "rewrite every chunk before embedding")
	noProgress = addNoProgressFlag(cmd)
	return cmd
}

func (a *app) writeIndexReport(r service.IndexReport) error {
	if a.json {
		return writeJSON(a.rt.Out, r)
	}
	if r.Mode == search.ModeKeyword {
		if r.Rechunked > 0 {
			if _, err := fmt.Fprintf(a.rt.Out, "rechunked %d\n", r.Rechunked); err != nil {
				return err
			}
		}
		_, err := fmt.Fprintf(a.rt.Out, "embeddings are off (%s is none); keyword search needs no indexing\n", embeddingsProviderSetting)
		return err
	}
	_, err := fmt.Fprintf(a.rt.Out, "rechunked %d, embedded %d, remaining %d (%s)\n", r.Rechunked, r.Embedded, r.Remaining, r.Mode)
	return err
}
