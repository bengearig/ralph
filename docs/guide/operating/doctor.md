---
title: Check a setup with doctor
order: 3
---

# Check a setup with doctor

ralph has two commands that check a setup and say how to fix what they find:

| Command | Checks | Run it |
|---|---|---|
| [`ralph doctor`](../reference/cli/doctor.md) | A project's checkout, local or [connected](connected-clone.md). | In the project, or with `--project-dir`. |
| [`ralph server doctor`](../reference/cli/server.md#ralph-server-doctor) | What `ralph serve` would use on a [server](hosted-server.md). | Where `serve` runs, with its settings. |

Run them after setting something up, and first when [something is wrong](troubleshooting.md).

## Check a checkout

```sh
ralph doctor
```

It checks the project directory and its configuration, git and the base branch, the database, what the loop needs to
run, the services your configuration names, and failed or waiting background work. The
[command reference](../reference/cli/doctor.md) says what each of these covers.

It reads your configuration and environment as other commands do, `--config` and `RALPH_*` variables included. Run it
from the shell you start the loop from, so that it sees the same `PATH` and variables.

The base branch is compared with what was last fetched, as doctor does not fetch. To compare with the remote as it is
now, run `git fetch` first.

### In a connected clone

A [connected clone](connected-clone.md) has no database of its own, so doctor checks the server instead: that this
machine has approved it and the key is set, that it answers and takes the key, that `remote.repository` matches your git
remote, and that no [result waits to be reported](connected-clone.md#unreported-results). It also checks your checkout,
git, the loop and the pull request settings. The tracker, task manager, embeddings and webhook secrets are the server's.
Of the server's queues it sees only failed webhook deliveries. Run `ralph server doctor` on the server for the rest.

## Check a server

```sh
ralph server doctor --config "$SERVER_CONFIG"
```

Give it the `--config`, `RALPH_*` variables, environment and working directory that
[`ralph serve`](hosted-server.md#start-and-stop-it) has; otherwise it checks something else. It needs no project
directory and does not contact a running server.

It checks the configuration, the database, that there is a project and a usable API key, the listen address, the
services, and the background work of every project that is not archived. A usable key is neither revoked nor expired and
belongs to a principal that is not disabled. Webhook secrets are checked for every project. A check of one project names
it.

## Read the report

Every check is listed, including those that passed, with a fix under each problem. The last line counts the failures and
warnings.

| Status | Meaning |
|---|---|
| `ok` | Nothing is wrong. |
| `warning` | ralph works, but something is degraded or waiting. |
| `failure` | Ordinary commands, the loop or the server cannot work until you fix it. |
| `skipped` | The check did not run: an earlier one it needs did not pass, or it does not apply here. The message says which. |

Failures include a missing project directory, a configuration that does not load, a git that is too old or has no
committer identity, a database that cannot be used, a checkout or connected clone whose project is archived, a base
branch the loop would refuse, a harness or MCP server command that cannot be run, an embedding provider that does not
answer or lacks the model, and, for a server or a connected clone, no usable API key.

Warnings include stale or customized integration files, missing `.gitignore` lines, an unset variable for a token or
webhook secret, failed deliveries or index items, and a database that the next command or `ralph serve` will migrate.

Fix failures from the top: a failed check skips those that need it, so another run may find more.

doctor checks what it can without changing anything or spending money. It does not, for example, check that Claude Code
is signed in, that you have approved ralph's MCP server, or that a token is accepted by its service.

## Exit codes and JSON

| Code | When |
|---|---|
| `0` | No check failed. There may be warnings. |
| `3` | A check failed. |
| `1` | The checks could not be run, or the report could not be written. |

So a script can stop on a failure and carry on past warnings. With `--json`, both commands write the same report as
JSON:

```sh
ralph doctor --json
```

It has `checks`, a list, and the counts `failures` and `warnings`. Each check has an `id`, a `group`, a `status`, a
`message` and a `fix`, which is empty when the status is `ok` or `skipped`. In `ralph server doctor`, a check of one
project also has `project`, its slug.

## Nothing is changed

Neither command creates or migrates a database, writes a file, fetches from git, delivers or embeds queued work, or
updates integration files, whatever `init.update` says. SQLite may create `-wal` and `-shm` files beside a database as
it is read. A problem doctor reports stays until you fix it.

They do use the network where your settings call for it: PostgreSQL, Ollama, Google for Vertex AI credentials, and, from
a connected clone, the hosted server, with read requests only. Neither command shows the value of a key, token or
secret, or the PostgreSQL connection URL.
