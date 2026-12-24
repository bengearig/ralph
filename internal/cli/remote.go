package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/apikey"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/identity"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/remote"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

const defaultAdminKeyEnv = "RALPH_ADMIN_KEY"

// remoteRun is what a command that administers a server over its API works with.
type remoteRun struct {
	*remote.Admin
	rt   Runtime
	json bool
}

// write writes v as JSON, or else as text writes it.
func (r remoteRun) write(v any, text func(w io.Writer) error) error {
	return writeResult(r.rt.Out, r.json, v, text)
}

// withRemote runs fn with the administration of the server cmd names.
func (b *builder) withRemote(cmd *cobra.Command, fn func(ctx context.Context, r remoteRun) error) error {
	flags := cmd.Flags()
	asJSON, err := flags.GetBool("json")
	if err != nil {
		return err
	}
	keyEnv, err := flags.GetString("key-env")
	if err != nil {
		return err
	}
	if keyEnv == "" {
		return fmt.Errorf("%w: --key-env must not be empty", domain.ErrInvalid)
	}
	// It is printed in errors.
	if apikey.Redact(keyEnv) != keyEnv {
		return fmt.Errorf("%w: --key-env takes the name of an environment variable, not a key", domain.ErrInvalid)
	}
	server, err := b.adminServer(cmd)
	if err != nil {
		return err
	}
	key, ok := lookupEnviron(b.rt.Environ, keyEnv)
	if !ok || key == "" {
		return fmt.Errorf("%w: the environment variable %s is unset or empty; set it to an API key of a server administrator, "+
			"or name another with --key-env", domain.ErrInvalid, keyEnv)
	}
	server.Key, server.KeyEnv, server.Version = key, keyEnv, b.buildVersion
	admin, err := remote.NewAdmin(server)
	if err != nil {
		return err
	}
	return fn(cmd.Context(), remoteRun{Admin: admin, rt: b.rt, json: asJSON})
}

// adminServer is the server that cmd administers: the one --url names, or else
// the approved one of the connected clone. The key is not looked at.
func (b *builder) adminServer(cmd *cobra.Command) (remote.AdminOptions, error) {
	var none remote.AdminOptions
	flags := cmd.Flags()
	if flags.Changed("url") {
		url, err := flags.GetString("url")
		if err != nil {
			return none, err
		}
		if url == "" {
			return none, fmt.Errorf("%w: --url must not be empty", domain.ErrInvalid)
		}
		// The person named the server, so no project's settings are read.
		loaded, err := loadLayers(b.rt, "", flags)
		if err != nil {
			return none, err
		}
		return remote.AdminOptions{URL: url, URLName: "--url", Timeout: loaded.Config.Remote.Timeout}, nil
	}

	notConnected := fmt.Errorf("%w: pass --url, or run this in a clone that `%s connect` has connected", domain.ErrInvalid, names.Binary)
	flagDir, err := flags.GetString("project-dir")
	if err != nil {
		return none, err
	}
	dir, err := findProjectDir(b.rt, flagDir)
	if errors.Is(err, store.ErrNotFound) {
		return none, notConnected
	}
	if err != nil {
		return none, err
	}
	loaded, err := loadLayers(b.rt, config.ProjectPath(dir), flags)
	if err != nil {
		return none, err
	}
	cfg := loaded.Config.Remote
	if cfg.URL == "" {
		return none, notConnected
	}
	if b.rt.ConfigDir == nil {
		return none, errors.New("no user config directory to read the approval from")
	}
	configDir, err := b.rt.ConfigDir()
	if err != nil {
		return none, fmt.Errorf("locating user config directory: %w", err)
	}
	// The URL can come from a committed file, so it needs the clone's approval.
	if err := remote.NewApprovals(configDir).Check(cfg.URL, cfg.KeyEnv); err != nil {
		return none, err
	}
	return remote.AdminOptions{URL: cfg.URL, URLName: "remote.url", Timeout: cfg.Timeout}, nil
}

func (b *builder) remoteCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remote",
		Short: "Administer a server over its API",
		Long: `Administers the projects, principals, API keys and grants of a server run with
"` + names.Binary + ` serve", over its API. The key must be that of a server administrator,
and is read from the environment variable that --key-env names.

The server is the one --url names. Without --url it is remote.url of a connected
clone, which this machine must have approved with "` + names.Binary + ` connect". Plain http is
allowed only to a loopback address. Outside a project, pass --url.

Unlike "` + names.Binary + ` server", which opens the database directly, these commands are
held to the API's rule that a usable administrator key must remain.`,
		Example: "  " + names.Binary + " remote project list --url https://ralph.example.com\n" +
			"  " + names.Binary + " remote grant set ci recipes read",
	}
	f := cmd.PersistentFlags()
	f.String("url", "", "address of the server (default: remote.url of the connected clone)")
	f.String("key-env", defaultAdminKeyEnv, "environment variable holding an administrator's API key")
	cmd.AddCommand(b.remoteProjectCommand(), b.remotePrincipalCommand(), b.remoteKeyCommand(), b.remoteGrantCommand())
	return cmd
}

func (b *builder) remotePrincipalCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "principal",
		Short: "Manage who holds keys and grants",
	}
	var admin bool
	add := &cobra.Command{
		Use:     "add <name>",
		Aliases: []string{"create"},
		Short:   "Add a principal",
		Long: "Add a principal. The name is 1 to 64 lowercase letters, digits, '.', '_' or '-', starting with " +
			"a letter or digit. --admin makes it a server administrator, which by itself gives no access to " +
			"a project's plan. \"create\" is another name for this command.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withRemote(cmd, func(ctx context.Context, r remoteRun) error {
				v, err := r.CreatePrincipal(ctx, args[0], admin)
				if err != nil {
					return err
				}
				return r.writePrincipal(v)
			})
		},
	}
	add.Flags().BoolVar(&admin, "admin", false, "make it a server administrator")

	list := &cobra.Command{
		Use:   "list",
		Short: "List the principals",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.withRemote(cmd, func(ctx context.Context, r remoteRun) error {
				views, err := r.ListPrincipals(ctx)
				if err != nil {
					return err
				}
				return r.write(views, func(w io.Writer) error { return writePrincipalTable(w, views) })
			})
		},
	}

	var off bool
	setAdmin := &cobra.Command{
		Use:     "admin <name>",
		Aliases: []string{"set-admin"},
		Short:   "Make a principal a server administrator, or stop it being one",
		Long: "Make a principal a server administrator, or with --off stop it being one. \"set-admin\" is another " +
			"name for this command.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withRemote(cmd, func(ctx context.Context, r remoteRun) error {
				v, err := r.SetAdmin(ctx, args[0], !off)
				if err != nil {
					return err
				}
				return r.writePrincipal(v)
			})
		},
	}
	setAdmin.Flags().BoolVar(&off, "off", false, "take the administrator right away")

	cmd.AddCommand(add, list,
		b.remotePrincipalDisableCommand("disable", "Reject all of a principal's keys", true),
		b.remotePrincipalDisableCommand("enable", "Accept a disabled principal's keys again", false),
		setAdmin)
	return cmd
}

func (b *builder) remotePrincipalDisableCommand(use, short string, disabled bool) *cobra.Command {
	return &cobra.Command{
		Use:   use + " <name>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withRemote(cmd, func(ctx context.Context, r remoteRun) error {
				v, err := r.SetDisabled(ctx, args[0], disabled)
				if err != nil {
					return err
				}
				return r.writePrincipal(v)
			})
		},
	}
}

func (r remoteRun) writePrincipal(v identity.Principal) error {
	return r.write(v, func(w io.Writer) error { return writePrincipalFields(w, v) })
}

func (b *builder) remoteKeyCommand() *cobra.Command {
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
			return b.withRemote(cmd, func(ctx context.Context, r remoteRun) error {
				v, err := r.CreateKey(ctx, args[0], name, expires)
				if err != nil {
					return err
				}
				return writeNewKey(r.rt, r.json, v)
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
			var principal string
			if len(args) == 1 {
				if principal = args[0]; principal == "" {
					return fmt.Errorf("%w: the principal must not be empty", domain.ErrInvalid)
				}
			}
			return b.withRemote(cmd, func(ctx context.Context, r remoteRun) error {
				views, err := r.ListKeys(ctx, principal)
				if err != nil {
					return err
				}
				return r.write(views, func(w io.Writer) error { return writeKeyTable(w, views) })
			})
		},
	}

	var yes bool
	revoke := &cobra.Command{
		Use:   "revoke <prefix>",
		Short: "Revoke a key for good",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withRemote(cmd, func(ctx context.Context, r remoteRun) error {
				k, err := r.GetKey(ctx, args[0])
				if err != nil {
					return err
				}
				if err := confirm(r.rt, "Revoke key "+k.Prefix+" of "+k.Principal+"?", yes); err != nil {
					return err
				}
				v, err := r.RevokeKey(ctx, k.Prefix)
				if err != nil {
					return err
				}
				return r.write(v, func(w io.Writer) error { return writeKeyTable(w, []identity.Key{v}) })
			})
		},
	}
	revoke.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")

	cmd.AddCommand(create, list, revoke)
	return cmd
}

func (b *builder) remoteGrantCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "grant",
		Short: "Manage who may read or write each project",
	}
	set := &cobra.Command{
		Use:   "set <principal> <project-slug> <read|write>",
		Short: "Give a principal access to a project, or change it",
		Args:  cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withRemote(cmd, func(ctx context.Context, r remoteRun) error {
				v, err := r.SetGrant(ctx, args[0], args[1], domain.Role(args[2]))
				if err != nil {
					return err
				}
				return r.write(v, func(w io.Writer) error { return writeGrantTable(w, []identity.Grant{v}) })
			})
		},
	}

	var yes bool
	remove := &cobra.Command{
		Use:   "remove <principal> <project-slug>",
		Short: "Take away a principal's access to a project",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withRemote(cmd, func(ctx context.Context, r remoteRun) error {
				g, err := r.GetGrant(ctx, args[0], args[1])
				if err != nil {
					return err
				}
				if err := confirm(r.rt, "Remove the grant of "+g.Principal+" on "+g.Project+"?", yes); err != nil {
					return err
				}
				if err := r.RemoveGrant(ctx, g.Principal, g.Project); err != nil {
					return err
				}
				removed := map[string]string{"principal": g.Principal, "project": g.Project, "removed": g.Project}
				return r.write(removed, func(w io.Writer) error {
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
			return b.withRemote(cmd, func(ctx context.Context, r remoteRun) error {
				views, err := r.ListGrants(ctx, principal, project)
				if err != nil {
					return err
				}
				return r.write(views, func(w io.Writer) error { return writeGrantTable(w, views) })
			})
		},
	}
	f := list.Flags()
	f.StringVar(&principal, "principal", "", "only this principal's grants")
	f.StringVar(&project, "project", "", "only grants on the project with this slug")

	cmd.AddCommand(set, remove, list)
	return cmd
}

func (b *builder) remoteProjectCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "project",
		Short: "Manage the server's projects",
	}
	var slug string
	create := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a project",
		Long: "Create a project with no repository. Without --slug the slug is derived from the name. A slug " +
			"that another project has is refused. It gives nobody access: see \"" + names.Binary + " remote grant set\".",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("slug") && slug == "" {
				return fmt.Errorf("%w: --slug must not be empty", domain.ErrInvalid)
			}
			return b.withRemote(cmd, func(ctx context.Context, r remoteRun) error {
				v, err := r.CreateProject(ctx, args[0], slug)
				if err != nil {
					return err
				}
				return r.write(v, func(w io.Writer) error { return writeNewProject(w, v) })
			})
		},
	}
	create.Flags().StringVar(&slug, "slug", "", "slug that names the project in API paths (default: from the name)")

	list := &cobra.Command{
		Use:   "list",
		Short: "List the projects",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return b.withRemote(cmd, func(ctx context.Context, r remoteRun) error {
				views, err := r.ListProjects(ctx)
				if err != nil {
					return err
				}
				return r.write(views, func(w io.Writer) error { return writeProjectTable(w, views) })
			})
		},
	}

	rename := &cobra.Command{
		Use:   "rename <project-slug> <name>",
		Short: "Change a project's name",
		Long:  "Change a project's name. Its slug stays. An archived project is not renamed.",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withRemote(cmd, func(ctx context.Context, r remoteRun) error {
				v, err := r.RenameProject(ctx, args[0], args[1])
				if err != nil {
					return err
				}
				return r.write(v, func(w io.Writer) error { return writeProjectFields(w, v) })
			})
		},
	}

	cmd.AddCommand(create, list, rename,
		b.remoteProjectArchiveCommand("archive", "Make a project read-only",
			"Archive a project: it can still be read and searched, and every change to its plan is refused. Keys, "+
				"grants and repository bindings can still be changed, and pending deliveries and indexing still run. "+
				"Archiving an archived project changes nothing.",
			(*remote.Admin).ArchiveProject),
		b.remoteProjectArchiveCommand("unarchive", "Make an archived project writable again",
			"Unarchive a project, restoring it as it was. Unarchiving an active project changes nothing.",
			(*remote.Admin).UnarchiveProject),
		b.remoteProjectDeleteCommand())
	return cmd
}

func (b *builder) remoteProjectArchiveCommand(use, short, long string,
	change func(*remote.Admin, context.Context, string) (service.ProjectView, error),
) *cobra.Command {
	return &cobra.Command{
		Use:   use + " <project-slug>",
		Short: short,
		Long:  long,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withRemote(cmd, func(ctx context.Context, r remoteRun) error {
				v, err := change(r.Admin, ctx, args[0])
				if err != nil {
					return err
				}
				return r.write(v, func(w io.Writer) error { return writeProjectFields(w, v) })
			})
		},
	}
}

func (b *builder) remoteProjectDeleteCommand() *cobra.Command {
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
			return b.withRemote(cmd, func(ctx context.Context, r remoteRun) error {
				v, err := r.DeleteProject(ctx, args[0], confirmSlug, dryRun)
				if err != nil {
					return err
				}
				verb := "Deleted"
				if dryRun {
					verb = "Would delete"
				}
				return r.write(v, func(w io.Writer) error { return writeDeleteView(w, verb, v) })
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&confirmSlug, "confirm", "", "the project's slug again, to confirm (required)")
	f.BoolVar(&dryRun, "dry-run", false, "show what would be deleted without deleting")
	return cmd
}
