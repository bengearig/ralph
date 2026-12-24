# Architecture

ralph is one application core with interchangeable edges. The CLI, the MCP servers, and the API server are thin
interfaces over a single application layer. Everything that touches the outside world sits behind a port, so each
adapter can be swapped by configuration. The written description of each system is in ralph's architecture document. For
using ralph, see the [user guide](guide/README.md).

The diagrams here show the whole design and mark what is not built yet: "planned" is work still to be done, and "future"
is outside the current plans.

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
        mcphttp["MCP server<br/>(HTTP, planned)"]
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
            ollama["Local model"]
            gcp["GCP embeddings (planned)"]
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
limits what such a session may create in that store, so the MCP server and the CLI behave alike. See the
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

The CLI and the stdio MCP server ask for those use cases through the interface in `internal/application`, which the
services satisfy. Card sync and reconcile, and the files of a plan export, have interfaces of their own there, which the
CLI satisfies over its database. What only works with that database, such as processing, indexing and plan import, the
CLI reaches through one local backend, a single place to refuse it.
`internal/remote` implements the same interfaces over the API, matching the errors the services return, and keeps the
record of the servers this machine has approved. `ralph connect` uses it to bind a clone's repository and write the
`remote.*` settings. In a connected clone the CLI and the stdio MCP server then use it in place of the local database,
and refuse what has no counterpart there yet. `ralph remote` administers a server through it.

`ralph serve` also runs a processor for each project in its database, with the same notifiers as a local project's. Each
project has at most one pass running, a bounded number of passes run at once, and a pass takes one batch before the next
project's turn. A project's consumers are registered before its first request is served, so nothing written through the
API counts as history. That holds with the processor turned off too. On shutdown a pass starts no further item, the items
in hand have the shutdown timeout to finish, and the claims of those not finished are given back before the store closes.
The same process runs the card syncs and reconciles requested through the API, apart from the passes.

Administering a server's principals, API keys, grants and projects lives in `internal/identity`. `ralph server` runs it
over the database directly, and the API's administration routes run the same operations for the calling principal. Only
the API applies the last-admin rule.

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

## Deployment profiles

```mermaid
flowchart LR
    subgraph local["Local"]
        l1["CLI and stdio MCP"]
        l2["SQLite in the repository,<br/>or Postgres"]
        l3["Local embeddings model"]
        l4["Loop in a local process"]
    end
    subgraph hosted["Hosted"]
        h1["API server<br/>(HTTP MCP planned)"]
        h2["SQLite on the server's disk,<br/>or Postgres"]
        h3["Local embeddings model or none<br/>(GCP embeddings planned)"]
        h4["Loop in a hosted worker<br/>(future)"]
    end
    subgraph mixed["In between"]
        m1["Any adapter from either side,<br/>chosen in configuration"]
    end
    local --- mixed --- hosted
    pg[("Postgres with pgvector<br/>one database, several projects")]
    l1 -- "direct: one machine,<br/>or people who coordinate" --> pg
    h1 -- "server" --> pg
    migrate["ralph db migrate<br/>creates the extension and schema, applies migrations,<br/>builds vector indexes; never run on open"] -.-> pg
    l2 -.-> copy["ralph db copy<br/>copies a whole SQLite database into a<br/>migrated Postgres database with no project"]
    h2 -.-> copy
    copy -.-> pg
```

Every feature on either side is optional. Both sides run the same application services, with adapters chosen in
configuration; a hosted deployment is `ralph serve` over the database its settings choose.
