---
title: Postgres
order: 6
---

# Postgres

ralph keeps a plan in SQLite unless you tell it to use PostgreSQL. With Postgres, several projects can share one
database, and a [hosted server](hosted-server.md) can run on it. You set it up in a shell; Claude Code and the planning
commands then work as before. SQLite stays the default and needs no setting up.

## What you need

- PostgreSQL 16 or later, with a database in `UTF8` encoding.
- The [pgvector](https://github.com/pgvector/pgvector) extension, 0.8 or later, installed on the database server.
- A database user that can create the `ralph` schema, which holds all of ralph's tables. Use the same user for
  `ralph db migrate` and for everything else, or grant the other user access to that schema, its tables and its
  sequences yourself.
- The `vector` extension in the database. `ralph db migrate` installs it when it is missing, if its user may do that.
  Otherwise ask the database administrator to run this in the database first:

  ```sql
  CREATE EXTENSION vector;
  ```

ralph refuses an older server or extension and says which. If an installed extension is too old, the administrator
runs `ALTER EXTENSION vector UPDATE`.

## Settings

| Setting | What it says |
|---|---|
| `storage.driver` | `postgres`. |
| `storage.postgres.url_env` | The name of the environment variable that holds the connection URL, `RALPH_POSTGRES_URL` unless you change it. |
| `storage.postgres.project` | The slug of this checkout's project. |
| `storage.postgres.vector_dimensions` | The embedding lengths to index. With Vertex AI, it must include `embeddings.vertex.dimensions`. |

[Project and storage](../configuration/project-and-storage.md#storage) gives their defaults and allowed values.
`storage.path` and `storage.allow_unsafe_path` concern the SQLite file only.

The connection URL, a `postgres://` URL, is a secret. It goes in the environment variable, never in a settings file.
Put TLS options, such as `sslmode`, in the URL. This reads it without echoing it or keeping it in your shell history:

```sh
read -rs RALPH_POSTGRES_URL && export RALPH_POSTGRES_URL
```

Set it in every environment ralph runs in, including the shell you start Claude Code from. If it is missing, or the
database cannot be used, the command fails; ralph never falls back to SQLite.

## Start a new project

To move a plan you already have, follow [Move an existing plan](#move-an-existing-plan) instead.

In the project's directory, create `.ralph/config.yaml` with:

```yaml
storage:
  driver: postgres
  postgres:
    project: recipes
```

A slug is lowercase letters and digits separated by single dashes. Then prepare the database and set up the project:

```sh
ralph db migrate
ralph init
```

[`ralph init`](../reference/cli/init.md) keeps the config file you wrote, creates the project `recipes` in the database
if it is missing, and creates no database file. Commit the config file: in another clone, set the environment variable
and run `ralph init`.

`ralph init` creates the project the setting names, and on a server `ralph server project create` and the API create
projects. The other commands that work in a project fail when `storage.postgres.project` is unset or names no project
in the database.

## Prepare and upgrade the database

[`ralph db migrate`](../reference/cli/db.md#ralph-db-migrate) creates the schema, installs the extension when it is
missing, applies schema changes and builds the vector indexes. Add `--dry-run` to see what it would do. Running it
again changes nothing.

No other command changes the schema. Run `ralph db migrate`:

- once for a new database;
- after [updating ralph](updating.md), when a command says that the database schema is behind;
- after changing `storage.postgres.vector_dimensions`.

A ralph that is older than the database's schema refuses to use it, so update ralph on every machine that uses the
database.

`ralph db migrate` takes the settings of the project you run it in, when you run it inside one. The indexes belong to
the whole database: it creates one for each listed length and drops ralph's indexes for other lengths. When projects
share a database, give them the same list, holding every length any of them uses. Stop loops and other work first:
writes wait while the database changes, and fail if that takes more than a few seconds.

## Several projects in one database

Give each project's checkouts its own `storage.postgres.project`. Projects share the database's tables, and each has
its own plan and documents. A search looks only at its own project.

Display IDs are numbered across the whole database, so a project sees gaps: a new project's first initiative need not
be `I-1`.

## Move an existing plan

[`ralph db copy`](../reference/cli/db.md#ralph-db-copy) copies a whole SQLite database into Postgres, keeping IDs and
times. It reads the database that `storage.path` names, whatever `storage.driver` says, and does not change its data.
The target must be migrated and hold no project or other data. So a database takes one copy: you cannot merge a second
SQLite database into it.

1. Deliver what is still queued, because events and their deliveries are not copied:

   ```sh
   ralph process --once
   ralph process status
   ```

2. Stop everything that writes to the SQLite database: loops, `ralph process`, `ralph serve` and Claude Code sessions.
   What they write during the copy is not carried. The copy is refused while a loop holds the lock.
3. [Set the connection URL](#settings). In the project's directory, leaving `storage.driver` alone for now, prepare the
   database and check the copy:

   ```sh
   RALPH_STORAGE__DRIVER=postgres ralph db migrate
   ralph db copy --dry-run
   ```

4. Copy:

   ```sh
   ralph db copy
   ```

   The copy is verified before it is committed. If anything differs or fails, nothing is copied. The report names each
   project's slug.
5. Add the settings to `.ralph/config.yaml`, with the slug from the report:

   ```yaml
   storage:
     driver: postgres
     postgres:
       project: recipes
   ```

6. Rebuild the search index, which is not copied:

   ```sh
   ralph index --rebuild
   ```

Also left behind are unfinished card jobs, a server's claims on milestones and the sync base of
[shared plan files](../systems/plan-sharing.md).

The SQLite file stays where it was. It receives none of your later changes, and there is no copy from Postgres back to
SQLite.

### A server's database

Stop `ralph serve` first, and run these from a directory that is not inside a ralph project, so that no project's
settings apply. `SERVER_CONFIG` names the [server's settings file](hosted-server.md#choose-the-database), which still
holds the `storage.path` of the SQLite database:

```sh
RALPH_STORAGE__DRIVER=postgres ralph db migrate --config "$SERVER_CONFIG"
ralph db copy --config "$SERVER_CONFIG"
```

Then add `driver: postgres` under `storage` in that file, rebuild the index and start the server:

```sh
ralph server reindex --all --config "$SERVER_CONFIG"
ralph serve --config "$SERVER_CONFIG"
```

Principals, keys and grants are copied. Do not create any in the Postgres database before the copy.

## Run a server on Postgres

`ralph serve` and the `ralph server` commands read no project config file. They take `storage.driver` and
`storage.postgres.url_env` from your user config file, the `--config` file and `RALPH_*` environment variables, and the
connection URL from the variable that `url_env` names, in their own environment. The server serves every project in
the database, so it uses neither `storage.postgres.project` nor `storage.path`.

They never migrate the database. Run `ralph db migrate` with the server's settings before the first start, and after an
update that asks for it. [Choose the database](hosted-server.md#choose-the-database) shows the commands.

A server may share its database with local checkouts. It then also does the queued work of their projects, with the
server's settings and environment, unless you start it with `--no-processor`.

## One place drives the loop

The loop's lock is a file in the checkout's `.ralph` directory. It does not stop a loop in another checkout or on
another machine, even for the same project. Drive a project's loop from one checkout on one machine, or agree who runs
it. Sharing the database directly suits one machine, a hosted server, or people who coordinate. To work from several
machines, connect each clone to a [hosted server](hosted-server.md) with [`ralph connect`](../reference/cli/connect.md):
a loop then claims its milestone on the server, which refuses a second clone.

## How it differs from SQLite

- **Search by meaning is approximate** for the lengths in `storage.postgres.vector_dimensions`, which are indexed.
  Embeddings of other lengths are compared one by one, which gives exact results and gets slower as the plan grows.
  After changing the embedding provider or model, run `ralph index` as usual (on a server,
  `ralph server reindex --all`), and if the new vectors' length differs, list it and run `ralph db migrate`.
- **Vertex AI needs its length listed.** With `embeddings.provider: vertex`, ralph refuses settings whose
  `embeddings.vertex.dimensions` is not in `storage.postgres.vector_dimensions`, which takes lengths up to 2000:

  ```text
  embeddings.vertex.dimensions: <n> is not listed in storage.postgres.vector_dimensions; add it there and run `ralph db migrate` (the Postgres store indexes at most 2000)
  ```

  See [the Postgres store](../configuration/search-and-embeddings.md#the-postgres-store).
- **Keyword search** ranks as with SQLite, with two differences: accents are not folded, so `cafe` does not find
  `café`, and the English stemmer is a newer revision.
- **NUL characters and invalid UTF-8 are refused**, though SQLite stores them. ralph strips and changes nothing: the
  write fails. `ralph db copy` fails too and names the row; correct that item while the plan is still in SQLite, then
  copy again.
- **Writes queue.** Changes to plans run one at a time in the database, across all its projects. One that waits more
  than a few seconds fails as busy; try it again.

## Backups

Backing up is the database's job: use your Postgres server's backup tools. ralph makes no copy before `ralph db
migrate`, so take a backup before you upgrade. A checkout's settings and loop transcripts are files, not part of the
database; see [look after your data](../journeys/look-after-your-data.md).

## Run the tests

In a checkout of ralph's source, with Docker, `scripts/test-postgres.sh` starts a container, or reuses the one it
started before, and prints its connection URL:

```sh
RALPH_TEST_POSTGRES_URL=$(scripts/test-postgres.sh) RALPH_TEST_REQUIRE_POSTGRES=1 go test ./...
```

Without `RALPH_TEST_POSTGRES_URL` the Postgres tests are skipped; with `RALPH_TEST_REQUIRE_POSTGRES=1` they fail
instead. [Testing](../../testing.md#postgresql-tests) says more, including how to use a server of your own. Remove the
container with `docker rm -f ralph-test-postgres`.
