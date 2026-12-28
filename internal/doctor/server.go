package doctor

import (
	"context"
	"fmt"
	"time"

	"github.com/bengearig/ralph/internal/api"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed/vertex"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/storeopen"
)

const (
	checkServerConfig   = "server.config"
	checkServerDatabase = "server.database"
	checkServerAPIKeys  = "server.api-keys"
	checkServerProjects = "server.projects"
	checkServerListen   = "server.listen"
)

// Server is what the checks of a "serve" host read.
type Server struct {
	// LoadConfig loads and validates the configuration serve would, which has no
	// project file.
	LoadConfig func() (*config.Config, error)
	// StoreOptions is how serve opens its database.
	StoreOptions func(*config.Config) storeopen.Options
	// LookupEnv reads the environment of the command being run.
	LookupEnv func(string) (string, bool)
	// Now is the clock that key expiry is judged by. Nil means time.Now.
	Now func() time.Time
	// VertexOptions replace how the Vertex check reaches Google; only tests set them.
	VertexOptions []vertex.Option
}

// Run runs the checks of the server host.
func (s Server) Run(ctx context.Context) (Report, error) {
	specs, closeStore := s.specs(ctx)
	// Nothing was written, so a failed close loses nothing.
	defer func() { _ = closeStore() }()
	return Run(ctx, specs)
}

func serverAdvice() sqliteAdvice {
	return sqliteAdvice{
		missing: fmt.Sprintf("set storage.path to the server's database, or create one with %q",
			names.Binary+" server principal add <name> --admin"),
		foreign:  "set storage.path to the server's database",
		migrator: "serve",
		migrate:  fmt.Sprintf("start %q with these settings", names.Binary+" serve"),
	}
}

// specs returns the checks and what releases the store. There is a check per
// project, so the configuration, database and projects are read before the
// checks run; a cancelled ctx is then reported by Run.
func (s Server) specs(ctx context.Context) ([]Spec, func() error) {
	db := &database{advice: serverAdvice()}
	var (
		opened   Finding
		projects []domain.Project
		listErr  error
	)
	cfg, cfgErr := s.LoadConfig()
	if cfgErr == nil {
		db.cfg, db.opts = cfg, s.StoreOptions(cfg)
		opened = db.served(ctx)
	}
	if db.st != nil {
		listCtx, cancel := context.WithTimeout(ctx, networkTimeout)
		defer cancel()
		projects, listErr = db.st.ListProjects(listCtx)
	}
	external := &services{cfg: cfg, lookupEnv: s.LookupEnv, vertexOptions: s.VertexOptions}

	configured := func(id string, run func(context.Context) Finding) Spec {
		return Spec{ID: id, Needs: []string{checkServerConfig}, Run: run}
	}
	// stored is a check that reads the database.
	stored := func(id, slug string, run func(context.Context) Finding) Spec {
		return Spec{ID: id, Project: slug, Needs: []string{checkServerDatabase}, Run: func(ctx context.Context) Finding {
			// An older schema is only a warning, yet leaves nothing to read.
			if db.st == nil {
				return needs(checkServerDatabase)
			}
			return run(ctx)
		}}
	}
	// each is the check of every project in of, or one saying why there is none.
	each := func(id string, of []domain.Project, none string, check func(context.Context, domain.Project) Finding) []Spec {
		if len(of) == 0 {
			return []Spec{stored(id, "", func(context.Context) Finding {
				if listErr != nil {
					return needs(checkServerProjects)
				}
				return skipped(none)
			})}
		}
		specs := make([]Spec, len(of))
		for i, p := range of {
			specs[i] = stored(id, p.Slug, func(ctx context.Context) Finding { return check(ctx, p) })
		}
		return specs
	}

	specs := []Spec{
		{ID: checkServerConfig, Run: func(context.Context) Finding {
			if cfgErr != nil {
				return failure(cfgErr.Error(), fmt.Sprintf("edit the file, %s* variable or flag that sets what the message names",
					config.EnvPrefix))
			}
			return ok("configuration loads")
		}},
		configured(checkServerDatabase, func(context.Context) Finding { return opened }),
		stored(checkServerAPIKeys, "", func(ctx context.Context) Finding { return s.apiKeys(ctx, db.st) }),
		stored(checkServerProjects, "", func(context.Context) Finding {
			switch {
			case listErr != nil:
				return failure(listErr.Error(), "resolve the problem the message names")
			case len(projects) == 0:
				return warning("the database holds no project",
					fmt.Sprintf("run %q", names.Binary+" server project create <name>"))
			}
			return ok(fmt.Sprintf("%d project(s)", len(projects)))
		}),
		configured(checkServerListen, func(context.Context) Finding { return listen(cfg.Server.Listen) }),
		configured(checkServicesIssueTracker, external.issueTracker),
		configured(checkServicesTaskManager, external.taskManager),
	}

	none := "the database holds no project"
	specs = append(specs, each(checkServicesWebhooks, projects, none,
		func(ctx context.Context, p domain.Project) Finding { return external.webhooks(ctx, db.st, p.ID) })...)
	specs = append(specs, configured(checkServicesEmbeddings, external.embeddings))

	var active []domain.Project
	for _, p := range projects {
		if p.ArchivedAt.IsZero() {
			active = append(active, p)
		}
	}
	if len(projects) > 0 {
		none = "every project is archived"
	}
	queued := func(id string, check func(delivery, context.Context) Finding) []Spec {
		return each(id, active, none, func(ctx context.Context, p domain.Project) Finding {
			return check(serverQueues(db.st, p, cfg.Server.Processor), ctx)
		})
	}
	specs = append(specs, queued(checkDeliveryDeliveries, delivery.deliveries)...)
	specs = append(specs, queued(checkDeliveryIndex, delivery.index)...)
	specs = append(specs, queued(checkDeliveryEvents, delivery.events)...)
	return specs, db.close
}

// served checks the database as serve would open it, but changes nothing. It
// leaves st nil unless the database can be read.
func (d *database) served(ctx context.Context) Finding {
	if !d.postgres() && d.cfg.Storage.Path == "" {
		return failure(storeopen.ErrNoServerPath.Error(), "set storage.path to the server's database file")
	}
	if f := d.path(ctx); f.Status != OK {
		return f
	}
	f := d.schema(ctx)
	if d.st == nil {
		return f
	}
	if _, has := d.st.(store.IdentityStore); !has {
		d.st = nil
		return failure(storeopen.NoIdentities(d.cfg.Storage.Driver).Error(), "set storage.driver to sqlite or postgres")
	}
	if f.Status == OK {
		f.Message = storeopen.Location(d.opts) + ": " + f.Message
	}
	return f
}

// apiKeys requires a key the server would accept from some request.
func (s Server) apiKeys(ctx context.Context, st store.Store) Finding {
	identities, has := st.(store.IdentityStore)
	if !has {
		return needs(checkServerDatabase)
	}
	ctx, cancel := context.WithTimeout(ctx, networkTimeout)
	defer cancel()
	unlisted := func(err error) Finding { return failure(err.Error(), "resolve the problem the message names") }
	keys, err := identities.ListAPIKeys(ctx, 0)
	if err != nil {
		return unlisted(err)
	}
	principals, err := identities.ListPrincipals(ctx)
	if err != nil {
		return unlisted(err)
	}
	enabled := map[int64]bool{}
	for _, p := range principals {
		enabled[p.ID] = p.DisabledAt == nil
	}
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	at, usable := now(), 0
	for _, k := range keys {
		if k.Usable(at) && enabled[k.PrincipalID] {
			usable++
		}
	}
	if usable == 0 {
		return failure("no API key is usable: there is none that is neither revoked nor expired "+
			"and belongs to an enabled principal",
			fmt.Sprintf("run %q, after %q if there is no principal yet; %q enables a disabled principal again",
				names.Binary+" server key create <principal> --name <name>",
				names.Binary+" server principal add <name> --admin",
				names.Binary+" server principal enable <name>"))
	}
	return ok(fmt.Sprintf("%d usable API key(s)", usable))
}

func listen(address string) Finding {
	message := names.Binary + " serve listens on " + address
	if api.CheckLoopback(address) != nil {
		message += ", which is not loopback: it needs --allow-non-loopback, with TLS provided by a reverse proxy"
	}
	return ok(message)
}

// serverQueues is what is queued for one project of a server, whose processor
// works it when processing is true.
func serverQueues(st store.Store, p domain.Project, processing bool) delivery {
	backoff := names.Binary + " serve retries with backoff"
	if !processing {
		backoff = "set server.processor to true, so that " + names.Binary + " serve retries with backoff"
	}
	return delivery{
		st: st, projectID: p.ID, automatic: processing,
		deliveriesFix: fmt.Sprintf("%s; a webhook delivery can also be retried with "+
			"POST /v1/projects/%s/webhooks/<webhook>/deliveries/<id>/retry, using a key with write access", backoff, p.Slug),
		indexFix: fmt.Sprintf("run %q", names.Binary+" server reindex "+p.Slug),
		waitFix:  "set server.processor to true, so that " + names.Binary + " serve dispatches them",
	}
}
