---
title: ralph server
order: 20
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph server

The [global flags](README.md#global-flags) apply here too.

Administer a server's database

```text
ralph server [flags]
```

Administers the principals, API keys, grants, projects and search index in the
database that "ralph serve" serves, by opening it directly. It works while the
server is running, and a change applies to the next request.

The database is chosen as "ralph serve" chooses it: by --db or storage.path, with
no default, and it is created or migrated as needed. No project config file is
read, and --project-dir has no effect.

Anyone who can open the database can use these commands. They are not held to
the API's rule that a usable administrator key must remain, so they are how to
recover access.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--db` |  | string |  | database file (overrides storage.path) |

Subcommands:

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

## ralph server grant

Manage who may read or write each project

```text
ralph server grant [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--db` |  | string |  | database file (overrides storage.path) |

## ralph server grant list

List the grants

```text
ralph server grant list [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--db` |  | string |  | database file (overrides storage.path) |
| `--principal` |  | string |  | only this principal's grants |
| `--project` |  | string |  | only grants on the project with this slug |

## ralph server grant remove

Take away a principal's access to a project

```text
ralph server grant remove <principal> <project-slug> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--db` |  | string |  | database file (overrides storage.path) |
| `--yes` | `-y` | bool | `false` | skip the confirmation prompt |

## ralph server grant set

Give a principal access to a project, or change it

```text
ralph server grant set <principal> <project-slug> <read|write> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--db` |  | string |  | database file (overrides storage.path) |

## ralph server key

Manage API keys

```text
ralph server key [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--db` |  | string |  | database file (overrides storage.path) |

## ralph server key create

Create a key for a principal

```text
ralph server key create <principal> [flags]
```

Create a key for a principal and print it on standard output. This is the only time the key is shown: only its hash is stored. Without --expires it does not expire.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--db` |  | string |  | database file (overrides storage.path) |
| `--expires` |  | string |  | how long it lasts, such as 90d or 12h (default: no expiry) |
| `--name` |  | string |  | what the key is for (required) |

## ralph server key list

List the keys of one principal or of all

```text
ralph server key list [principal] [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--db` |  | string |  | database file (overrides storage.path) |

## ralph server key revoke

Revoke a key for good

```text
ralph server key revoke <prefix> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--db` |  | string |  | database file (overrides storage.path) |
| `--yes` | `-y` | bool | `false` | skip the confirmation prompt |

## ralph server principal

Manage who holds keys and grants

```text
ralph server principal [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--db` |  | string |  | database file (overrides storage.path) |

## ralph server principal add

Add a principal

```text
ralph server principal add <name> [flags]
```

Add a principal. The name is 1 to 64 lowercase letters, digits, '.', '\_' or '-', starting with a letter or digit. --admin makes it a server administrator, which by itself gives no access to a project's plan.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--admin` |  | bool | `false` | make it a server administrator |
| `--db` |  | string |  | database file (overrides storage.path) |

## ralph server principal admin

Make a principal a server administrator, or stop it being one

```text
ralph server principal admin <name> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--db` |  | string |  | database file (overrides storage.path) |
| `--off` |  | bool | `false` | take the administrator right away |

## ralph server principal disable

Reject all of a principal's keys

```text
ralph server principal disable <name> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--db` |  | string |  | database file (overrides storage.path) |

## ralph server principal enable

Accept a disabled principal's keys again

```text
ralph server principal enable <name> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--db` |  | string |  | database file (overrides storage.path) |

## ralph server principal list

List the principals

```text
ralph server principal list [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--db` |  | string |  | database file (overrides storage.path) |

## ralph server project

Manage the server's projects

```text
ralph server project [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--db` |  | string |  | database file (overrides storage.path) |

## ralph server project archive

Make a project read-only

```text
ralph server project archive <project-slug> [flags]
```

Archive a project: it can still be read and searched, and every change to its plan is refused. Keys, grants and repository bindings can still be changed, and pending deliveries and indexing still run. Archiving an archived project changes nothing.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--db` |  | string |  | database file (overrides storage.path) |

## ralph server project create

Create a project

```text
ralph server project create <name> [flags]
```

Create a project with no repository. Without --slug the slug is derived from the name. A slug that another project has is refused. It gives nobody access: see "ralph server grant set".

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--db` |  | string |  | database file (overrides storage.path) |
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
| `--db` |  | string |  | database file (overrides storage.path) |
| `--dry-run` |  | bool | `false` | show what would be deleted without deleting |

## ralph server project list

List the projects

```text
ralph server project list [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--db` |  | string |  | database file (overrides storage.path) |

## ralph server project unarchive

Make an archived project writable again

```text
ralph server project unarchive <project-slug> [flags]
```

Unarchive a project, restoring it as it was. Unarchiving an active project changes nothing.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--db` |  | string |  | database file (overrides storage.path) |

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
| `--db` |  | string |  | database file (overrides storage.path) |
