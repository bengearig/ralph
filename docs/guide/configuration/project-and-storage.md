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
| `storage.path` | `""` | The database file. Empty means `ralph.db` in the project's `.ralph` directory. A relative path is taken from the project directory. [`ralph serve`](../reference/cli/serve.md) and [`ralph server`](../reference/cli/server.md) have no default and take a relative path from the working directory. |
| `storage.allow_unsafe_path` | `false` | `true` or `false`. `true` opens a database on a network or virtual file system, which is refused otherwise. |

Changing `storage.path` does not move the database. A checkout records which database it last opened and refuses a
different one; see [Share a database path](../systems/plan-sharing.md#share-a-database-path), which also covers the
file systems that are refused. SQLite's locks are not reliable on those, so the database can be corrupted.

## Plan files

| Key | Default | Meaning |
|---|---|---|
| `plan.dir` | `.ralph/plan` | The directory of the [committed plan files](../systems/plan-sharing.md). A relative path is taken from the project directory. Empty also means `.ralph/plan`. |

Use the same value in every clone.
