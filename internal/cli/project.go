package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

func (b *builder) projectCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "project",
		Short: "Show the project and manage its repositories",
	}
	repo := &cobra.Command{
		Use:   "repo",
		Short: "Manage the project's repositories",
	}
	repo.AddCommand(
		b.repoListCommand(), b.repoAddCommand(), b.repoUpdateCommand(), b.repoRemoveCommand(), b.repoPrimaryCommand(),
	)
	cmd.AddCommand(b.projectShowCommand(), repo)
	return cmd
}

func (b *builder) projectShowCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "show",
		Short: "Show the project and its repositories",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.application.GetProject(ctx)
				if err != nil {
					return err
				}
				if a.json {
					return writeJSON(a.rt.Out, v)
				}
				pairs := []keyValue{{"Name", v.Name}, {"Slug", v.Slug}}
				if v.ArchivedAt != "" {
					pairs = append(pairs, keyValue{"Archived", v.ArchivedAt})
				}
				if err := writeKeyValues(a.rt.Out, pairs); err != nil {
					return err
				}
				if _, err := fmt.Fprintln(a.rt.Out, "\nRepositories:"); err != nil {
					return err
				}
				return writeRepoTable(a.rt.Out, v.Repositories)
			})
		},
	}
}

func (b *builder) repoListCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the project's repositories",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.application.GetProject(ctx)
				if err != nil {
					return err
				}
				if a.json {
					return writeJSON(a.rt.Out, v.Repositories)
				}
				return writeRepoTable(a.rt.Out, v.Repositories)
			})
		},
	}
}

func (b *builder) repoAddCommand() *cobra.Command {
	var remote, branch string
	var primary bool
	cmd := &cobra.Command{
		Use:   "add <name>",
		Short: "Add a repository",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				v, err := a.application.AddRepository(ctx, service.RepositoryInput{
					Name: args[0], RemoteURL: remote, BaseBranch: branch, Primary: primary,
				})
				if err != nil {
					return err
				}
				return a.writeRepo(v)
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&remote, "remote-url", "", "remote URL")
	f.StringVar(&branch, "base-branch", "", "base branch (default: main)")
	f.BoolVar(&primary, "primary", false, "make it the primary repository")
	return cmd
}

func (b *builder) repoUpdateCommand() *cobra.Command {
	var name, remote, branch string
	cmd := &cobra.Command{
		Use:   "update <id or name>",
		Short: "Update a repository",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var p service.RepositoryPatch
			f := cmd.Flags()
			if f.Changed("name") {
				p.Name = &name
			}
			if f.Changed("remote-url") {
				p.RemoteURL = &remote
			}
			if f.Changed("base-branch") {
				p.BaseBranch = &branch
			}
			if p.Name == nil && p.RemoteURL == nil && p.BaseBranch == nil {
				return fmt.Errorf("%w: pass at least one of --name, --remote-url or --base-branch", domain.ErrInvalid)
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				id, err := resolveRepo(ctx, a, args[0])
				if err != nil {
					return err
				}
				v, err := a.application.UpdateRepository(ctx, id, p)
				if err != nil {
					return err
				}
				return a.writeRepo(v)
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&name, "name", "", "new name")
	f.StringVar(&remote, "remote-url", "", "remote URL")
	f.StringVar(&branch, "base-branch", "", "base branch")
	return cmd
}

func (b *builder) repoRemoveCommand() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "remove <id or name>",
		Short: "Remove a repository",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				id, err := resolveRepo(ctx, a, args[0])
				if err != nil {
					return err
				}
				label := domain.FormatID(domain.KindRepository, id)
				if err := confirm(a.rt, "Remove repository "+label+"?", yes); err != nil {
					return err
				}
				if err := a.application.RemoveRepository(ctx, id); err != nil {
					return err
				}
				if a.json {
					return writeJSON(a.rt.Out, map[string]string{"id": label, "removed": label})
				}
				_, err = fmt.Fprintf(a.rt.Out, "Removed %s\n", label)
				return err
			})
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")
	return cmd
}

func (b *builder) repoPrimaryCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "primary <id or name>",
		Short: "Make a repository the primary one",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				id, err := resolveRepo(ctx, a, args[0])
				if err != nil {
					return err
				}
				v, err := a.application.SetPrimaryRepository(ctx, id)
				if err != nil {
					return err
				}
				return a.writeRepo(v)
			})
		},
	}
}

// resolveRepo finds a repository by display ID, which wins, or else by name.
func resolveRepo(ctx context.Context, a *app, arg string) (int64, error) {
	p, err := a.application.GetProject(ctx)
	if err != nil {
		return 0, err
	}
	if id, err := parseID(domain.KindRepository, arg); err == nil {
		want := domain.FormatID(domain.KindRepository, id)
		for _, r := range p.Repositories {
			if r.ID == want {
				return id, nil
			}
		}
	}
	for _, r := range p.Repositories {
		if r.Name == arg {
			return parseID(domain.KindRepository, r.ID)
		}
	}
	return 0, fmt.Errorf("%w: no repository %q; use a display ID such as R-1 or a repository name", store.ErrNotFound, arg)
}

func repoPairs(v service.RepositoryView) []keyValue {
	primary := "no"
	if v.Primary {
		primary = "yes"
	}
	return []keyValue{
		{"ID", v.ID}, {"Name", v.Name}, {"Remote URL", orNone(v.RemoteURL)},
		{"Base branch", v.BaseBranch}, {"Primary", primary},
	}
}

func (a *app) writeRepo(v service.RepositoryView) error {
	if a.json {
		return writeJSON(a.rt.Out, v)
	}
	return writeKeyValues(a.rt.Out, repoPairs(v))
}

func writeRepoTable(w io.Writer, repos []service.RepositoryView) error {
	rows := make([][]string, len(repos))
	for i, r := range repos {
		mark := ""
		if r.Primary {
			mark = "*"
		}
		rows[i] = []string{r.ID, r.Name, r.RemoteURL, r.BaseBranch, mark}
	}
	return writeTable(w, []string{"ID", "NAME", "REMOTE URL", "BASE BRANCH", "PRIMARY"}, rows)
}
