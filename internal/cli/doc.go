package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

func (b *builder) docCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "doc",
		Short: "Manage documents",
	}
	cmd.AddCommand(
		b.docCreateCommand(), b.docListCommand(), b.docShowCommand(), b.docUpdateCommand(),
		b.docArchiveCommand(), b.docUnarchiveCommand(), b.docPromoteCommand(), b.docReturnCommand(),
		b.docDeleteCommand(),
	)
	return cmd
}

func (b *builder) docCreateCommand() *cobra.Command {
	var kind, initiative, slug, body, bodyFile string
	cmd := &cobra.Command{
		Use:   "create <title>",
		Short: "Create a document",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, err := domain.ParseDocKind(kind)
			if err != nil {
				return err
			}
			var initiativeID int64
			if initiative != "" {
				if initiativeID, err = parseID(domain.KindInitiative, initiative); err != nil {
					return err
				}
			}
			text, _, err := b.readText(cmd, "body", body, "body-file", bodyFile)
			if err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.application.CreateDocument(ctx, service.DocumentInput{
					InitiativeID: initiativeID, Kind: k, Title: args[0], Slug: slug, Body: text,
				})
				if err != nil {
					return err
				}
				return a.writeDocument(v)
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&kind, "kind", "", "document kind: "+docKindNames()+" (required)")
	f.StringVar(&initiative, "initiative", "", "scope to an initiative (default: project-wide)")
	f.StringVar(&slug, "slug", "", "slug (default: derived from title)")
	f.StringVar(&body, "body", "", "markdown body")
	f.StringVar(&bodyFile, "body-file", "", "read the body from a file, or - for stdin")
	return cmd
}

func (b *builder) docListCommand() *cobra.Command {
	var initiative, kind string
	var project, archived bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List documents",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if initiative != "" && project {
				return fmt.Errorf("%w: --initiative and --project cannot be used together", domain.ErrInvalid)
			}
			f := service.DocumentFilter{ProjectOnly: project, IncludeArchived: archived}
			if initiative != "" {
				id, err := parseID(domain.KindInitiative, initiative)
				if err != nil {
					return err
				}
				f.InitiativeID = id
			}
			if kind != "" {
				k, err := domain.ParseDocKind(kind)
				if err != nil {
					return err
				}
				f.Kind = k
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				views, err := a.application.ListDocuments(ctx, f)
				if err != nil {
					return err
				}
				if a.json {
					return writeJSON(a.rt.Out, views)
				}
				rows := make([][]string, len(views))
				for i, v := range views {
					state := "active"
					if v.Archived {
						state = "archived"
					}
					rows[i] = []string{v.ID, v.Kind, docScope(v), state, v.Slug, v.Title}
				}
				return writeTable(a.rt.Out, []string{"ID", "KIND", "SCOPE", "STATE", "SLUG", "TITLE"}, rows)
			})
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&initiative, "initiative", "", "only this initiative's documents")
	fl.BoolVar(&project, "project", false, "only project-wide documents")
	fl.StringVar(&kind, "kind", "", "only this kind")
	fl.BoolVar(&archived, "archived", false, "include archived documents and those of archived initiatives")
	return cmd
}

func (b *builder) docShowCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "show <id>",
		Short: "Print a document",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID(domain.KindDocument, args[0])
			if err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.application.GetDocument(ctx, id)
				if err != nil {
					return err
				}
				if a.json {
					return writeJSON(a.rt.Out, v)
				}
				if err := writeResourceFields(a.rt.Out, docPairs(v), v.OriginIDs); err != nil {
					return err
				}
				_, err = fmt.Fprintf(a.rt.Out, "\n%s\n", v.Body)
				return err
			})
		},
	}
}

func (b *builder) docUpdateCommand() *cobra.Command {
	var title, kind, body, bodyFile string
	cmd := &cobra.Command{
		Use:   "update <id>",
		Short: "Edit a document's title, kind or body",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID(domain.KindDocument, args[0])
			if err != nil {
				return err
			}
			var patch service.DocumentPatch
			if cmd.Flags().Changed("title") {
				patch.Title = &title
			}
			if cmd.Flags().Changed("kind") {
				k, err := domain.ParseDocKind(kind)
				if err != nil {
					return err
				}
				patch.Kind = &k
			}
			text, set, err := b.readText(cmd, "body", body, "body-file", bodyFile)
			if err != nil {
				return err
			}
			if set {
				patch.Body = &text
			}
			if patch.Title == nil && patch.Kind == nil && patch.Body == nil {
				return fmt.Errorf("%w: pass --title, --kind, --body or --body-file", domain.ErrInvalid)
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.application.UpdateDocument(ctx, id, patch)
				if err != nil {
					return err
				}
				return a.writeDocument(v)
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&title, "title", "", "new title")
	f.StringVar(&kind, "kind", "", "new kind: "+docKindNames())
	f.StringVar(&body, "body", "", "new body")
	f.StringVar(&bodyFile, "body-file", "", "read the new body from a file, or - for stdin")
	return cmd
}

// docIDCommand builds a command that takes a document ID and runs act on it.
func (b *builder) docIDCommand(use, short string, flags func(*cobra.Command),
	act func(context.Context, *app, int64) (service.DocumentView, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   use + " <id>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID(domain.KindDocument, args[0])
			if err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := act(ctx, a, id)
				if err != nil {
					return err
				}
				return a.writeDocument(v)
			})
		},
	}
	if flags != nil {
		flags(cmd)
	}
	return cmd
}

func (b *builder) docArchiveCommand() *cobra.Command {
	return b.docIDCommand("archive", "Archive a document, hiding it and making it read-only", nil,
		func(ctx context.Context, a *app, id int64) (service.DocumentView, error) {
			return a.application.ArchiveDocument(ctx, id)
		})
}

func (b *builder) docUnarchiveCommand() *cobra.Command {
	return b.docIDCommand("unarchive", "Make an archived document editable again", nil,
		func(ctx context.Context, a *app, id int64) (service.DocumentView, error) {
			return a.application.UnarchiveDocument(ctx, id)
		})
}

func (b *builder) docPromoteCommand() *cobra.Command {
	var slug string
	return b.docIDCommand("promote", "Make an initiative's document project-wide, keeping a link to its origin",
		func(cmd *cobra.Command) {
			cmd.Flags().StringVar(&slug, "slug", "", "new slug to apply with the move, to resolve a slug clash")
		},
		func(ctx context.Context, a *app, id int64) (service.DocumentView, error) {
			return a.application.PromoteDocument(ctx, id, slug)
		})
}

func (b *builder) docReturnCommand() *cobra.Command {
	var slug string
	return b.docIDCommand("return", "Return a promoted document to its origin initiative",
		func(cmd *cobra.Command) {
			cmd.Flags().StringVar(&slug, "slug", "", "new slug to apply with the move, to resolve a slug clash")
		},
		func(ctx context.Context, a *app, id int64) (service.DocumentView, error) {
			return a.application.ReturnDocument(ctx, id, slug)
		})
}

func (b *builder) docDeleteCommand() *cobra.Command {
	var opts deleteOptions
	cmd := &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete a document and its search index entries",
		Long: "Delete a document and its search index entries.\n\n" +
			"To drop work you may want back, prefer archiving; delete is for mistakes.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID(domain.KindDocument, args[0])
			if err != nil {
				return err
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				del := func(ctx context.Context, id int64, _ bool) (service.DeleteView, error) {
					return a.application.DeleteDocument(ctx, id)
				}
				return runDelete(ctx, a, domain.KindDocument, id, opts, del)
			})
		},
	}
	opts.addFlags(cmd.Flags())
	return cmd
}

func docKindNames() string {
	kinds := domain.DocKinds()
	names := make([]string, len(kinds))
	for i, k := range kinds {
		names[i] = string(k)
	}
	return strings.Join(names, ", ")
}

// docScope names the initiative a document belongs to, or "project".
func docScope(v service.DocumentView) string {
	if v.InitiativeID == "" {
		return "project"
	}
	return v.InitiativeID
}

func docPairs(v service.DocumentView) []keyValue {
	pairs := []keyValue{{"ID", v.ID}, {"Title", v.Title}, {"Kind", v.Kind}, {"Scope", docScope(v)}, {"Slug", v.Slug}}
	if v.OriginInitiativeID != "" {
		pairs = append(pairs, keyValue{"Origin", v.OriginInitiativeID})
	}
	if v.Archived {
		pairs = append(pairs, keyValue{"Archived", "yes"})
	}
	return pairs
}

func (a *app) writeDocument(v service.DocumentView) error {
	if a.json {
		return writeJSON(a.rt.Out, v)
	}
	return writeResourceFields(a.rt.Out, docPairs(v), v.OriginIDs)
}
