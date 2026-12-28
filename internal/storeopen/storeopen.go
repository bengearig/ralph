// Package storeopen opens the store that the configuration selects.
package storeopen

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/fscheck"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/postgres"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

// ErrNoServerPath refuses a server's SQLite database without a path: the
// default is a project's.
var ErrNoServerPath = errors.New("no database path: set storage.path in the user config file or a --config file, or set " +
	config.EnvVar("storage.path"))

// NoIdentities refuses a server a store that holds no identities.
func NoIdentities(driver string) error {
	return fmt.Errorf("the %s store holds no principals or API keys, which a server needs", driver)
}

// Options says which store to open and how.
type Options struct {
	Config *config.Config
	// BaseDir is where a relative database path starts: the project directory,
	// or the working directory of a server.
	BaseDir   string
	LookupEnv func(name string) (string, bool)
	SQLite    []sqlite.Option
	Postgres  []postgres.Option
	// DetectFileSystem replaces the detection of the database's file system; nil means the real one.
	DetectFileSystem fscheck.Detector
}

// Open checks the selected store and opens it. The caller closes it.
func Open(ctx context.Context, o Options) (store.Store, error) {
	if err := Check(o); err != nil {
		return nil, err
	}
	if o.Config.Storage.Driver == config.StorageDriverPostgres {
		return openPostgres(ctx, o)
	}
	st, err := sqlite.Open(ctx, config.StoragePath(o.BaseDir, o.Config), o.SQLite...)
	if err != nil {
		return nil, err
	}
	return st, nil
}

func openPostgres(ctx context.Context, o Options) (store.Store, error) {
	url, err := PostgresURL(o)
	if err != nil {
		return nil, err
	}
	st, err := postgres.Open(ctx, url, o.Postgres...)
	if err != nil {
		return nil, err
	}
	return st, nil
}

// Check returns why Open would refuse the selected store, without creating or
// connecting to anything.
func Check(o Options) error {
	switch driver := o.Config.Storage.Driver; driver {
	case config.StorageDriverSQLite:
		return fscheck.CheckWith(config.StoragePath(o.BaseDir, o.Config), o.Config.Storage.AllowUnsafePath, o.DetectFileSystem)
	case config.StorageDriverPostgres:
		_, err := PostgresURL(o)
		return err
	default:
		return fmt.Errorf("storage.driver: %q is not a known driver", driver)
	}
}

// Location names the selected database in messages. It never includes the connection URL.
func Location(o Options) string {
	if o.Config.Storage.Driver == config.StorageDriverPostgres {
		return "the Postgres database"
	}
	return config.StoragePath(o.BaseDir, o.Config)
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// PostgresURL reads the connection URL from the variable that
// storage.postgres.url_env names.
func PostgresURL(o Options) (string, error) {
	name := o.Config.Storage.Postgres.URLEnv
	// The value is not echoed: it may be the URL itself, password and all.
	if !envName.MatchString(name) {
		return "", errors.New("storage.postgres.url_env: not an environment variable name; " +
			"set it to the name of the variable that holds the connection URL")
	}
	url, _ := o.LookupEnv(name)
	if url == "" {
		return "", fmt.Errorf("no Postgres connection URL: set the environment variable %s, named by storage.postgres.url_env", name)
	}
	return url, nil
}
