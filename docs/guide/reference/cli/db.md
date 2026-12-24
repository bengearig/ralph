---
title: ralph db
order: 4
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph db

The [global flags](README.md#global-flags) apply here too.

Administer a Postgres database

```text
ralph db [flags]
```

Subcommands:

- [ralph db copy](#ralph-db-copy): Copy the SQLite database into Postgres
- [ralph db migrate](#ralph-db-migrate): Create or upgrade the Postgres database

## ralph db copy

Copy the SQLite database into Postgres

```text
ralph db copy [flags]
```

Copy the whole SQLite database at storage.path into the Postgres database whose URL is in the variable
that storage.postgres.url_env names, whatever storage.driver says. Every project is copied with its slug,
and IDs, stable IDs and times are kept.

The Postgres database must be migrated (run "ralph db migrate" with storage.driver postgres) and hold
no project or other data. The copy is verified before it is committed, and nothing is copied if anything
differs. The SQLite database is not changed, beyond the upgrade that opening it can apply, and no
configuration is edited. Events, delivery state, the plan sync base, the search index, milestone claims
and unfinished card jobs are left behind.

When the source is a server's database, stop "ralph serve" first: writes made during the copy are not
carried. The copy is refused while a loop holds the lock. Inside a project, its settings apply.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--dry-run` |  | bool | `false` | read and check both databases, then print the report without writing |

## ralph db migrate

Create or upgrade the Postgres database

```text
ralph db migrate [flags]
```

Create or upgrade the Postgres database that the settings select: install the vector extension when it
is missing, apply the pending schema migrations, create a vector index for each length in
storage.postgres.vector_dimensions and drop ralph's indexes for lengths no longer listed. Running
it again changes nothing. Writes wait while the database is being changed, and fail if that takes
more than a few seconds.

storage.driver must be postgres; a SQLite database is upgraded when ralph opens it. No project is
needed; inside one, its settings apply.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--dry-run` |  | bool | `false` | report what would change without changing anything |
