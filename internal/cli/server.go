package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed/vertex"
	"github.com/bengearig/ralph/internal/identity"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/storeopen"
)

// openServerDatabase opens the store the settings select for a server. The
// attribute names it in the log, and never holds a connection URL.
func (b *builder) openServerDatabase(ctx context.Context, cfg *config.Config) (identity.Store, slog.Attr, error) {
	var none slog.Attr
	database := slog.String("driver", cfg.Storage.Driver)
	// The default path of a project's database is not a server's.
	if cfg.Storage.Driver == config.StorageDriverSQLite {
		if cfg.Storage.Path == "" {
			return nil, none, errors.New("no database path: set storage.path in the user config file or a --config file, or set " +
				config.EnvVar("storage.path"))
		}
		path, err := filepath.Abs(config.StoragePath(b.rt.WorkDir, cfg))
		if err != nil {
			return nil, none, err
		}
		database = slog.String("database", path)
	}
	opened, err := storeopen.Open(ctx, b.rt.openOptions(b.rt.WorkDir, cfg))
	if err != nil {
		return nil, none, err
	}
	st, ok := opened.(identity.Store)
	if !ok {
		err := fmt.Errorf("the %s store holds no principals or API keys, which a server needs", cfg.Storage.Driver)
		return nil, none, errors.Join(err, opened.Close())
	}
	return st, database, nil
}

// adminRun is what a server administration command works with.
type adminRun struct {
	*identity.Admin
	st   identity.Store
	cfg  *config.Config
	log  *slog.Logger
	rt   Runtime
	json bool
	// vertexOptions are the builder's.
	vertexOptions []vertex.Option
}

// withAdmin opens the server database for cmd, runs fn and closes it.
func (b *builder) withAdmin(cmd *cobra.Command, fn func(ctx context.Context, a adminRun) error) (err error) {
	ctx := cmd.Context()
	loaded, err := loadLayers(b.rt, "", cmd.Flags())
	if err != nil {
		return err
	}
	asJSON, err := cmd.Flags().GetBool("json")
	if err != nil {
		return err
	}
	st, _, err := b.openServerDatabase(ctx, loaded.Config)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, st.Close()) }()
	log := newLogger(b.rt.Err, loaded.Config.Log)
	admin := identity.New(identity.Options{Store: st, Log: log, Now: b.clock})
	return fn(ctx, adminRun{Admin: admin, st: st, cfg: loaded.Config, log: log, rt: b.rt, json: asJSON,
		vertexOptions: b.vertexOptions})
}

// write writes v as JSON, or else as text writes it.
func (a adminRun) write(v any, text func(w io.Writer) error) error {
	return writeResult(a.rt.Out, a.json, v, text)
}

func writeResult(w io.Writer, asJSON bool, v any, text func(w io.Writer) error) error {
	if asJSON {
		return writeJSON(w, v)
	}
	return text(w)
}

func (b *builder) serverCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "server",
		Short: "Administer a server's database",
		Long: `Administers the principals, API keys, grants, projects and search index in the
database that "` + names.Binary + ` serve" serves, by opening it directly. It works while the
server is running, and a change applies to the next request.

The database is chosen as "` + names.Binary + ` serve" chooses it, by storage.driver and the
settings that go with it, in the user config file, a --config file or the
environment. No project config file is read, and --project-dir has no effect.
With sqlite, the default, it is the file at storage.path, which has no default
and is created or migrated as needed. With postgres the connection URL is read
from the environment variable that storage.postgres.url_env names, and the
database must already have been migrated with "` + names.Binary + ` db migrate".

Anyone who can open the database can use these commands. They are not held to
the API's rule that a usable administrator key must remain, so they are how to
recover access.`,
		Example: "  " + names.Binary + " server principal list --config /etc/" + names.Binary + "/server.yaml\n" +
			"  " + config.EnvVar("storage.path") + "=/var/lib/" + names.Binary + "/server.db " + names.Binary + " server project list",
	}
	cmd.AddCommand(b.serverPrincipalCommand(), b.serverKeyCommand(), b.serverGrantCommand(), b.serverProjectCommand(),
		b.serverReindexCommand())
	return cmd
}

func (b *builder) serverPrincipalCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "principal",
		Short: "Manage who holds keys and grants",
	}
	var admin bool
	add := &cobra.Command{
		Use:   "add <name>",
		Short: "Add a principal",
		Long: "Add a principal. The name is 1 to 64 lowercase letters, digits, '.', '_' or '-', starting with " +
			"a letter or digit. --admin makes it a server administrator, which by itself gives no access to " +
			"a project's plan.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withAdmin(cmd, func(ctx context.Context, a adminRun) error {
				v, err := a.CreatePrincipal(ctx, args[0], admin)
				if err != nil {
					return err
				}
				return a.writePrincipal(v)
			})
		},
	}
	add.Flags().BoolVar(&admin, "admin", false, "make it a server administrator")

	list := &cobra.Command{
		Use:   "list",
		Short: "List the principals",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.withAdmin(cmd, func(ctx context.Context, a adminRun) error {
				views, err := a.ListPrincipals(ctx)
				if err != nil {
					return err
				}
				return a.write(views, func(w io.Writer) error { return writePrincipalTable(w, views) })
			})
		},
	}

	var off bool
	setAdmin := &cobra.Command{
		Use:   "admin <name>",
		Short: "Make a principal a server administrator, or stop it being one",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withAdmin(cmd, func(ctx context.Context, a adminRun) error {
				v, err := a.SetAdmin(ctx, args[0], !off)
				if err != nil {
					return err
				}
				return a.writePrincipal(v)
			})
		},
	}
	setAdmin.Flags().BoolVar(&off, "off", false, "take the administrator right away")

	cmd.AddCommand(add, list,
		b.serverPrincipalDisableCommand("disable", "Reject all of a principal's keys", true),
		b.serverPrincipalDisableCommand("enable", "Accept a disabled principal's keys again", false),
		setAdmin)
	return cmd
}

func (b *builder) serverPrincipalDisableCommand(use, short string, disabled bool) *cobra.Command {
	return &cobra.Command{
		Use:   use + " <name>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withAdmin(cmd, func(ctx context.Context, a adminRun) error {
				v, err := a.SetDisabled(ctx, args[0], disabled)
				if err != nil {
					return err
				}
				return a.writePrincipal(v)
			})
		},
	}
}

func (a adminRun) writePrincipal(v identity.Principal) error {
	return a.write(v, func(w io.Writer) error { return writePrincipalFields(w, v) })
}

func writePrincipalTable(w io.Writer, views []identity.Principal) error {
	rows := make([][]string, len(views))
	for i, v := range views {
		rows[i] = []string{v.Name, yesNo(v.Admin), v.CreatedAt, orDash(v.DisabledAt)}
	}
	return writeTable(w, []string{"NAME", "ADMIN", "CREATED", "DISABLED"}, rows)
}

func writePrincipalFields(w io.Writer, v identity.Principal) error {
	return writeKeyValues(w, []keyValue{
		{"Name", v.Name}, {"Admin", yesNo(v.Admin)}, {"Created", v.CreatedAt}, {"Disabled", orDash(v.DisabledAt)},
	})
}

func (b *builder) serverKeyCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "key",
		Short: "Manage API keys",
	}
	var name, expires string
	create := &cobra.Command{
		Use:   "create <principal>",
		Short: "Create a key for a principal",
		Long: "Create a key for a principal and print it on standard output. This is the only time the key " +
			"is shown: only its hash is stored. Without --expires it does not expire.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withAdmin(cmd, func(ctx context.Context, a adminRun) error {
				v, err := a.CreateKey(ctx, args[0], name, expires)
				if err != nil {
					return err
				}
				return writeNewKey(a.rt, a.json, v)
			})
		},
	}
	f := create.Flags()
	f.StringVar(&name, "name", "", "what the key is for (required)")
	f.StringVar(&expires, "expires", "", "how long it lasts, such as 90d or 12h (default: no expiry)")
	_ = create.MarkFlagRequired("name")

	list := &cobra.Command{
		Use:   "list [principal]",
		Short: "List the keys of one principal or of all",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withAdmin(cmd, func(ctx context.Context, a adminRun) error {
				var principal string
				if len(args) == 1 {
					if principal = args[0]; principal == "" {
						return fmt.Errorf("%w: the principal must not be empty", domain.ErrInvalid)
					}
				}
				views, err := a.ListKeys(ctx, principal)
				if err != nil {
					return err
				}
				return a.write(views, func(w io.Writer) error { return writeKeyTable(w, views) })
			})
		},
	}

	var yes bool
	revoke := &cobra.Command{
		Use:   "revoke <prefix>",
		Short: "Revoke a key for good",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withAdmin(cmd, func(ctx context.Context, a adminRun) error {
				k, err := a.GetKey(ctx, args[0])
				if err != nil {
					return err
				}
				if err := confirm(a.rt, "Revoke key "+k.Prefix+" of "+k.Principal+"?", yes); err != nil {
					return err
				}
				v, err := a.RevokeKey(ctx, k.Prefix)
				if err != nil {
					return err
				}
				return a.write(v, func(w io.Writer) error { return writeKeyTable(w, []identity.Key{v}) })
			})
		},
	}
	revoke.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")

	cmd.AddCommand(create, list, revoke)
	return cmd
}

// writeNewKey prints a new key on standard output, the only time it is shown,
// with a warning on standard error.
func writeNewKey(rt Runtime, asJSON bool, v identity.NewKey) error {
	if err := writeResult(rt.Out, asJSON, v, func(w io.Writer) error {
		_, err := fmt.Fprintln(w, v.Secret)
		return err
	}); err != nil {
		return err
	}
	_, err := fmt.Fprintf(rt.Err, "Store this key now: it cannot be shown again. Its prefix is %s.\n", v.Prefix)
	return err
}

func writeKeyTable(w io.Writer, views []identity.Key) error {
	rows := make([][]string, len(views))
	for i, v := range views {
		rows[i] = []string{v.Prefix, v.Name, v.Principal, v.CreatedAt, orDash(v.ExpiresAt), orDash(v.LastUsedAt), v.State}
	}
	return writeTable(w, []string{"PREFIX", "NAME", "PRINCIPAL", "CREATED", "EXPIRES", "LAST USED", "STATE"}, rows)
}

func (b *builder) serverGrantCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "grant",
		Short: "Manage who may read or write each project",
	}
	set := &cobra.Command{
		Use:   "set <principal> <project-slug> <read|write>",
		Short: "Give a principal access to a project, or change it",
		Args:  cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withAdmin(cmd, func(ctx context.Context, a adminRun) error {
				v, err := a.SetGrant(ctx, args[0], args[1], domain.Role(args[2]))
				if err != nil {
					return err
				}
				return a.write(v, func(w io.Writer) error { return writeGrantTable(w, []identity.Grant{v}) })
			})
		},
	}

	var yes bool
	remove := &cobra.Command{
		Use:   "remove <principal> <project-slug>",
		Short: "Take away a principal's access to a project",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withAdmin(cmd, func(ctx context.Context, a adminRun) error {
				g, err := a.GetGrant(ctx, args[0], args[1])
				if err != nil {
					return err
				}
				if err := confirm(a.rt, "Remove the grant of "+g.Principal+" on "+g.Project+"?", yes); err != nil {
					return err
				}
				if err := a.RemoveGrant(ctx, g.Principal, g.Project); err != nil {
					return err
				}
				removed := map[string]string{"principal": g.Principal, "project": g.Project, "removed": g.Project}
				return a.write(removed, func(w io.Writer) error {
					_, err := fmt.Fprintf(w, "Removed the grant of %s on %s\n", g.Principal, g.Project)
					return err
				})
			})
		},
	}
	remove.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")

	var principal, project string
	list := &cobra.Command{
		Use:   "list",
		Short: "List the grants",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			for name, value := range map[string]string{"principal": principal, "project": project} {
				if cmd.Flags().Changed(name) && value == "" {
					return fmt.Errorf("%w: --%s must not be empty", domain.ErrInvalid, name)
				}
			}
			return b.withAdmin(cmd, func(ctx context.Context, a adminRun) error {
				views, err := a.ListGrants(ctx, principal, project)
				if err != nil {
					return err
				}
				return a.write(views, func(w io.Writer) error { return writeGrantTable(w, views) })
			})
		},
	}
	f := list.Flags()
	f.StringVar(&principal, "principal", "", "only this principal's grants")
	f.StringVar(&project, "project", "", "only grants on the project with this slug")

	cmd.AddCommand(set, remove, list)
	return cmd
}

func writeGrantTable(w io.Writer, views []identity.Grant) error {
	rows := make([][]string, len(views))
	for i, v := range views {
		rows[i] = []string{v.Principal, v.Project, v.Role, v.CreatedAt}
	}
	return writeTable(w, []string{"PRINCIPAL", "PROJECT", "ROLE", "CREATED"}, rows)
}

func (b *builder) serverProjectCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "project",
		Short: "Manage the server's projects",
	}
	var slug string
	create := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a project",
		Long: "Create a project with no repository. Without --slug the slug is derived from the name. A slug " +
			"that another project has is refused. It gives nobody access: see \"" + names.Binary + " server grant set\".",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("slug") && slug == "" {
				return fmt.Errorf("%w: --slug must not be empty", domain.ErrInvalid)
			}
			return b.withAdmin(cmd, func(ctx context.Context, a adminRun) error {
				v, err := a.CreateProject(ctx, args[0], slug)
				if err != nil {
					return err
				}
				return a.write(v, func(w io.Writer) error { return writeNewProject(w, v) })
			})
		},
	}
	create.Flags().StringVar(&slug, "slug", "", "slug that names the project in API paths (default: from the name)")

	list := &cobra.Command{
		Use:   "list",
		Short: "List the projects",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.withAdmin(cmd, func(ctx context.Context, a adminRun) error {
				views, err := a.ListProjects(ctx)
				if err != nil {
					return err
				}
				return a.write(views, func(w io.Writer) error { return writeProjectTable(w, views) })
			})
		},
	}

	cmd.AddCommand(create, list,
		b.serverProjectArchiveCommand("archive", "Make a project read-only",
			"Archive a project: it can still be read and searched, and every change to its plan is refused. Keys, "+
				"grants and repository bindings can still be changed, and pending deliveries and indexing still run. "+
				"Archiving an archived project changes nothing.",
			(*identity.Admin).ArchiveProject),
		b.serverProjectArchiveCommand("unarchive", "Make an archived project writable again",
			"Unarchive a project, restoring it as it was. Unarchiving an active project changes nothing.",
			(*identity.Admin).UnarchiveProject),
		b.serverProjectDeleteCommand())
	return cmd
}

func (b *builder) serverProjectArchiveCommand(use, short, long string,
	change func(*identity.Admin, context.Context, string) (service.ProjectView, error),
) *cobra.Command {
	return &cobra.Command{
		Use:   use + " <project-slug>",
		Short: short,
		Long:  long,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withAdmin(cmd, func(ctx context.Context, a adminRun) error {
				v, err := change(a.Admin, ctx, args[0])
				if err != nil {
					return err
				}
				return a.write(v, func(w io.Writer) error { return writeProjectFields(w, v) })
			})
		},
	}
}

func (b *builder) serverProjectDeleteCommand() *cobra.Command {
	var confirmSlug string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "delete <project-slug>",
		Short: "Delete an archived project and everything in it",
		Long: "Delete a project for good, with its plan, documents, imports, events, webhooks, card records, " +
			"repository bindings and grants. Principals and keys stay, and the slug can be used again. Only an " +
			"archived project can be deleted, and --confirm must repeat its slug. Deliveries still pending are " +
			"discarded. --dry-run shows what would be removed and removes nothing.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withAdmin(cmd, func(ctx context.Context, a adminRun) error {
				v, err := a.DeleteProject(ctx, args[0], confirmSlug, dryRun, nil)
				if err != nil {
					return err
				}
				verb := "Deleted"
				if dryRun {
					verb = "Would delete"
				}
				return a.write(v, func(w io.Writer) error { return writeDeleteView(w, verb, v) })
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&confirmSlug, "confirm", "", "the project's slug again, to confirm (required)")
	f.BoolVar(&dryRun, "dry-run", false, "show what would be deleted without deleting")
	return cmd
}

func writeNewProject(w io.Writer, v service.ProjectView) error {
	return writeKeyValues(w, []keyValue{{"ID", v.ID}, {"Slug", v.Slug}, {"Name", v.Name}})
}

func writeProjectFields(w io.Writer, v service.ProjectView) error {
	return writeKeyValues(w, []keyValue{
		{"ID", v.ID}, {"Slug", v.Slug}, {"Name", v.Name}, {"Archived", orDash(v.ArchivedAt)},
	})
}

func writeProjectTable(w io.Writer, views []service.ProjectView) error {
	rows := make([][]string, len(views))
	for i, v := range views {
		rows[i] = []string{v.ID, v.Slug, v.Name, orDash(v.ArchivedAt)}
	}
	return writeTable(w, []string{"ID", "SLUG", "NAME", "ARCHIVED"}, rows)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
