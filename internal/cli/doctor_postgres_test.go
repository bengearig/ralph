package cli

import (
	"slices"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/store/postgres"
	"github.com/bengearig/ralph/internal/store/postgres/postgrestest"
)

const doctorStateQuery = `SELECT concat_ws('|', 'migration', version, name) FROM ralph.schema_migrations
	UNION ALL SELECT concat_ws('|', 'project', id, slug, name, updated_at) FROM ralph.projects
	UNION ALL SELECT concat_ws('|', 'repository', id, project_id, name, base_branch, is_primary) FROM ralph.repositories
	UNION ALL SELECT concat_ws('|', 'meta', key, value) FROM ralph.store_meta
	UNION ALL SELECT concat_ws('|', 'index', indexname) FROM pg_indexes WHERE schemaname = 'ralph'
	ORDER BY 1`

func TestDoctorPostgres(t *testing.T) {
	t.Parallel()
	db := postgrestest.Database(t)
	checkout := func(slug string) *planEnv {
		t.Helper()
		e := newPostgresCheckout(t, db, slug)
		e.rt.PostgresOptions = []postgres.Option{postgres.WithMaxConns(postgrestest.MaxConns)}
		initRepo(t, e.rt.WorkDir)
		return e
	}
	expect := func(e *planEnv, wants map[string]expected) {
		t.Helper()
		before := postgrestest.Strings(t, db, doctorStateQuery)
		doctorExpect(e, wants)
		if after := postgrestest.Strings(t, db, doctorStateQuery); !slices.Equal(after, before) {
			t.Errorf("the database changed from %q to %q", before, after)
		}
		out, _ := e.run("doctor", "--json")
		noSecrets(t, db, out, e.errOut.String())
	}
	unusable := func(schema expected) map[string]expected {
		return map[string]expected{
			"database.path":       want(doctorOK),
			"database.schema":     schema,
			"database.project":    want(doctorSkipped, "needs database.schema"),
			"database.store-id":   want(doctorSkipped, "needs database.schema"),
			"git.base-branch":     want(doctorSkipped, "needs database.project"),
			"delivery.deliveries": want(doctorSkipped, "needs database.project"),
			"delivery.index":      want(doctorSkipped, "needs database.project"),
			"delivery.events":     want(doctorSkipped, "needs database.project"),
		}
	}

	alpha := checkout("alpha")
	alpha.mustRun("db", "migrate")
	alpha.mustRun("init", "--no-harness")
	alpha.mustRun("status")
	expect(alpha, map[string]expected{
		"database.path":     want(doctorOK, "the Postgres database"),
		"database.schema":   want(doctorOK, "schema is current"),
		"database.project":  want(doctorOK, "project alpha"),
		"database.store-id": want(doctorOK, "last used"),
		"git.base-branch":   want(doctorOK, "level with origin/main"),

		"delivery.deliveries": want(doctorOK, "0 queued"),
		"delivery.index":      want(doctorOK, "0 queued"),
		"delivery.events":     want(doctorOK, "0 event(s)"),
	})

	dimensions := config.EnvVar("storage.postgres.vector_dimensions") + "="
	environ := alpha.rt.Environ
	alpha.rt.Environ = append(slices.Clone(environ), dimensions+"3")
	expect(alpha, map[string]expected{
		"database.schema": want(doctorWarning, "create chunks_embedding_hnsw_3", "drop chunks_embedding_hnsw_768",
			`"ralph db migrate"`),
		"database.project": want(doctorOK),
		"git.base-branch":  want(doctorOK),
	})
	alpha.rt.Environ = environ

	for slug, project := range map[string]expected{
		"beta": want(doctorFailure, "storage.postgres.project", `"beta"`, "ralph init"),
		"":     want(doctorFailure, "storage.postgres.project: not set"),
	} {
		expect(checkout(slug), map[string]expected{
			"database.schema":   want(doctorOK),
			"database.project":  project,
			"database.store-id": want(doctorOK),
			"git.base-branch":   want(doctorSkipped, "needs database.project"),
		})
	}

	postgrestest.Exec(t, db, `INSERT INTO ralph.schema_migrations (version, name, applied_at) VALUES (9999, 'later', '')`)
	expect(alpha, unusable(want(doctorFailure, "version 9999 is newer than this build supports", "upgrade ralph")))

	postgrestest.Exec(t, db, `DELETE FROM ralph.schema_migrations
		WHERE version = 9999 OR version = (SELECT MAX(version) FROM ralph.schema_migrations WHERE version < 9999)`)
	expect(alpha, unusable(want(doctorFailure, "is behind this build", `"ralph db migrate"`)))
}
