package doctor

import (
	"context"
	"errors"
	"fmt"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/embed/vertex"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/storeopen"
	"github.com/bengearig/ralph/internal/version"
)

const (
	checkProjectDirectory = "project.directory"
	checkProjectConfig    = "project.config"
	checkGitVersion       = "git.version"
	checkGitRepository    = "git.repository"
	checkGitIdentity      = "git.identity"
)

// Checkout is what the checks of a project's checkout read.
type Checkout struct {
	// ProjectDir finds the project directory; an error wrapping
	// store.ErrNotFound means there is none.
	ProjectDir func() (string, error)
	// LoadConfig loads and validates the configuration of the project in dir.
	LoadConfig func(dir string) (*config.Config, error)
	// StoreOptions is how commands open the store of the project in dir.
	StoreOptions func(dir string, cfg *config.Config) storeopen.Options
	Git          Git
	// LookupEnv reads the environment of the command being run.
	LookupEnv func(string) (string, bool)
	// ConfigDir is the user config directory, which holds the servers approved
	// for a connected clone.
	ConfigDir func() (string, error)
	// BuildVersion is the build a connected clone's server must match. Zero
	// means version.Get.
	BuildVersion version.Info
	// VertexOptions replace how the Vertex check reaches Google; only tests set them.
	VertexOptions []vertex.Option
}

// Run runs the checks of the checkout.
func (c Checkout) Run(ctx context.Context) (Report, error) {
	specs, closeStore := c.specs()
	// Nothing was written, so a failed close loses nothing.
	defer func() { _ = closeStore() }()
	return Run(ctx, specs)
}

// specs returns the checks, which share what they find and so are good for one
// run, and what releases the store they open.
func (c Checkout) specs() ([]Spec, func() error) {
	var (
		dir     string
		cfg     *config.Config
		gitRuns bool
		repo    git.Repo
	)
	db := &database{advice: checkoutAdvice()}
	ready := &readiness{lookupEnv: c.LookupEnv}
	external := &services{lookupEnv: c.LookupEnv, vertexOptions: c.VertexOptions}
	connected := &connection{lookupEnv: c.LookupEnv, configDir: c.ConfigDir, build: c.BuildVersion}
	specs := []Spec{
		{ID: checkProjectDirectory, Run: func(context.Context) Finding {
			found, err := c.ProjectDir()
			switch {
			case errors.Is(err, store.ErrNotFound):
				return failure(err.Error(), fmt.Sprintf("run %q", names.Binary+" init"))
			case err != nil:
				return failure(err.Error(), "name an existing directory with --project-dir")
			}
			dir = found
			return ok(dir)
		}},
		{ID: checkProjectConfig, Needs: []string{checkProjectDirectory}, Run: func(context.Context) Finding {
			loaded, err := c.LoadConfig(dir)
			if err != nil {
				return failure(err.Error(), fmt.Sprintf("edit the file, %s* variable or flag that sets what the message names",
					config.EnvPrefix))
			}
			cfg = loaded
			ready.dir, ready.cfg = dir, cfg
			external.cfg = cfg
			connected.dir, connected.cfg = dir, cfg
			if cfg.Remote.URL == "" {
				db.dir, db.cfg, db.opts = dir, cfg, c.StoreOptions(dir, cfg)
			}
			return ok("configuration loads")
		}},
		{ID: checkGitVersion, Run: func(ctx context.Context) Finding {
			out, err := c.Git(ctx, "", "--version")
			if err != nil {
				return failure(err.Error(), "install git and put it on PATH")
			}
			gitRuns = true
			return gitVersion(out)
		}},
		{ID: checkGitRepository, Needs: []string{checkProjectDirectory}, Run: func(ctx context.Context) Finding {
			// An old git still answers, so only one that does not run skips this.
			if !gitRuns {
				return needs(checkGitVersion)
			}
			r, err := git.Open(ctx, dir)
			switch {
			case errors.Is(err, git.ErrNotGitRepo):
				return failure(dir+" is not in a git work tree", fmt.Sprintf("run \"git init\" in %s", dir))
			case err != nil:
				return failure(err.Error(), "resolve the problem git reports")
			}
			repo = r
			return ok("work tree " + repo.Dir)
		}},
		{ID: checkGitIdentity, Needs: []string{checkGitRepository}, Run: func(ctx context.Context) Finding {
			if _, err := c.Git(ctx, repo.Dir, "var", "GIT_COMMITTER_IDENT"); err != nil {
				return failure("git cannot tell who commits: "+fatalLine(err.Error()),
					`set user.name and user.email, for example with "git config --global user.name <name>" and "git config --global user.email <email>"`)
			}
			return ok("git has a committer identity")
		}},
	}
	// either is a check that a connected clone makes another way.
	either := func(id string, own, served func(context.Context) Finding, needs ...string) Spec {
		return Spec{ID: id, Needs: append([]string{checkProjectConfig}, needs...), Run: func(ctx context.Context) Finding {
			if cfg.Remote.URL != "" {
				return served(ctx)
			}
			return own(ctx)
		}}
	}
	// local is a check that only a checkout with a database of its own has.
	local := func(id string, run func(context.Context) Finding, needs ...string) Spec {
		return either(id, run, func(context.Context) Finding {
			return skipped("remote.url is set: the server holds the plan")
		}, needs...)
	}
	// hosted is a check that only a connected clone has.
	hosted := func(id string, run func(context.Context) Finding) Spec {
		return either(id, func(context.Context) Finding {
			return skipped("remote.url is not set: the plan is in this checkout's database")
		}, run)
	}
	// configured is a check of both a checkout and a connected clone.
	configured := func(id string, run func(context.Context) Finding) Spec {
		return Spec{ID: id, Needs: []string{checkProjectConfig}, Run: run}
	}
	// owned is a service that a connected clone leaves to its server.
	owned := func(id string, run func(context.Context) Finding) Spec {
		return Spec{ID: id, Needs: []string{checkProjectConfig}, Run: func(ctx context.Context) Finding {
			if cfg.Remote.URL != "" {
				return skipped("remote.url is set: the server uses this service, not the clone")
			}
			return run(ctx)
		}}
	}
	// queued is a check of the queues of the checkout's project.
	queued := func(id string, check func(delivery, context.Context) Finding, served func(context.Context) Finding) Spec {
		return either(id, func(ctx context.Context) Finding {
			if !db.projectUsable {
				return needs(checkDatabaseProject)
			}
			once := names.Binary + " process --once"
			retry := fmt.Sprintf("run %q", once+" --retry-now")
			return check(delivery{
				st: db.st, projectID: db.projectID, automatic: cfg.Processor.Auto,
				deliveriesFix: retry, indexFix: retry, waitFix: fmt.Sprintf("run %q", once),
			}, ctx)
		}, served)
	}
	unshown := func(context.Context) Finding {
		return skipped("remote.url is set: the server holds this queue, which the client cannot read")
	}
	return append(specs,
		local(checkDatabasePath, db.path),
		local(checkDatabaseSchema, db.schema),
		local(checkDatabaseProject, db.project),
		local(checkDatabaseStoreID, db.storeID),
		hosted(checkServerAPIKey, connected.apiKey),
		hosted(checkServer, connected.server),
		hosted(checkServerRepository, func(ctx context.Context) Finding { return connected.matchRepository(ctx, repo) }),
		either(checkBaseBranch, func(ctx context.Context) Finding {
			if !db.projectUsable {
				return needs(checkDatabaseProject)
			}
			return baseBranch(ctx, repo, cfg.Git, db.baseBranch)
		}, func(ctx context.Context) Finding {
			if connected.repository == nil {
				return needs(checkServerRepository)
			}
			return baseBranch(ctx, repo, cfg.Git, connected.repository.BaseBranch)
		}, checkGitRepository),
		hosted(checkServerUnreported, connected.unreported),
		configured(checkLoopHarness, ready.harness),
		configured(checkLoopIntegration, ready.integrationFiles),
		configured(checkLoopMCP, ready.mcp),
		configured(checkLoopGitignore, ready.gitignore),
		configured(checkServicesPR, external.pullRequest),
		owned(checkServicesIssueTracker, external.issueTracker),
		owned(checkServicesTaskManager, external.taskManager),
		local(checkServicesWebhooks, func(ctx context.Context) Finding {
			if !db.projectUsable {
				return needs(checkDatabaseProject)
			}
			return external.webhooks(ctx, db.st, db.projectID)
		}),
		owned(checkServicesEmbeddings, external.embeddings),
		queued(checkDeliveryDeliveries, delivery.deliveries, connected.deliveries),
		queued(checkDeliveryIndex, delivery.index, unshown),
		queued(checkDeliveryEvents, delivery.events, unshown),
	), db.close
}
