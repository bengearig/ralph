---
title: Project and storage
order: 1
---

# Project and storage

What your project is called, where its database and plan files are, and the hosted ralph a clone is connected to.

## Project

| Key | Default | Meaning |
|---|---|---|
| `project.name` | `""` | Any text. Empty means the name of the project directory. |

The name is recorded when the project is first created, and changing the setting later does not rename what is
recorded. The loop's prompt uses the current setting.

## Storage

| Key | Default | Meaning |
|---|---|---|
| `storage.driver` | `sqlite` | `sqlite` or `postgres`: where the plan is kept. See [Postgres](../operating/postgres.md). |
| `storage.path` | `""` | The SQLite database file. Empty means `ralph.db` in the project's `.ralph` directory. A relative path is taken from the project directory. [`ralph serve`](../reference/cli/serve.md) and [`ralph server`](../reference/cli/server.md) have no default and take a relative path from the working directory. |
| `storage.allow_unsafe_path` | `false` | `true` or `false`. `true` opens a SQLite database on a network or virtual file system, which is refused otherwise. |
| `storage.postgres.url_env` | `RALPH_POSTGRES_URL` | The name of the environment variable holding the Postgres connection URL. Must not be blank when `storage.driver` is `postgres`. |
| `storage.postgres.project` | `""` | The slug of the checkout's project in the Postgres database: lowercase letters and digits separated by single dashes, at most 60 characters. |
| `storage.postgres.vector_dimensions` | `[768]` | The embedding lengths to index in Postgres, each from 1 to 2000, without duplicates. |

The `storage.postgres` settings apply to the `postgres` driver.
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

## Remote

The [hosted ralph](../operating/hosted-server.md) a clone is connected to. A clone is connected when `remote.url` is set.
[`ralph connect`](../reference/cli/connect.md) sets these and records the approval below.

| Key | Default | Meaning |
|---|---|---|
| `remote.url` | `""` | The server's address: an `https` URL, or an `http` URL to `localhost` or a loopback IP address, with no user name, password, query or fragment. It cannot be set in the global config file. |
| `remote.project` | `""` | The slug of the project on the server: lowercase letters and digits separated by single dashes, at most 60 characters. Required when `remote.url` is set. |
| `remote.key_env` | `RALPH_API_KEY` | The name of the environment variable holding the API key. Must name a variable, with no spaces or `=`, when `remote.url` is set. |
| `remote.repository` | `""` | The name, in the server's project, of the repository this clone is a clone of. |
| `remote.push_after_task` | `true` | `true` or `false`. Whether the loop [pushes](../systems/loop.md#pushing) the milestone's branch after each task. |
| `remote.timeout` | `30s` | The longest one request to the server may take. Must be positive. |

A committed project file can name any server and any variable, so each machine approves the pair of URL and variable
name once, and the variable is not read for a server until then. Changing either, in a file or through an environment
variable, needs approval again. Approvals are kept in `ralph/approvals.json` in your
[user configuration directory](README.md#config-files), readable only by you. A file that is damaged, or that any user
can write, approves nothing.
