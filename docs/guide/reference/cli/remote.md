---
title: ralph remote
order: 20
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph remote

The [global flags](README.md#global-flags) apply here too.

Administer a server over its API

```text
ralph remote [flags]
```

Administers the projects, principals, API keys and grants of a server run with
"ralph serve", over its API. The key must be that of a server administrator,
and is read from the environment variable that --key-env names.

The server is the one --url names. Without --url it is remote.url of a connected
clone, which this machine must have approved with "ralph connect". Plain http is
allowed only to a loopback address. Outside a project, pass --url.

Unlike "ralph server", which opens the database directly, these commands are
held to the API's rule that a usable administrator key must remain.

Examples:

```sh
ralph remote project list --url https://ralph.example.com
ralph remote grant set ci recipes read
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--key-env` |  | string | `RALPH_ADMIN_KEY` | environment variable holding an administrator's API key |
| `--url` |  | string |  | address of the server (default: remote.url of the connected clone) |

Subcommands:

- [ralph remote grant](#ralph-remote-grant): Manage who may read or write each project
- [ralph remote grant list](#ralph-remote-grant-list): List the grants
- [ralph remote grant remove](#ralph-remote-grant-remove): Take away a principal's access to a project
- [ralph remote grant set](#ralph-remote-grant-set): Give a principal access to a project, or change it
- [ralph remote key](#ralph-remote-key): Manage API keys
- [ralph remote key create](#ralph-remote-key-create): Create a key for a principal
- [ralph remote key list](#ralph-remote-key-list): List the keys of one principal or of all
- [ralph remote key revoke](#ralph-remote-key-revoke): Revoke a key for good
- [ralph remote principal](#ralph-remote-principal): Manage who holds keys and grants
- [ralph remote principal add](#ralph-remote-principal-add): Add a principal
- [ralph remote principal admin](#ralph-remote-principal-admin): Make a principal a server administrator, or stop it being one
- [ralph remote principal disable](#ralph-remote-principal-disable): Reject all of a principal's keys
- [ralph remote principal enable](#ralph-remote-principal-enable): Accept a disabled principal's keys again
- [ralph remote principal list](#ralph-remote-principal-list): List the principals
- [ralph remote project](#ralph-remote-project): Manage the server's projects
- [ralph remote project archive](#ralph-remote-project-archive): Make a project read-only
- [ralph remote project create](#ralph-remote-project-create): Create a project
- [ralph remote project delete](#ralph-remote-project-delete): Delete an archived project and everything in it
- [ralph remote project list](#ralph-remote-project-list): List the projects
- [ralph remote project rename](#ralph-remote-project-rename): Change a project's name
- [ralph remote project unarchive](#ralph-remote-project-unarchive): Make an archived project writable again

## ralph remote grant

Manage who may read or write each project

```text
ralph remote grant [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--key-env` |  | string | `RALPH_ADMIN_KEY` | environment variable holding an administrator's API key |
| `--url` |  | string |  | address of the server (default: remote.url of the connected clone) |

## ralph remote grant list

List the grants

```text
ralph remote grant list [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--key-env` |  | string | `RALPH_ADMIN_KEY` | environment variable holding an administrator's API key |
| `--principal` |  | string |  | only this principal's grants |
| `--project` |  | string |  | only grants on the project with this slug |
| `--url` |  | string |  | address of the server (default: remote.url of the connected clone) |

## ralph remote grant remove

Take away a principal's access to a project

```text
ralph remote grant remove <principal> <project-slug> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--key-env` |  | string | `RALPH_ADMIN_KEY` | environment variable holding an administrator's API key |
| `--url` |  | string |  | address of the server (default: remote.url of the connected clone) |
| `--yes` | `-y` | bool | `false` | skip the confirmation prompt |

## ralph remote grant set

Give a principal access to a project, or change it

```text
ralph remote grant set <principal> <project-slug> <read|write> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--key-env` |  | string | `RALPH_ADMIN_KEY` | environment variable holding an administrator's API key |
| `--url` |  | string |  | address of the server (default: remote.url of the connected clone) |

## ralph remote key

Manage API keys

```text
ralph remote key [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--key-env` |  | string | `RALPH_ADMIN_KEY` | environment variable holding an administrator's API key |
| `--url` |  | string |  | address of the server (default: remote.url of the connected clone) |

## ralph remote key create

Create a key for a principal

```text
ralph remote key create <principal> [flags]
```

Create a key for a principal and print it on standard output. This is the only time the key is shown: only its hash is stored. Without --expires it does not expire.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--expires` |  | string |  | how long it lasts, such as 90d or 12h (default: no expiry) |
| `--key-env` |  | string | `RALPH_ADMIN_KEY` | environment variable holding an administrator's API key |
| `--name` |  | string |  | what the key is for (required) |
| `--url` |  | string |  | address of the server (default: remote.url of the connected clone) |

## ralph remote key list

List the keys of one principal or of all

```text
ralph remote key list [principal] [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--key-env` |  | string | `RALPH_ADMIN_KEY` | environment variable holding an administrator's API key |
| `--url` |  | string |  | address of the server (default: remote.url of the connected clone) |

## ralph remote key revoke

Revoke a key for good

```text
ralph remote key revoke <prefix> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--key-env` |  | string | `RALPH_ADMIN_KEY` | environment variable holding an administrator's API key |
| `--url` |  | string |  | address of the server (default: remote.url of the connected clone) |
| `--yes` | `-y` | bool | `false` | skip the confirmation prompt |

## ralph remote principal

Manage who holds keys and grants

```text
ralph remote principal [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--key-env` |  | string | `RALPH_ADMIN_KEY` | environment variable holding an administrator's API key |
| `--url` |  | string |  | address of the server (default: remote.url of the connected clone) |

## ralph remote principal add

Add a principal

```text
ralph remote principal add <name> [flags]
```

Add a principal. The name is 1 to 64 lowercase letters, digits, '.', '\_' or '-', starting with a letter or digit. --admin makes it a server administrator, which by itself gives no access to a project's plan. "create" is another name for this command.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--admin` |  | bool | `false` | make it a server administrator |
| `--key-env` |  | string | `RALPH_ADMIN_KEY` | environment variable holding an administrator's API key |
| `--url` |  | string |  | address of the server (default: remote.url of the connected clone) |

## ralph remote principal admin

Make a principal a server administrator, or stop it being one

```text
ralph remote principal admin <name> [flags]
```

Make a principal a server administrator, or with --off stop it being one. "set-admin" is another name for this command.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--key-env` |  | string | `RALPH_ADMIN_KEY` | environment variable holding an administrator's API key |
| `--off` |  | bool | `false` | take the administrator right away |
| `--url` |  | string |  | address of the server (default: remote.url of the connected clone) |

## ralph remote principal disable

Reject all of a principal's keys

```text
ralph remote principal disable <name> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--key-env` |  | string | `RALPH_ADMIN_KEY` | environment variable holding an administrator's API key |
| `--url` |  | string |  | address of the server (default: remote.url of the connected clone) |

## ralph remote principal enable

Accept a disabled principal's keys again

```text
ralph remote principal enable <name> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--key-env` |  | string | `RALPH_ADMIN_KEY` | environment variable holding an administrator's API key |
| `--url` |  | string |  | address of the server (default: remote.url of the connected clone) |

## ralph remote principal list

List the principals

```text
ralph remote principal list [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--key-env` |  | string | `RALPH_ADMIN_KEY` | environment variable holding an administrator's API key |
| `--url` |  | string |  | address of the server (default: remote.url of the connected clone) |

## ralph remote project

Manage the server's projects

```text
ralph remote project [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--key-env` |  | string | `RALPH_ADMIN_KEY` | environment variable holding an administrator's API key |
| `--url` |  | string |  | address of the server (default: remote.url of the connected clone) |

## ralph remote project archive

Make a project read-only

```text
ralph remote project archive <project-slug> [flags]
```

Archive a project: it can still be read and searched, and every change to its plan is refused. Keys, grants and repository bindings can still be changed, and pending deliveries and indexing still run. Archiving an archived project changes nothing.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--key-env` |  | string | `RALPH_ADMIN_KEY` | environment variable holding an administrator's API key |
| `--url` |  | string |  | address of the server (default: remote.url of the connected clone) |

## ralph remote project create

Create a project

```text
ralph remote project create <name> [flags]
```

Create a project with no repository. Without --slug the slug is derived from the name. A slug that another project has is refused. It gives nobody access: see "ralph remote grant set".

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--key-env` |  | string | `RALPH_ADMIN_KEY` | environment variable holding an administrator's API key |
| `--slug` |  | string |  | slug that names the project in API paths (default: from the name) |
| `--url` |  | string |  | address of the server (default: remote.url of the connected clone) |

## ralph remote project delete

Delete an archived project and everything in it

```text
ralph remote project delete <project-slug> [flags]
```

Delete a project for good, with its plan, documents, imports, events, webhooks, card records, repository bindings and grants. Principals and keys stay, and the slug can be used again. Only an archived project can be deleted, and --confirm must repeat its slug. Deliveries still pending are discarded. --dry-run shows what would be removed and removes nothing.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--confirm` |  | string |  | the project's slug again, to confirm (required) |
| `--dry-run` |  | bool | `false` | show what would be deleted without deleting |
| `--key-env` |  | string | `RALPH_ADMIN_KEY` | environment variable holding an administrator's API key |
| `--url` |  | string |  | address of the server (default: remote.url of the connected clone) |

## ralph remote project list

List the projects

```text
ralph remote project list [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--key-env` |  | string | `RALPH_ADMIN_KEY` | environment variable holding an administrator's API key |
| `--url` |  | string |  | address of the server (default: remote.url of the connected clone) |

## ralph remote project rename

Change a project's name

```text
ralph remote project rename <project-slug> <name> [flags]
```

Change a project's name. Its slug stays. An archived project is not renamed.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--key-env` |  | string | `RALPH_ADMIN_KEY` | environment variable holding an administrator's API key |
| `--url` |  | string |  | address of the server (default: remote.url of the connected clone) |

## ralph remote project unarchive

Make an archived project writable again

```text
ralph remote project unarchive <project-slug> [flags]
```

Unarchive a project, restoring it as it was. Unarchiving an active project changes nothing.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--key-env` |  | string | `RALPH_ADMIN_KEY` | environment variable holding an administrator's API key |
| `--url` |  | string |  | address of the server (default: remote.url of the connected clone) |
