---
title: ralph server
order: 24
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph server

The [global flags](README.md#global-flags) apply here too.

Administer a server's database

```text
ralph server [flags]
```

Administers the principals, API keys, grants, projects and search index in the
database that "ralph serve" serves, by opening it directly, and checks what serve
would use. It works while the server is running, and a change applies to the
next request.

The database is chosen as "ralph serve" chooses it, by storage.driver and the
settings that go with it, in the user config file, a --config file or the
environment. No project config file is read, and --project-dir has no effect.
With sqlite, the default, it is the file at storage.path, which has no default
and is created or migrated as needed by every command but doctor, which changes
nothing. With postgres the connection URL is read from the environment variable
that storage.postgres.url_env names, and the database must already have been
migrated with "ralph db migrate".

Anyone who can open the database can use these commands. They are not held to
the API's rule that a usable administrator key must remain, so they are how to
recover access.

Examples:

```sh
ralph server principal list --config /etc/ralph/server.yaml
RALPH_STORAGE__PATH=/var/lib/ralph/server.db ralph server project list
```

Subcommands:

- [ralph server doctor](#ralph-server-doctor): Check what serve would use and say how to fix what is wrong
- [ralph server grant](#ralph-server-grant): Manage who may read or write each project
- [ralph server grant list](#ralph-server-grant-list): List the grants
- [ralph server grant remove](#ralph-server-grant-remove): Take away a principal's access to a project
- [ralph server grant set](#ralph-server-grant-set): Give a principal access to a project, or change it
- [ralph server key](#ralph-server-key): Manage API keys
- [ralph server key create](#ralph-server-key-create): Create a key for a principal
- [ralph server key list](#ralph-server-key-list): List the keys of one principal or of all
- [ralph server key revoke](#ralph-server-key-revoke): Revoke a key for good
- [ralph server principal](#ralph-server-principal): Manage who holds keys and grants
- [ralph server principal add](#ralph-server-principal-add): Add a principal
- [ralph server principal admin](#ralph-server-principal-admin): Make a principal a server administrator, or stop it being one
- [ralph server principal disable](#ralph-server-principal-disable): Reject all of a principal's keys
- [ralph server principal enable](#ralph-server-principal-enable): Accept a disabled principal's keys again
- [ralph server principal list](#ralph-server-principal-list): List the principals
- [ralph server project](#ralph-server-project): Manage the server's projects
- [ralph server project archive](#ralph-server-project-archive): Make a project read-only
- [ralph server project create](#ralph-server-project-create): Create a project
- [ralph server project delete](#ralph-server-project-delete): Delete an archived project and everything in it
- [ralph server project list](#ralph-server-project-list): List the projects
- [ralph server project unarchive](#ralph-server-project-unarchive): Make an archived project writable again
- [ralph server reindex](#ralph-server-reindex): Rebuild the search index and queue its text for embedding

## ralph server doctor

Check what serve would use and say how to fix what is wrong

```text
ralph server doctor [flags]
```

Checks what "ralph serve" would use, with the settings it would load: the user
config file, --config, RALPH\_\* variables and flags. Run it where serve runs, with
serve's environment and working directory. It needs no project directory and
does not contact a running server.

It checks that the configuration loads; that the database can be used and its
schema matches this build; that it holds a project and an API key that is neither
revoked nor expired and belongs to an enabled principal; and whether
server.listen needs serve's --allow-non-loopback. It checks the configured
services: that the environment variables named for the issue tracker, the task
manager and the webhook secrets of every project are set, without showing their
values, that Ollama answers and has the embedding model, and that Vertex AI
credentials give a token, without embedding anything. For every project that is
not archived it checks what is queued: that no delivery or index item has failed
and, with server.processor false, that no event waits to be dispatched.

Every check is listed with its status (ok, warning, failure or skipped), and
each problem with how to fix it. A check of one project names it. A check whose
prerequisite failed is skipped. It changes nothing: it neither creates nor
migrates the database.

Exit status:

```text
0  no check failed; warnings alone do not fail
1  the checks could not be run or the report could not be written
3  a check failed
```

Examples:

```sh
ralph server doctor --config /etc/ralph/server.yaml
```

## ralph server grant

Manage who may read or write each project

```text
ralph server grant [flags]
```

## ralph server grant list

List the grants

```text
ralph server grant list [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--principal` |  | string |  | only this principal's grants |
| `--project` |  | string |  | only grants on the project with this slug |

## ralph server grant remove

Take away a principal's access to a project

```text
ralph server grant remove <principal> <project-slug> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--yes` | `-y` | bool | `false` | skip the confirmation prompt |

## ralph server grant set

Give a principal access to a project, or change it

```text
ralph server grant set <principal> <project-slug> <read|write> [flags]
```

## ralph server key

Manage API keys

```text
ralph server key [flags]
```

## ralph server key create

Create a key for a principal

```text
ralph server key create <principal> [flags]
```

Create a key for a principal and print it on standard output. This is the only time the key is shown: only its hash is stored. Without --expires it does not expire.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--expires` |  | string |  | how long it lasts, such as 90d or 12h (default: no expiry) |
| `--name` |  | string |  | what the key is for (required) |

## ralph server key list

List the keys of one principal or of all

```text
ralph server key list [principal] [flags]
```

## ralph server key revoke

Revoke a key for good

```text
ralph server key revoke <prefix> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--yes` | `-y` | bool | `false` | skip the confirmation prompt |

## ralph server principal

Manage who holds keys and grants

```text
ralph server principal [flags]
```

## ralph server principal add

Add a principal

```text
ralph server principal add <name> [flags]
```

Add a principal. The name is 1 to 64 lowercase letters, digits, '.', '\_' or '-', starting with a letter or digit. --admin makes it a server administrator, which by itself gives no access to a project's plan.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--admin` |  | bool | `false` | make it a server administrator |

## ralph server principal admin

Make a principal a server administrator, or stop it being one

```text
ralph server principal admin <name> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--off` |  | bool | `false` | take the administrator right away |

## ralph server principal disable

Reject all of a principal's keys

```text
ralph server principal disable <name> [flags]
```

## ralph server principal enable

Accept a disabled principal's keys again

```text
ralph server principal enable <name> [flags]
```

## ralph server principal list

List the principals

```text
ralph server principal list [flags]
```

## ralph server project

Manage the server's projects

```text
ralph server project [flags]
```

## ralph server project archive

Make a project read-only

```text
ralph server project archive <project-slug> [flags]
```

Archive a project: it can still be read and searched, and every change to its plan is refused. Keys, grants and repository bindings can still be changed, and pending deliveries and indexing still run. Archiving an archived project changes nothing.

## ralph server project create

Create a project

```text
ralph server project create <name> [flags]
```

Create a project with no repository. Without --slug the slug is derived from the name. A slug that another project has is refused. It gives nobody access: see "ralph server grant set".

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--slug` |  | string |  | slug that names the project in API paths (default: from the name) |

## ralph server project delete

Delete an archived project and everything in it

```text
ralph server project delete <project-slug> [flags]
```

Delete a project for good, with its plan, documents, imports, events, webhooks, card records, repository bindings and grants. Principals and keys stay, and the slug can be used again. Only an archived project can be deleted, and --confirm must repeat its slug. Deliveries still pending are discarded. --dry-run shows what would be removed and removes nothing.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--confirm` |  | string |  | the project's slug again, to confirm (required) |
| `--dry-run` |  | bool | `false` | show what would be deleted without deleting |

## ralph server project list

List the projects

```text
ralph server project list [flags]
```

## ralph server project unarchive

Make an archived project writable again

```text
ralph server project unarchive <project-slug> [flags]
```

Unarchive a project, restoring it as it was. Unarchiving an active project changes nothing.

## ralph server reindex

Rebuild the search index and queue its text for embedding

```text
ralph server reindex [project-slug] [flags]
```

Rewrites the search chunks of one project, or of every project with --all,
archived ones included, and queues everything that is searched for the processor
of "ralph serve" to embed. It embeds nothing itself. Run it after changing the
embedding model or the chunking settings.

With embeddings.provider none it rebuilds the chunks and queues nothing. Run it
with the settings "ralph serve" runs with.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--all` |  | bool | `false` | reindex every project |
