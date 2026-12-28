---
title: Hosted server
order: 5
---

# Hosted server

`ralph serve` puts plans behind an HTTP API, so that people, scripts and services can read and change them with API
keys. You run it yourself, and you set it up in a shell: `ralph server` administers its database, and `curl` or your
own client calls the API.

**A clone can plan and work on a server's project.**
[`ralph connect`](../reference/cli/connect.md) connects a clone to a project on one. Planning, documents, search, Claude
Code's tools, the loop, git drift, pull requests, merge and sync then work on the server's plan. The commands that still
need a local database are refused in a connected clone. [Connect a clone](connected-clone.md) describes how.

## What it is, and its limits

One server holds any number of projects. Each has its own initiatives, milestones, tasks, documents and webhooks, and
access to it is granted key by key. The API covers planning, documents, search, events, webhooks, issue sources, cards,
plan export and administration. It does nothing that needs a checkout: no loop, git drift or reconcile, pull requests,
milestone merge or file import.

The same server serves each project's plan to agents over MCP, at `/projects/<slug>/mcp`, with the same API keys and
grants. [Hosted MCP](../integrations/hosted-mcp.md) describes how to connect one.

- **One process.** Run a single `ralph serve` for a database. `ralph server` commands may run beside it.
- **SQLite or Postgres.** The database is a SQLite file on a local disk, the default, or a
  [Postgres](postgres.md) database.
- **Shared settings.** The issue tracker, the task manager, the stall threshold, search and embeddings are set once for
  the server and apply to every project, with one set of tokens.
- **IDs are numbered across the database**, so a project sees gaps in its own.

## Choose the database

Give the server a settings file of its own, and name that file with `--config` on every `ralph serve` and
`ralph server` command. Your user config file and `RALPH_STORAGE__*` variables apply to local projects too, so keep
the server's database settings out of them.

### SQLite

The server needs its own database file, and has no default path: set
[`storage.path`](../configuration/project-and-storage.md#storage). Do not point it at a project's `.ralph/ralph.db`:
local commands refuse a database that holds more than one project. The database holds every project's plan, so keep its
directory to yourself. The commands on this page use:

```sh
mkdir -p -m 700 "$HOME/ralph-server"
export SERVER_CONFIG="$HOME/ralph-server/server.yaml"
cat > "$SERVER_CONFIG" <<EOF
storage:
  path: $HOME/ralph-server/server.db
EOF
```

The shell writes the database's absolute path into the file. The database is created on first use.
`SERVER_CONFIG` is a name these examples chose, not a setting that ralph reads; set it in every terminal you use.

### Postgres

The database must meet the [requirements](postgres.md#what-you-need). Instead of the file above, write one that selects
Postgres:

```sh
mkdir -p -m 700 "$HOME/ralph-server"
export SERVER_CONFIG="$HOME/ralph-server/server.yaml"
cat > "$SERVER_CONFIG" <<EOF
storage:
  driver: postgres
EOF
```

Set the connection URL in `RALPH_POSTGRES_URL`, [or the variable you name](postgres.md#settings), in every terminal that
runs `ralph serve` or `ralph server`. Then prepare the database, from a directory that is not inside a ralph project:

```sh
ralph db migrate --config "$SERVER_CONFIG"
```

Run it again after an update that asks for it: the server never changes the schema itself. To bring a server's SQLite
database over, see [a server's database](postgres.md#a-servers-database).

## Start and stop it

```sh
ralph serve --config "$SERVER_CONFIG"
```

It logs the address it listens on, `127.0.0.1:8080` unless `--listen` or
[`server.listen`](../configuration/server.md#server-settings) says otherwise, and stays in the foreground. In another
terminal, check that it answers. This needs no key:

```sh
curl -sS http://127.0.0.1:8080/v1/health
```

To stop it, press Ctrl-C or send it `SIGTERM`. It stops taking requests, gives work in flight up to
`server.shutdown_timeout` to finish, and exits `0`, or `1` if it had to cut something off.

`ralph serve` reads no project config file. Its settings come from your user config file, the file named with
`--config`, `RALPH_*` environment variables and flags; see [server settings](../configuration/server.md). Give
`ralph server` commands the same settings, so that they open the same database.

## Create the first administrator

A *principal* is who holds keys and access: a person, a script or a service. A new database has none, so create an
administrator, and a key for it, with `ralph server`, which opens the database directly:

```sh
ralph server principal add ops --admin --config "$SERVER_CONFIG"
export RALPH_API_KEY="$(ralph server key create ops --name bootstrap --config "$SERVER_CONFIG")"
```

A key is printed once, when it is created; only its hash is stored. The command above puts it straight into an
environment variable. Move it from there into your secret manager. If a key is lost, create another and revoke the old
one.

`RALPH_API_KEY` is a name these examples chose, not a setting that ralph reads.

## Create a project

```sh
ralph server project create Recipes --slug recipes --config "$SERVER_CONFIG"
```

The slug names the project in API paths and cannot be changed. Without `--slug` it is derived from the name. A new
project is empty, and nobody has access to it yet. An administrator can also create one with `POST /v1/projects`, and
manage its repository records under `/v1/projects/{slug}/repositories`.

## Check the setup

With the database, a key and a project in place, check what `ralph serve` will use. Run this where `serve` runs, with
the same settings and environment:

```sh
ralph server doctor --config "$SERVER_CONFIG"
```

It changes nothing. Search by meaning uses Ollama unless you [say otherwise](#processing-and-reindexing), so it reports
a failure if Ollama does not answer or lacks the model. Run it again after you change the settings or the environment;
[check a setup with doctor](doctor.md) explains the report.

## Principals, keys and access

Being an administrator gives no access to a project's plan. Access comes from a *grant* of `read` or `write` on one
project, held by the principal and shared by all of its keys. Reading and searching need `read`; anything that stores
needs `write`.

```sh
ralph server grant set ops recipes write --config "$SERVER_CONFIG"
ralph server principal add ci --config "$SERVER_CONFIG"
ralph server grant set ci recipes read --config "$SERVER_CONFIG"
export CI_KEY="$(ralph server key create ci --name pipeline --expires 90d --config "$SERVER_CONFIG")"

ralph server principal list --config "$SERVER_CONFIG"
ralph server key list --config "$SERVER_CONFIG"
ralph server grant list --project recipes --config "$SERVER_CONFIG"
```

`--expires` takes whole days, such as `90d`, or a duration such as `12h`; without it a key does not expire. To rotate a
key, create a second one for the same principal, switch over, and revoke the first. The grants stay.

Disabling a principal rejects all of its keys until you enable it again:

```sh
ralph server principal disable ci --config "$SERVER_CONFIG"
ralph server principal enable ci --config "$SERVER_CONFIG"
```

Revoking a key is permanent. Take the prefix from `ralph server key list`:

```sh
ralph server key revoke <prefix> --config "$SERVER_CONFIG"
ralph server grant remove ci recipes --config "$SERVER_CONFIG"
```

Both ask for confirmation; `--yes` skips it. A revoked, expired or disabled key, and a removed grant, take effect on
the next request.

## Administer it from elsewhere

[`ralph remote`](../reference/cli/remote.md) manages projects, principals, keys and grants over the API, so it needs no
access to the database. It reads an administrator's key from `RALPH_ADMIN_KEY`, or the variable `--key-env` names:

```sh
export RALPH_ADMIN_KEY="$RALPH_API_KEY"
ralph remote principal list --url http://127.0.0.1:8080
```

Without `--url` it uses the server of a [connected clone](../reference/cli/connect.md). A server elsewhere needs
`https`. Unlike `ralph server`, it refuses a change that would leave no administrator with a usable key.

## Call the API

Send the key as `Authorization: Bearer`. This shell function reads it from `RALPH_API_KEY` and hands it to `curl` on
standard input, so it does not show in the process list:

```sh
export API=http://127.0.0.1:8080
api() {
  printf 'Authorization: Bearer %s\n' "$RALPH_API_KEY" | curl -sS --fail-with-body -H @- "$@"
}
```

`--fail-with-body` makes `curl` exit with an error on an error status and still print the body. A request with a body
needs `Content-Type: application/json`:

```sh
api -X POST "$API/v1/projects/recipes/initiatives" -H 'Content-Type: application/json' \
  -d '{"title": "Shopping list", "brief": "Build a shopping list from the chosen recipes."}'
api -X POST "$API/v1/projects/recipes/initiatives" -H 'Content-Type: application/json' \
  -d '{"title": "Meal planner"}'
```

The responses give each initiative its ID, `I-1` and `I-2` in a new database.

### Paging, version tags and errors

The [OpenAPI description](../../../internal/api/openapi.yaml) lists every route with its access, parameters and
schemas. A running server serves it without a key:

```sh
curl -sS "$API/v1/openapi.yaml"
```

A list answers `items` and, when there is more, `next_cursor`. `limit` sets the page size; pass the cursor back as
`cursor`, with the same filters:

```sh
api "$API/v1/projects/recipes/initiatives?limit=1"
api "$API/v1/projects/recipes/initiatives?limit=1&cursor=<next_cursor>"
```

Reading a single resource returns an `ETag`. Send it as `If-Match` to have a change refused if the resource changed
since you read it. Without it the last write wins.

```sh
ETAG="$(api -D - -o /dev/null "$API/v1/projects/recipes/initiatives/I-1" | tr -d '\r' | sed -n 's/^[Ee][Tt]ag: //p')"
api -X PATCH "$API/v1/projects/recipes/initiatives/I-1" -H "If-Match: $ETAG" \
  -H 'Content-Type: application/json' -d '{"title": "Weekly shopping list"}'
```

An error has a stable `code`, a message and a request ID, which the server's log also holds:

```json
{"error":{"code":"not_found","message":"...","request_id":"..."}}
```

A project you have no grant on answers `not_found`, like one that does not exist.

## Administer over the API

An administrator's key can do the day-to-day administration from anywhere that reaches the server:

```sh
api -X POST "$API/v1/principals" -H 'Content-Type: application/json' -d '{"name": "bot"}'
api -X PUT "$API/v1/grants/bot/recipes" -H 'Content-Type: application/json' -d '{"role": "read"}'
export BOT_KEY="$(api -X POST "$API/v1/principals/bot/keys" -H 'Content-Type: application/json' \
  -d '{"name": "reporting", "expires": "90d"}' | jq -r .key)"
RALPH_API_KEY="$BOT_KEY" api "$API/v1/projects/recipes/initiatives"
api "$API/v1/keys"
api -X POST "$API/v1/keys/<prefix>/revoke"
```

The new key is in the `key` field of the response that creates it, and nowhere afterwards. The example uses
[`jq`](https://jqlang.org/) to take it out.

### Recover administrator access

The API refuses, with `last_admin`, to revoke, disable or demote the last administrator that has a usable key. Keys can
still expire or be lost. `ralph server` is not bound by that rule, so on the server's machine you can always get back
in. Find the principal, enable it, make it an administrator and give it a key:

```sh
ralph server principal list --config "$SERVER_CONFIG"
ralph server principal enable ops --config "$SERVER_CONFIG"
ralph server principal admin ops --config "$SERVER_CONFIG"
export RALPH_API_KEY="$(ralph server key create ops --name recovery --config "$SERVER_CONFIG")"
```

`ralph server principal admin` with `--off` takes the right away. Anyone who can open the database can run these
commands, so guard the database file or connection URL as you would the keys.

## Archive and delete a project

An archived project can be read and searched, and refuses changes to its plan. Only an archived project can be
deleted:

```sh
ralph server project create Scratch --config "$SERVER_CONFIG"
ralph server project archive scratch --config "$SERVER_CONFIG"
ralph server project unarchive scratch --config "$SERVER_CONFIG"
ralph server project archive scratch --config "$SERVER_CONFIG"
ralph server project delete scratch --confirm scratch --dry-run --config "$SERVER_CONFIG"
ralph server project delete scratch --confirm scratch --config "$SERVER_CONFIG"
ralph server project list --config "$SERVER_CONFIG"
```

Deleting is permanent: it removes the project's plan, documents, history, webhooks, card records and grants, and
discards pending deliveries. Principals and keys stay. Cards and issue comments already sent stay where they are.

Over the API an administrator uses `POST /v1/projects/{slug}/archive` and `unarchive`, and
`DELETE /v1/projects/{slug}?confirm={slug}`, with `dry_run=true` to preview.

## Webhooks, issues and cards

Settings name the environment variables that hold secrets, never the secrets. `ralph serve` reads those variables from
its own environment, so set them where it starts, and restart it when they change.

### Issues and cards

These are server-wide. Add them to the server's settings file, `server.yaml`, below what it already holds, and restart
the server:

```yaml
issue_tracker:
  provider: github
task_manager:
  provider: jira
  jira:
    base_url: https://example.atlassian.net
    project_key: PROJ
```

| Secret | Variable | Setting that renames it |
|---|---|---|
| GitHub token | `RALPH_GITHUB_TOKEN` | `issue_tracker.github.token_env` |
| Jira account email | `RALPH_JIRA_EMAIL` | `task_manager.jira.email_env` |
| Jira API token | `RALPH_JIRA_TOKEN` | `task_manager.jira.token_env` |

The [issue tracker](../integrations/issue-tracker.md) and [task manager](../integrations/task-manager.md) pages explain
what each sends and the permissions its token needs. On a server you start from an issue with
`POST /v1/projects/{slug}/initiatives/from-issue` or `one-off-tasks/from-issue`, naming it as
`owner/repository#number` or by URL, and you queue card work with `card-jobs/sync` and `card-jobs/reconcile`.

### Webhooks

Webhooks belong to one project. Managing them needs an administrator that also has `write` on the project, because a
webhook makes the server call a URL and read one of its environment variables. [Webhooks](../integrations/webhooks.md)
describes the request a receiver gets and how to verify it.

Stop the server, then start it with the signing secret:

```sh
export RALPH_WEBHOOK_SECRET="$(openssl rand -hex 32)"
ralph serve --config "$SERVER_CONFIG"
```

Give the receiver the same secret. Then, in the other terminal:

```sh
api -X POST "$API/v1/projects/recipes/webhooks" -H 'Content-Type: application/json' \
  -d '{"name": "build-bot", "url": "https://example.com/hooks/ralph", "secret_env": "RALPH_WEBHOOK_SECRET"}'
api -X POST "$API/v1/projects/recipes/webhooks/build-bot/test"
api "$API/v1/projects/recipes/webhook-deliveries"
```

The test reports a failure in its `ok` and `error` fields. A failed delivery is retried by itself.
`ralph server doctor`, run with the server's environment, warns about a webhook whose secret variable is unset and about
failed deliveries.

## Processing and reindexing

`ralph serve` does the work of `ralph process` for every project: it delivers webhooks, updates cards and issues, and
embeds text for search. See [on a server](../systems/events-and-processing.md#on-a-server). To serve without that work,
which then stays queued, start it with `--no-processor`.

Search by meaning needs a provider: [Ollama](../configuration/search-and-embeddings.md#ollama), the default, or
[Vertex AI](#embed-with-vertex-ai). Set `embeddings.provider` to `none` for keyword search. One provider serves every
project. After changing the provider, the embedding model or dimensions, or the chunking settings, rebuild the index,
with the settings the server runs with:

```sh
ralph server reindex recipes --config "$SERVER_CONFIG"
ralph server reindex --all --config "$SERVER_CONFIG"
api "$API/v1/projects/recipes/index"
```

The command only queues the text; the running server embeds it. Restart the server first, so that it embeds with the new
settings.

While Ollama cannot embed, a search by meaning answers `503` with the code `unavailable`. That answer, a search over
[MCP](../integrations/hosted-mcp.md) and the index status give a short message, which names a model that is not
installed. The Ollama URL, the connection error and Ollama's response go to the server's log only.

For an indexing failure that is not meant for clients, such as a database error, the index status says `internal error`.
The server's log has the cause.

### Embed with Vertex AI

Enable the API and grant `roles/aiplatform.user` to the server's service account, as under
[set up Vertex AI](../configuration/search-and-embeddings.md#set-up-vertex-ai). `ralph serve` reads no project config
file, so put the settings in the server's settings file, `server.yaml`, below what it already holds:

```yaml
embeddings:
  provider: vertex
  vertex:
    project: <project ID>
    location: us-central1
```

Environment variables work too: `RALPH_EMBEDDINGS__PROVIDER`, `RALPH_EMBEDDINGS__VERTEX__PROJECT` and
`RALPH_EMBEDDINGS__VERTEX__LOCATION`. With Postgres, the
[dimensions must be listed](../configuration/search-and-embeddings.md#the-postgres-store).

The server takes its credentials from its own environment, by Application Default Credentials. On Google Cloud, attach
the service account to whatever runs the server. Elsewhere, set the path of its key file where the server starts:

```sh
export GOOGLE_APPLICATION_CREDENTIALS=<path to key file>
ralph serve --config "$SERVER_CONFIG"
```

Guard that file as you would any secret. Restart the server when the variable or a setting changes.

The server starts without checking the credentials. If they are missing or refused, changes are still saved and their
text stays queued, while a search by meaning answers `503` with the code `unavailable`. That answer and the index status
give a short message; Google's own error, which can name your project and service account, goes to the server's log
only.

The server sends Google [the text of every project](../configuration/search-and-embeddings.md#what-is-sent-to-google)
and every search query, and Google [charges](../configuration/search-and-embeddings.md#cost) for them.

After switching an existing server to Vertex AI, restart it and run `ralph server reindex --all` as above.

## Network and TLS

The server speaks plain HTTP and listens on loopback, so only its own machine reaches it. An address that is not
loopback is refused unless you start it with `--allow-non-loopback`, which no setting replaces.

**Never expose the server without TLS from a reverse proxy.** Every request carries a key, and anyone who can read the
traffic can take it.

- With the proxy on the same machine, keep the server on loopback and have the proxy forward to it. You need no flag.
- With the proxy elsewhere, such as another container, listen on an address it can reach, with
  `--listen` and `--allow-non-loopback`, and let only the proxy connect to that port.

Clients then use the proxy's `https` URL as `API`.

## Back up the database

With Postgres, [backups are the database's job](postgres.md#backups); after you update ralph, run `ralph db migrate`
with the server's settings if the server asks for it, and start it again. The rest of this section is about SQLite.

Stop the server and any `ralph server` command, then copy the database with the files beside it whose names start the
same way:

```sh
mkdir -m 700 "$HOME/ralph-server/backup"
cp "$HOME/ralph-server/server.db"* "$HOME/ralph-server/backup/"
```

Keep your settings file and secrets with your usual backups; they are not in the database. To restore, stop the same
programs, remove the database and the files beside it, and put the copies back. A restore also restores keys and grants
as they were, so revoke again whatever you revoked since, and queued deliveries may be sent again.

After you [update ralph](updating.md), restart the server. The new release may upgrade the database, keeping
[a copy](updating.md#database-backups) from before.
