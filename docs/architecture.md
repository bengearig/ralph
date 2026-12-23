# Architecture

ralph is one application core with interchangeable edges. The CLI, the MCP servers, and the API server are thin
interfaces over a single application layer. Everything that touches the outside world sits behind a port, so each
adapter can be swapped by configuration. The written description of each system is in ralph's architecture document. For
using ralph, see the [user guide](guide/README.md).

## System overview

```mermaid
flowchart TB
    subgraph clients["Clients"]
        person["Person"]
        harness["Agent harness<br/>(Claude Code first)"]
        external["External systems<br/>(a future task manager app)"]
    end

    subgraph interfaces["Interfaces: thin adapters, no business rules"]
        cli["CLI"]
        mcpstdio["MCP server<br/>(stdio)"]
        mcphttp["MCP server<br/>(HTTP)"]
        api["API server<br/>(HTTP)"]
    end

    auth["Identity and access<br/>(hosted only)"]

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
    end

    subgraph ports["Ports and their adapters"]
        direction TB
        subgraph storeport["Store"]
            sqlite["SQLite"]
            postgres["Postgres"]
        end
        subgraph embedport["Embedder"]
            ollama["Local model"]
            gcp["GCP embeddings"]
            noembed["None: keyword search only"]
        end
        subgraph harnessport["Harness"]
            claude["Claude Code"]
            otherharness["More harnesses"]
        end
        subgraph execport["Loop executor"]
            localexec["Local process<br/>(from the CLI)"]
            hostedexec["Hosted worker<br/>(future)"]
        end
        subgraph vcsport["Source control and hosting"]
            git["git"]
            prhosts["Pull request hosts<br/>(GitHub, Bitbucket, ...)"]
        end
        subgraph notifyport["Notifier"]
            webhooks["Webhooks"]
            trackers["Task manager sync<br/>(Jira, ...)"]
        end
        subgraph issueport["Issue tracker"]
            ghissues["GitHub Issues"]
        end
    end

    cfg["Configuration and composition root<br/>(chooses which adapters are active)"]

    person --> cli
    person --> harness
    harness --> mcpstdio
    harness --> mcphttp
    external --> api
    webhooks -. "events out" .-> external

    cli --> svc
    cli --> planshare
    mcpstdio --> svc
    cli -. "remote mode" .-> api
    mcpstdio -. "remote mode" .-> api
    mcphttp --> auth
    api --> auth
    auth --> svc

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

Local commands and the API server build the application services in `internal/appservice`, so both take the same settings
from configuration. The server builds one for the project of each request, over one store and search index.

`ralph serve` also runs a processor for each project in its database, with the same notifiers as a local project's. Each
project has at most one pass running, a bounded number of passes run at once, and a pass takes one batch before the next
project's turn. A project's consumers are registered before its first request is served, so nothing written through the
API counts as history. That holds with the processor turned off too. On shutdown a pass starts no further item, the items
in hand have the shutdown timeout to finish, and the claims of those not finished are given back before the store closes.

Administering a server's principals, API keys, grants and projects lives in `internal/identity`. `ralph server` runs it
over the database directly, and the API's administration routes run the same operations for the calling principal. Only
the API applies the last-admin rule.

## Deployment profiles

```mermaid
flowchart LR
    subgraph local["Local"]
        l1["CLI and stdio MCP"]
        l2["SQLite in the repository"]
        l3["Local embeddings model"]
        l4["Loop in a local process"]
    end
    subgraph hosted["Hosted"]
        h1["API and HTTP MCP"]
        h2["Postgres"]
        h3["GCP embeddings"]
        h4["Loop in a hosted worker<br/>(future)"]
    end
    subgraph mixed["In between"]
        m1["Any adapter from either side,<br/>chosen in configuration"]
    end
    local --- mixed --- hosted
```

Every feature on either side is optional. Selecting an adapter in configuration is the only thing that changes between
profiles.
