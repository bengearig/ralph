package application_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/api"
	"github.com/bengearig/ralph/internal/apikey"
	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/cards"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/issuetracker"
	trackerfake "github.com/bengearig/ralph/internal/issuetracker/fake"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/plansync"
	_ "github.com/bengearig/ralph/internal/pr/github" // registers the provider of pull request links
	"github.com/bengearig/ralph/internal/remote"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
	"github.com/bengearig/ralph/internal/taskmanager"
	cardfake "github.com/bengearig/ralph/internal/taskmanager/fake"
	"github.com/bengearig/ralph/internal/version"
	"github.com/bengearig/ralph/internal/webhook"
)

const (
	localAdapter  = "local"
	remoteAdapter = "remote"

	// storeID is the identifier both stores have, so that what names it agrees.
	storeID = "contract"
)

var build = version.Info{Version: "v1.2.3"}

// busyStore fails a read as a database another process is writing to would.
type busyStore struct {
	store.Store
	busy *bool
}

func (s busyStore) ListImports(ctx context.Context, projectID int64, statuses []domain.ImportStatus) ([]domain.Import, error) {
	if *s.busy {
		return nil, store.ErrBusy
	}
	return s.Store.ListImports(ctx, projectID, statuses)
}

// adapter is one project reached one way, with every call recorded.
type adapter struct {
	app, implicit application.Application
	cards         application.CardOperations
	plan          application.PlanExport
	claims        application.Claims
	// otherClaims is a second run's.
	otherClaims application.Claims
}

// world is one store and what reaches it.
type world struct {
	t    *testing.T
	name string
	st   *sqlite.Store
	rec  *recorder

	cfg      *config.Config
	factory  *appservice.Factory
	tracker  *trackerfake.Tracker
	provider *cardfake.Provider
	sender   *webhook.Sender
	env      map[string]string
	busy     bool
	// scope is the loop session of the adapters made after it is set.
	scope *service.LoopScope

	// alpha is the project under test and beta a second one in the same store.
	alpha, beta domain.Project

	server *httptest.Server
	key    string
}

func newWorld(t *testing.T, name string, rec *recorder) *world {
	t.Helper()
	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "ralph.db"), sqlite.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := st.SetMetaIfAbsent(t.Context(), store.StoreIDMetaKey, storeID); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load(config.Sources{Environ: []string{"RALPH_EMBEDDINGS__PROVIDER=none"}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := loaded.Config
	cfg.TaskManager.Provider = config.TaskManagerJira
	cfg.TaskManager.CardKinds = []string{
		string(domain.KindInitiative), string(domain.KindMilestone), string(domain.KindTask),
	}
	cfg.TaskManager.Jira.CanceledStatus = "Canceled"

	w := &world{
		t: t, name: name, st: st, rec: rec, cfg: cfg,
		tracker: trackerfake.New(), provider: cardfake.New(), sender: webhook.NewSender(),
		env: map[string]string{},
	}
	w.factory = appservice.NewFactory(busyStore{Store: st, busy: &w.busy}, cfg, nil)
	w.alpha, w.beta = w.newProject("alpha"), w.newProject("beta")
	if name == remoteAdapter {
		w.serve()
	}
	return w
}

func (w *world) newProject(slug string) domain.Project {
	w.t.Helper()
	p := domain.Project{Slug: slug, Name: slug}
	if err := w.st.CreateProject(w.t.Context(), &p); err != nil {
		w.t.Fatal(err)
	}
	return p
}

func (w *world) lookup(name string) (string, bool) {
	v, ok := w.env[name]
	return v, ok
}

// serve starts the API over the world's store, with a key that may do anything
// in both projects.
func (w *world) serve() {
	t := w.t
	t.Helper()
	p := domain.Principal{Name: "contract", Kind: domain.PrincipalAPIKey, Admin: true}
	if err := w.st.CreatePrincipal(t.Context(), &p); err != nil {
		t.Fatal(err)
	}
	key, prefix, hash, err := apikey.Generate(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	w.key = key
	k := domain.APIKey{PrincipalID: p.ID, Name: "contract", Prefix: prefix, Hash: hash}
	if err := w.st.CreateAPIKey(t.Context(), &k); err != nil {
		t.Fatal(err)
	}
	for _, project := range []domain.Project{w.alpha, w.beta} {
		g := domain.Grant{PrincipalID: p.ID, ProjectID: project.ID, Role: domain.RoleWrite}
		if err := w.st.SetGrant(t.Context(), &g); err != nil {
			t.Fatal(err)
		}
	}
	handler := api.New(api.Options{
		Identity: w.st, Projects: w.st, Administration: w.st, Services: w.factory,
		MaxBodyBytes: w.cfg.Server.MaxBodyBytes, Version: build, Sender: w.sender,
		Env:     w.lookup,
		Tracker: func() (issuetracker.Tracker, error) { return w.tracker, nil },
	})
	w.server = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(rw, r)
		// Before the answer is complete, so that the first poll finds the job done.
		if r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/card-jobs/") {
			for _, project := range []domain.Project{w.alpha, w.beta} {
				w.runCardJobs(context.WithoutCancel(r.Context()), project)
			}
		}
	}))
	t.Cleanup(w.server.Close)
}

// local is the service of a project as a command in its checkout builds it.
func (w *world) service(project domain.Project, opts ...func(*service.Options)) *service.Service {
	w.t.Helper()
	o := appservice.Options(w.cfg, nil)
	o.ProjectID = project.ID
	o.Index = w.factory.Index()
	o.LoopScope = w.scope
	for _, f := range opts {
		f(&o)
	}
	svc, err := service.New(busyStore{Store: w.st, busy: &w.busy}, o)
	if err != nil {
		w.t.Fatal(err)
	}
	return svc
}

func (w *world) cardEngine(svc *service.Service) (*cards.Engine, error) {
	return cards.NewEngine(cards.Engine{
		Store: w.st, Source: svc, ProviderName: w.cfg.TaskManager.Provider, Config: w.cfg.TaskManager,
		Provider: func() (taskmanager.Provider, error) { return w.provider, nil },
	})
}

// cardOperations is the card work of a local database.
type cardOperations struct {
	w   *world
	svc *service.Service
}

func (c cardOperations) SyncCards(ctx context.Context, o cards.SyncOptions) (cards.SyncReport, error) {
	engine, err := c.w.cardEngine(c.svc)
	if err != nil {
		return cards.SyncReport{}, err
	}
	return (&cards.Syncer{Engine: engine, Lister: c.svc}).Sync(ctx, o)
}

func (c cardOperations) ReconcileCards(ctx context.Context, o cards.ReconcileOptions) (cards.ReconcileReport, error) {
	engine, err := c.w.cardEngine(c.svc)
	if err != nil {
		return cards.ReconcileReport{}, err
	}
	return (&cards.Reconciler{Engine: engine, Finder: c.svc, Elsewhere: c.svc.InAnotherProject}).Reconcile(ctx, o)
}

func (c cardOperations) ListCardRecords(ctx context.Context, kind domain.Kind) ([]service.CardRecordView, error) {
	return c.svc.ListCardRecords(ctx, kind)
}

// runCardJobs does the queued card jobs, as the server's processor does.
func (w *world) runCardJobs(ctx context.Context, project domain.Project) {
	for {
		job, ok, err := w.st.ClaimCardJob(ctx, project.ID, time.Now().UTC(), time.Minute)
		if err != nil {
			w.t.Error(err)
		}
		if err != nil || !ok {
			return
		}
		svc, err := w.factory.Service(project.ID, domain.Principal{})
		if err != nil {
			w.t.Error(err)
			return
		}
		ops := cardOperations{w, svc}
		var report any
		var failed int
		var made bool
		switch job.Kind {
		case taskmanager.JobSync:
			var r cards.SyncReport
			r, err = ops.SyncCards(ctx, cards.SyncOptions{
				InitiativeID: job.Params.InitiativeID, IncludeArchived: job.Params.IncludeArchived,
				IncludeInSync: job.Params.IncludeInSync,
			})
			report, failed, made = r, r.Failed, r.Items != nil
		case taskmanager.JobReconcile:
			o := cards.ReconcileOptions{Apply: job.Params.Apply}
			if job.Params.CreatedAfter != "" {
				if o.CreatedAfter, err = time.Parse(time.DateOnly, job.Params.CreatedAfter); err != nil {
					w.t.Error(err)
				}
			}
			var r cards.ReconcileReport
			r, err = ops.ReconcileCards(ctx, o)
			report, failed, made = r, r.Failed, r.Items != nil
		}
		job.State, job.FinishedAt = taskmanager.JobDone, time.Now().UTC()
		if made {
			if job.Report, err = json.Marshal(report); err != nil {
				w.t.Error(err)
			}
		}
		if err != nil || failed > 0 {
			job.State = taskmanager.JobFailed
			if err != nil {
				job.Error = err.Error()
			}
		}
		if err := w.st.FinishCardJob(ctx, job); err != nil {
			w.t.Error(err)
			return
		}
	}
}

// planExport is the plan export of a local database.
type planExport struct {
	w       *world
	project domain.Project
}

func (p planExport) PlanFiles(ctx context.Context, taken map[string]bool) (planfile.Plan, error) {
	return plansync.Files(ctx, p.w.st, p.project.ID, nil, taken)
}

func (w *world) client(project domain.Project) *remote.Client {
	w.t.Helper()
	c, err := remote.New(remote.Options{
		URL: w.server.URL, Project: project.Slug, Key: w.key, Version: build,
		LoopScope: w.scope, PollInterval: time.Millisecond,
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return c
}

// open returns the project's adapter of the world's kind.
func (w *world) open(project domain.Project) adapter {
	w.t.Helper()
	var a adapter
	var app, implicit application.Application
	var cardOps application.CardOperations
	var plan application.PlanExport
	if w.name == localAdapter {
		cfg := *w.cfg
		cfg.Storage.Path = ""
		dir := w.t.TempDir()
		// The guard reads the lock that the claims take.
		svc := w.service(project, func(o *service.Options) {
			o.LoopGuard = service.WithoutStore(looplock.NewGuard(config.LoopLockPath(dir, &cfg)))
		})
		app, implicit = svc, svc.WithImplicit()
		cardOps, plan = cardOperations{w, svc}, planExport{w, project}
		a.claims, a.otherClaims = application.NewLockFile(dir, &cfg), application.NewLockFile(dir, &cfg)
	} else {
		c := w.client(project)
		app, implicit, cardOps, plan = c, c.WithImplicit(), c, c
		a.claims, a.otherClaims = c.Claims("first", "host-1"), c.Claims("second", "host-2")
	}
	a.app = recordedApplication{app, w.rec}
	a.implicit = recordedApplication{implicit, w.rec}
	a.cards = recordedCards{cardOps, w.rec}
	a.plan = recordedPlan{plan, w.rec}
	a.claims = recordedClaims{a.claims, w.rec}
	a.otherClaims = recordedClaims{a.otherClaims, w.rec}
	return a
}
