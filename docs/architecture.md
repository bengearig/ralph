# Architecture

ralph is one application core with interchangeable edges. The CLI, the MCP servers, and the API server are thin
interfaces over a single application layer. Everything that touches the outside world sits behind a port, so each
adapter can be swapped by configuration. The written description of each system is in ralph's architecture document. For
using ralph, see the [user guide](guide/README.md).

The diagrams here show the whole design and mark what is not built: "future" is outside the current plans.

## System overview

```mermaid
flowchart TB
    subgraph clients["Clients"]
        person["Person"]
        harness["Agent harness<br/>(Claude Code first)"]
        external["External systems and scripts<br/>(such as a future task manager app)"]
    end

    subgraph interfaces["Interfaces: thin adapters, no business rules"]
        cli["CLI"]
        mcpstdio["MCP server<br/>(stdio)"]
        mcphttp["MCP server<br/>(HTTP)"]
        api["API server<br/>(HTTP)"]
    end

    auth["Identity and access<br/>(server only)"]

    subgraph core["Application core"]
        svc["Application services<br/>(use cases shared by every interface)"]
        projects["Projects<br/>(registry and active-project resolution)"]
        planning["Planning<br/>initiatives, milestones, tasks, notes,<br/>task state machine, Stall Statute"]
        knowledge["Knowledge base<br/>documents, imports, archive and promote"]
        search["Search<br/>chunking, indexing, ranking"]
        loopeng["Loop engine<br/>plan, iterate, stall, drift, reconcile"]
        delivery["Delivery<br/>branches, commits, pull requests, merge"]
        workflows["Workflow library<br/>(Receive, Articulate, ...)"]
        planshare["Plan sharing<br/>export, import and rebuild over plan files,<br/>shared database path"]
        events["Events<br/>domain events and outbox"]
        identityadmin["Identity administration<br/>principals, keys, grants, projects<br/>(server only)"]
    end

    subgraph ports["Ports and their adapters"]
        direction TB
        subgraph storeport["Store"]
            sqlite["SQLite"]
            postgres["Postgres with pgvector"]
        end
        subgraph embedport["Embedder"]
            ollama["Local model (Ollama, default)"]
            vertex["Google Vertex AI"]
            noembed["None: keyword search only"]
        end
        subgraph harnessport["Harness"]
            claude["Claude Code"]
            otherharness["More harnesses (future)"]
        end
        subgraph execport["Loop executor"]
            localexec["Local process<br/>(from the CLI)"]
            hostedexec["Hosted worker<br/>(future)"]
        end
        subgraph vcsport["Source control and hosting"]
            git["git"]
            prhosts["Pull request hosts<br/>(GitHub, Bitbucket Cloud)"]
        end
        subgraph notifyport["Notifier"]
            webhooks["Webhooks"]
            trackers["Task manager sync<br/>(Jira)"]
        end
        subgraph issueport["Issue tracker"]
            ghissues["GitHub Issues"]
        end
    end

    cfg["Configuration and composition root<br/>(chooses which adapters are active)"]

    person --> cli
    person --> harness
    person --> api
    harness --> mcpstdio
    harness --> mcphttp
    external --> api
    webhooks -. "events out" .-> external

    cli --> svc
    cli --> planshare
    mcpstdio --> svc
    cli -- "connected clone, ralph remote" --> api
    mcpstdio -- "connected clone" --> api
    mcphttp --> auth
    api --> auth
    auth --> svc
    auth --> storeport
    cli -- "ralph server" --> identityadmin
    api --> identityadmin
    identityadmin --> storeport

    svc --> projects
    svc --> planning
    svc --> knowledge
    svc --> search
    svc --> loopeng
    svc --> delivery
    workflows --> mcpstdio
    workflows --> mcphttp
    workflows --> claude

    planning --> events
    knowledge --> events
    loopeng --> events
    delivery --> events
    events --> webhooks
    events --> trackers
    svc -- "read an issue" --> issueport
    events -- "status comment and close" --> issueport

    planning --> storeport
    knowledge --> storeport
    projects --> storeport
    search --> storeport
    search --> embedport
    knowledge --> search
    planshare --> planning
    planshare --> knowledge
    planshare --> storeport
    planning --> search
    loopeng --> planning
    loopeng --> harnessport
    loopeng --> execport
    loopeng --> vcsport
    delivery --> planning
    delivery --> vcsport

    cfg -. "wires" .-> interfaces
    cfg -. "wires" .-> ports
```

Plan sharing covers the committed export and the shared database path, described for users in the
[guide to sharing a plan](guide/systems/plan-sharing.md). For the export, `internal/planfile` reads and writes the plan
files, `internal/planmerge` merges a resource field by field, and `internal/plansync` moves the plan between the store
and the files; import applies its changes through the application services. For a shared path, `internal/fscheck`
refuses a database on a network or virtual file system unless configuration allows it, `internal/storecheck` keeps a
checkout from silently switching databases, and the loop's lock sits beside the database file. See the
[plan sharing](diagrams/plan-sharing.md) and [export and import flow](diagrams/plan-export-import-flow.md) diagrams.

The loop marks each agent session's environment with the store and the milestone it works, and `internal/service`
limits what such a session may create in that store, so the MCP server and the CLI behave alike. In a
[connected clone](#connected-clones) the API client applies the same limit, as the server cannot see the session. See the
[loop flow](diagrams/loop-flow.md#what-a-session-may-create) diagram.

`ralph serve` serves the HTTP API, in `internal/api`, from a database that holds any number of projects. It uses the
[store](#storage) that the server's settings select, the same as local use, with the principals, API keys and grants in
it too. Routes are under `/v1`: a project's plan is under `/v1/projects/{slug}/...`, and administration covers
`/v1/principals`, `/v1/keys`, `/v1/grants` and the projects and their repository records. Every request but
`GET /v1/health` and `GET /v1/openapi.yaml` carries an API key, which names a principal; a grant gives that principal
read or write access to a project, and each event records who made the change. The
[OpenAPI description](../internal/api/openapi.yaml) lists the routes, the
[hosted request flow](diagrams/hosted-request-flow.md) shows how a request is checked, and the
[guide to running a server](guide/operating/hosted-server.md) covers operating it. The server does nothing that needs a
checkout.

Local commands and the API server build the application services in `internal/appservice`, so both take the same settings
from configuration. The server builds one for the project of each request, over one store and search index.

`ralph serve` also runs a processor for each project in its database, with the same notifiers as a local project's. Each
project has at most one pass running, a bounded number of passes run at once, and a pass takes one batch before the next
project's turn. A project's consumers are registered before its first request is served, so nothing written through the
API counts as history. That holds with the processor turned off too. On shutdown a pass starts no further item, the items
in hand have the shutdown timeout to finish, and the claims of those not finished are given back before the store closes.
The same process runs the card syncs and reconciles requested through the API, apart from the passes.

Administering a server's principals, API keys, grants and projects lives in `internal/identity`. `ralph server` runs it
over the database directly, and the API's administration routes run the same operations for the calling principal. Only
the API applies the last-admin rule.

## MCP servers

`internal/mcpserver` builds both MCP servers, so they share their tool code. Each tool needs one capability, and a server
registers the tools of the capabilities it has: reading the plan, which every server has; changing the plan; or a
checkout, for tools that need its files or git, whether or not they write. A prompt is served only when the server has
every capability its workflow needs.

`ralph mcp`, the stdio server, has them all. `ralph serve` also serves MCP over streamable HTTP, at
`/projects/{slug}/mcp` on the API's listener, outside `/v1` and the OpenAPI description. That endpoint keeps no MCP
session. It authenticates and authorizes every `POST` as the API does, then builds a server for that request alone, from
the grant and the project's state at that moment: it reads and changes the plan with a `write` grant on an active
project, and only reads with a `read` grant or on an archived project. It never has the checkout capability. Before
authentication it checks the request's host name and origin.

The hosted server words its instructions, prompts, tool descriptions and error hints for a client without a checkout. It
sends the text of an error only where the API would, or where the client's own input is at fault; anything else,
a panic included, is logged and answered as an internal error with the request ID. The
[hosted request flow](diagrams/hosted-request-flow.md#mcp-over-http) shows a request, and the
[guide to hosted MCP](guide/integrations/hosted-mcp.md) covers connecting an agent.

## Connected clones

A connected clone works on a project that a `ralph serve` holds. The CLI, the stdio MCP server and the loop still run on
the person's machine, with its checkout, git, agent harness and pull request host; the plan is on the server. A clone is
connected when `remote.url` is set. The [ralph sequence](diagrams/ralph-sequence.md#connected-clone) shows the method
from such a clone, and [project resolution](diagrams/project-resolution.md) shows how a command there finds its project.

### Application interface

The CLI and the stdio MCP server ask for the use cases through the interface in `internal/application`, which has two
adapters: the services of `internal/service` over a database, and the API client of `internal/remote`, which matches the
errors the services return, so exit codes and hints are the same. Card sync and reconcile, and the files of a plan
export, have interfaces of their own there. In a local project the CLI satisfies them over its database, and in a
connected clone the client does: card work becomes a job that the server runs, which the command waits for unless told
not to, and the exported files are written in the clone. What only works with a local database, such as processing,
indexing and plan import, the CLI reaches through one local backend, a single place to refuse it.

A connected clone opens no database and makes no processing pass, and it leaves an existing local database untouched.
`ralph mcp` there is still the stdio server, registered with the harness as in local use, and it calls the API. When it
has no usable connection it starts and every tool call reports why, except in a loop's session, where it does not start,
so that the loop counts no failure against the task.

### Settings

`ralph connect` binds the repository of the clone's git remote to the project and writes the `remote.*` settings, which
the [configuration guide](guide/configuration/project-and-storage.md#remote) lists, to the project's config file, where
they can be committed. `remote.url` is refused in the global config file. `remote.repository` names the clone's
repository in the project: the loop, drift, pull requests, merge and sync act on the milestones of that repository, as a
local project does on those of its primary one. The server's settings, not the clone's, decide what the server does,
such as when a task stalls, and which webhooks and task manager it drives. The server also reads issues, with its own
tracker.

`ralph remote` administers a server's projects, principals, keys and grants through the same client package.

### Approval and transport

As the settings can be committed, a repository could otherwise name a variable holding some other secret and a server to
send it to. So each machine approves the pair of URL and key variable before a key is sent: `ralph connect` asks, and
records the approval in a file under the user config directory that only its owner can read. A changed URL or variable
needs approval again. The server's URL is `https`, or `http` to a loopback address. The client follows no redirect,
makes each request once and keeps the key out of its errors.

### Claims

A loop's run takes the clone's loop lock and then claims its milestone, a one-off task's hidden one included, on the
server. The holder is a random ID the clone keeps in `.ralph/clone_id`, with its host's name; the server adds the
principal and the start time. The same clone may claim again, which is how a rerun takes back a claim left behind.
Another clone's run is refused, as are its merge and pull request for that work, and its sync does not record the work
as merged. The server refuses to delete, archive or convert work with a claimed milestone. A claim has no expiry: the
run releases it when it ends, and `ralph loop release` ends one left elsewhere. A local project has no claims, only the
lock.

### Pushing and fetching

With `remote.push_after_task`, on by default, the loop pushes the milestone branch after each task commit, never forced.
A failed push keeps the commit and stops the run for a person, and the next run pushes before it starts a task. Before
working a milestone with a recorded branch, the loop, drift and reconcile, merge and pull request creation fetch that
branch, creating or fast-forwarding the local one. A diverged branch, or a recorded head found neither locally nor on
the remote, needs a person. A local project's loop neither pushes nor fetches these branches.

### Unreported results

The loop notes what it has yet to report of an iteration in `.ralph/unreported.json` before it commits a task, or when
an ended session's task cannot be read, and clears the entry once the server has what it holds. When the server cannot
be reached the run stops, keeping the commit and counting no failure against the task. The next loop run in the checkout
replays the entries after claiming its own work and before starting on it, writing only what the server lacks. A result
the server now contradicts stops the run for a person and stays in the file.

`ralph connect` with a server URL adds the clone ID, unreported results, loop transcripts and loop lock to `.gitignore`,
as `ralph init` does in a connected clone; in a local project `init` adds the database, transcripts and lock. Where the
integration files are installed, the startup check that keeps them current covers these lines too, under `init.update`
and `init.ignore`. The first loop run after an upgrade may stop until a changed `.gitignore` is committed.

### Versions

The client and the server send a `Ralph-Version` header, and each refuses the other when the builds do not go together:
releases compare versions, unreleased builds compare commits, and a build with neither cannot connect. The server
accepts a request without the header, as other API clients send none.

## Storage

The store port is in `internal/store`, with a SQLite adapter in `internal/store/sqlite` and a PostgreSQL adapter, using
pgvector, in `internal/store/postgres`. `internal/storeopen` opens the one that `storage.driver` names, SQLite unless
set otherwise, and there is no fallback from one to the other. Both pass the conformance suite in
`internal/store/storetest`, the identity methods a server needs included.

Keyword search and similarity search are part of the port, so the application never loads vectors to rank them itself.
The adapters score alike, through `internal/store/similarity` and `internal/store/keyword`. SQLite scans the filtered
chunks. Postgres reads the nearest through an HNSW index for each length in `storage.postgres.vector_dimensions`, which
makes those results approximate, and scans the other lengths exactly.

A Postgres database can hold several projects, and each checkout names its own with `storage.postgres.project`.
`ralph db migrate` creates and upgrades its schema, which no other command changes, while a SQLite database is upgraded
when it is opened. A new SQLite migration therefore needs a matching Postgres one, and a
[parity test](testing.md#postgresql-tests) compares the two schemas. `ralph db copy` moves a SQLite database into an
empty Postgres one.

The [configuration guide](guide/configuration/project-and-storage.md#storage) lists the storage settings, and the
[guide to Postgres](guide/operating/postgres.md) covers running on it. See the
[configuration](diagrams/configuration.md), [search and indexing](diagrams/search-indexing.md) and
[data model](diagrams/data-model.md) diagrams.

## Doctor

`ralph doctor` checks a checkout, local or connected, and `ralph server doctor` what `ralph serve` would use.
`internal/doctor` holds the report and the checks of both, runs them in order and skips those whose prerequisite did not
pass. `internal/cli` gives it the configuration and environment and renders the report. A problem is a finding in the
report, never an error: a failure makes the command exit `3`, and a warning does not. The
[guide to doctor](guide/operating/doctor.md) covers using them.

A check only reads, and a new one has to keep to that. So doctor does not open a project or a server's database as other
commands do, which creates, migrates, records and processes. It opens SQLite with `sqlite.OpenReadOnly`, which never
migrates, and uses a store only when its schema matches the build. It only dry-runs the Postgres upgrade, does not fetch
from git, sends a hosted server only `GET` requests and is exempt from the integration freshness check.

## Deployment profiles

```mermaid
flowchart LR
    subgraph local["Local"]
        l1["CLI and stdio MCP"]
        l2["SQLite in the repository,<br/>or Postgres"]
        l3["Local embeddings model<br/>(Vertex AI can be selected)"]
        l4["Loop in a local process"]
    end
    subgraph hosted["Hosted"]
        h1["ralph serve:<br/>API server and MCP over HTTP"]
        h2["SQLite on the server's disk,<br/>or Postgres"]
        h3["Vertex AI, a local embeddings model<br/>or none"]
        h4["Loop in a hosted worker<br/>(future)"]
        h5["Connected clones: CLI, stdio MCP and loop<br/>on each person's machine"]
    end
    subgraph mixed["In between"]
        m1["Any adapter from either side,<br/>chosen in configuration"]
    end
    local --- mixed --- hosted
    pg[("Postgres with pgvector<br/>one database, several projects")]
    l1 -- "direct: one machine,<br/>or people who coordinate" --> pg
    h5 -- "API" --> h1
    h1 -- "server" --> pg
    migrate["ralph db migrate<br/>creates the extension and schema, applies migrations,<br/>builds vector indexes; never run on open"] -.-> pg
    l2 -.-> copy["ralph db copy<br/>copies a whole SQLite database into a<br/>migrated Postgres database with no project"]
    h2 -.-> copy
    copy -.-> pg
```

Every feature on either side is optional. Both sides run the same application services, with adapters chosen in
configuration; a hosted deployment is `ralph serve` over the database its settings choose.
