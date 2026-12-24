---
title: ralph db
order: 3
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph db

The [global flags](README.md#global-flags) apply here too.

Administer a Postgres database

```text
ralph db [flags]
```

Subcommands:

- [ralph db migrate](#ralph-db-migrate): Create or upgrade the Postgres database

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
