package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/fscheck"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/postgres"
	"github.com/bengearig/ralph/internal/store/sqlite"
	"github.com/bengearig/ralph/internal/storecheck"
	"github.com/bengearig/ralph/internal/storeopen"
)

const (
	checkDatabasePath    = "database.path"
	checkDatabaseSchema  = "database.schema"
	checkDatabaseProject = "database.project"
	checkDatabaseStoreID = "database.store-id"
)

// Each check that may reach a server has this deadline.
const networkTimeout = 10 * time.Second

// sqliteAdvice words who creates and migrates a SQLite database.
type sqliteAdvice struct {
	// missing and foreign fix a database that is not there or is not ralph's.
	missing, foreign string
	// migrator says who migrates an older one, and migrate has it do so.
	migrator, migrate string
}

func checkoutAdvice() sqliteAdvice {
	return sqliteAdvice{
		missing: fmt.Sprintf("run %q", names.Binary+" init"),
		foreign: fmt.Sprintf("set storage.path to this project's database, or move the file aside and run %q",
			names.Binary+" init"),
		migrator: "the next command",
		migrate:  fmt.Sprintf("run %q", names.Binary+" status"),
	}
}

// database holds what the database checks found, for the checks after them.
type database struct {
	dir    string
	cfg    *config.Config
	opts   storeopen.Options
	advice sqliteAdvice

	pathUsable bool
	// st is nil until the schema check finds a database it can read.
	st            store.Store
	closeStore    func() error
	projectUsable bool
	// projectID is zero while the database holds no project.
	projectID  int64
	baseBranch string
}

func (d *database) close() error {
	if d.closeStore == nil {
		return nil
	}
	return d.closeStore()
}

func (d *database) postgres() bool { return d.cfg.Storage.Driver == config.StorageDriverPostgres }

func (d *database) path(context.Context) Finding {
	err := storeopen.Check(d.opts)
	switch {
	case errors.Is(err, fscheck.ErrUnsafeFileSystem):
		return failure(err.Error(), "set storage.path to a path on a local disk, "+
			"or set storage.allow_unsafe_path to true at your own risk")
	case err != nil:
		return failure(err.Error(), "set the environment variable that storage.postgres.url_env names to the connection URL")
	}
	d.pathUsable = true
	return ok(storeopen.Location(d.opts))
}

func (d *database) schema(ctx context.Context) Finding {
	if !d.pathUsable {
		return needs(checkDatabasePath)
	}
	if d.postgres() {
		return d.postgresSchema(ctx)
	}
	return d.sqliteSchema(ctx)
}

func upgradeFix() string {
	return fmt.Sprintf("upgrade %s, for example with %q", names.Binary, names.Binary+" update")
}

func (d *database) sqliteSchema(ctx context.Context) Finding {
	path := config.StoragePath(d.opts.BaseDir, d.cfg)
	st, schema, err := sqlite.OpenReadOnly(ctx, path, d.opts.SQLite...)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return failure(fmt.Sprintf("database %s does not exist", path), d.advice.missing)
	case errors.Is(err, sqlite.ErrNotRalph):
		return failure(err.Error(), d.advice.foreign)
	case err != nil:
		return failure(err.Error(), "resolve the problem the message names")
	case schema.Found > schema.Supported:
		return failure(fmt.Sprintf("database schema version %d is newer than this build supports (%d)",
			schema.Found, schema.Supported), upgradeFix())
	case schema.Found < schema.Supported:
		// A database without any migration has nothing to back up.
		migrates := d.advice.migrator + " migrates it"
		if schema.Found > 0 {
			migrates += " after writing a backup"
		}
		return warning(fmt.Sprintf("database schema version %d is behind this build (%d); %s", schema.Found, schema.Supported, migrates),
			d.advice.migrate)
	}
	d.st, d.closeStore = st, st.Close
	return ok(fmt.Sprintf("schema version %d is current", schema.Found))
}

func (d *database) postgresSchema(ctx context.Context) Finding {
	url, err := storeopen.PostgresURL(d.opts)
	if err != nil {
		return failure(err.Error(), "set the environment variable that storage.postgres.url_env names to the connection URL")
	}
	migrate := fmt.Sprintf("run %q", names.Binary+" db migrate")
	ctx, cancel := context.WithTimeout(ctx, networkTimeout)
	defer cancel()
	st, err := postgres.Open(ctx, url, d.opts.Postgres...)
	switch {
	case errors.Is(err, postgres.ErrSchemaBehind):
		return failure(err.Error(), migrate)
	case errors.Is(err, postgres.ErrSchemaNewer):
		return failure(err.Error(), upgradeFix())
	case err != nil:
		message := err.Error()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			message = fmt.Sprintf("the PostgreSQL server did not answer within %s", networkTimeout)
		}
		return failure(message, fmt.Sprintf("resolve what the message says; the server is the one in the connection URL in %s",
			d.cfg.Storage.Postgres.URLEnv))
	}
	d.st, d.closeStore = st, st.Close

	changes, err := postgres.Upgrade(ctx, url, d.cfg.Storage.Postgres.VectorDimensions, true, d.opts.Postgres...)
	if err != nil {
		return warning("cannot compare the vector indexes with storage.postgres.vector_dimensions: "+err.Error(),
			fmt.Sprintf("run %q", names.Binary+" db migrate --dry-run"))
	}
	var pending []string
	for _, name := range changes.Created {
		pending = append(pending, "create "+name)
	}
	for _, name := range changes.Dropped {
		pending = append(pending, "drop "+name)
	}
	if len(pending) > 0 {
		return warning("the vector indexes differ from storage.postgres.vector_dimensions; pending: "+
			strings.Join(pending, ", "), migrate)
	}
	return ok("schema is current")
}

// project mirrors how a command selects its project, creating nothing.
func (d *database) project(ctx context.Context) Finding {
	if d.st == nil {
		return needs(checkDatabaseSchema)
	}
	ctx, cancel := context.WithTimeout(ctx, networkTimeout)
	defer cancel()
	var found store.ImplicitProject
	if d.postgres() {
		slug := d.cfg.Storage.Postgres.Project
		if slug == "" {
			return failure("storage.postgres.project: not set", "set storage.postgres.project to the slug of this checkout's project")
		}
		p, err := store.ProjectBySlug(ctx, d.st, slug)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return failure("storage.postgres.project: "+err.Error(),
				fmt.Sprintf("correct the setting, or run %q to create what is missing", names.Binary+" init"))
		case err != nil:
			return failure(err.Error(), "resolve the problem the message names")
		}
		found = p
	} else {
		p, exists, err := store.FindImplicitProject(ctx, d.st)
		switch {
		case errors.Is(err, store.ErrConflict):
			return failure(err.Error(), "set storage.path to a database that holds only this checkout's project")
		case err != nil:
			return failure(err.Error(), "resolve the problem the message names")
		case !exists:
			// The base branch a new project gets.
			d.projectUsable, d.baseBranch = true, "main"
			return warning("the database holds no project yet; the next command creates one",
				fmt.Sprintf("run %q", names.Binary+" init"))
		}
		found = p
	}
	d.projectUsable, d.projectID, d.baseBranch = true, found.Project.ID, found.Repository.BaseBranch
	// The checks that read the project still apply to an archived one.
	if err := service.ProjectWritable(found.Project); err != nil {
		return failure(err.Error(), fmt.Sprintf("have an admin run %q",
			names.Binary+" server project unarchive "+found.Project.Slug))
	}
	return ok("project " + found.Project.Slug)
}

// storeID compares as storecheck.Verify does, which writes a missing record.
func (d *database) storeID(ctx context.Context) Finding {
	if d.st == nil {
		return needs(checkDatabaseSchema)
	}
	ctx, cancel := context.WithTimeout(ctx, networkTimeout)
	defer cancel()
	stateDir := filepath.Join(d.dir, names.ProjectDir)
	record := storecheck.Path(stateDir)
	id, err := store.StoreID(ctx, d.st)
	switch {
	case errors.Is(err, store.ErrNotFound):
		last := recordedStore(record)
		if last == "" {
			return ok("the database has no identifier yet")
		}
		// A command would generate an identifier, which Verify then refuses.
		return failure(fmt.Sprintf("this checkout last used store %s, recorded in %s, but %s has no identifier",
			last, record, storeopen.Location(d.opts)), storeChangedFix(record, last))
	case err != nil:
		return failure(err.Error(), "resolve the problem the message names")
	}
	last := recordedStore(record)
	if last == "" {
		return ok("this checkout has no record of a store yet")
	}
	if last != strings.TrimSpace(id) {
		return failure(storecheck.Changed(stateDir, last, storeopen.Location(d.opts), id).Error(), storeChangedFix(record, last))
	}
	return ok(fmt.Sprintf("store %s is the one this checkout last used", last))
}

// recordedStore is empty for a record that Verify would write.
func recordedStore(record string) string {
	data, err := os.ReadFile(record)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func storeChangedFix(record, last string) string {
	return fmt.Sprintf("if the change is intended, delete %s; otherwise point the storage settings back at store %s", record, last)
}
