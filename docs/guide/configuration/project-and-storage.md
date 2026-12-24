---
title: Project and storage
order: 1
---

# Project and storage

What your project is called, and where its database and plan files are.

## Project

| Key | Default | Meaning |
|---|---|---|
| `project.name` | `""` | Any text. Empty means the name of the project directory. |

The name is recorded when the database is first created, and changing the setting later does not rename what is
recorded. The loop's prompt uses the current setting.

## Storage

| Key | Default | Meaning |
|---|---|---|
| `storage.driver` | `sqlite` | `sqlite` or `postgres`. Use `sqlite`: keeping the plan in [Postgres](../operating/postgres.md) is planned and not available yet. |
| `storage.path` | `""` | The database file. Empty means `ralph.db` in the project's `.ralph` directory. A relative path is taken from the project directory. [`ralph serve`](../reference/cli/serve.md) and [`ralph server`](../reference/cli/server.md) have no default and take a relative path from the working directory. |
| `storage.allow_unsafe_path` | `false` | `true` or `false`. `true` opens a database on a network or virtual file system, which is refused otherwise. |
| `storage.postgres.url_env` | `RALPH_POSTGRES_URL` | The name of the environment variable holding the Postgres connection URL. Must not be blank when `storage.driver` is `postgres`. |
| `storage.postgres.project` | `""` | The slug of the checkout's project in the Postgres database: lowercase letters and digits separated by single dashes, at most 60 characters. |
| `storage.postgres.vector_dimensions` | `[768]` | The embedding lengths to index in Postgres, each from 1 to 2000, without duplicates. |

The `storage.postgres` settings are for the planned Postgres store.
[`ralph db migrate`](../reference/cli/db.md) prepares the database, using `url_env` and `vector_dimensions`. `project`
names the checkout's project: [`ralph init`](../reference/cli/init.md) creates it when it is missing, and the other
commands that work in a project fail when it is unset or no project has that slug.

Changing `storage.path` does not move the database. A checkout records which database it last opened and refuses a
different one; see [Share a database path](../systems/plan-sharing.md#share-a-database-path), which also covers the
file systems that are refused. SQLite's locks are not reliable on those, so the database can be corrupted.

## Plan files

| Key | Default | Meaning |
|---|---|---|
| `plan.dir` | `.ralph/plan` | The directory of the [committed plan files](../systems/plan-sharing.md). A relative path is taken from the project directory. Empty also means `.ralph/plan`. |

Use the same value in every clone.
