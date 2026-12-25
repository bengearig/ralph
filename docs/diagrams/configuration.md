# Configuration

The configuration layers, how each feature selects its adapter, and what happens when a selected adapter is unavailable.

```mermaid
flowchart TD
    subgraph layers["Layers, lowest to highest precedence"]
        g1["Built-in defaults"] --> g2["Global config"] --> g3["Project config"] --> g4["Explicit --config file"] --> g5["RALPH_* environment variables"] --> g6["Command-line flags"]
    end

    g6 --> eff["Effective configuration, strictly decoded and validated"]
    secrets["Environment variables named by configuration: tokens, API keys<br/>and the Postgres connection URL"] --> comp
    eff --> comp["Composition root builds the application from the adapters it names"]

    subgraph select["Each feature selects its adapter by name"]
        st{"Store: storage.driver"}
        st -- "sqlite (default)" --> s1["SQLite file at storage.path"]
        st -- postgres --> s2["PostgreSQL 16+ with pgvector 0.8+, several projects per database<br/>storage.postgres.url_env: variable holding the URL (default RALPH_POSTGRES_URL), which is never printed<br/>storage.postgres.project: slug of the checkout's project (no default)<br/>storage.postgres.vector_dimensions: embedding lengths to index (default 768)"]
        em{"Embedder"}
        em -- "ollama (default)" --> a3["Local embedding model"]
        em -- vertex --> a4["Google Vertex AI<br/>embeddings.vertex: project and region, with Application Default Credentials"]
        em -- none --> a5["No embeddings: keyword search only"]
        hs{"Harness"}
        hs -- claude_code --> a6["Claude Code"]
        ex["Loop executor: a local process"]
        pr{"Pull request host"}
        pr -- github --> a8["GitHub"]
        pr -- bitbucket_cloud --> a9["Bitbucket Cloud"]
        tm{"Task manager"}
        tm -- jira --> a10["Jira Cloud"]
        it{"Issue tracker"}
        it -- github --> a12["GitHub Issues"]
        nt["Webhooks: added to a project,<br/>not chosen in configuration"]
    end

    comp --> conn{"remote.url set?"}
    conn -- no --> select
    conn -- yes --> srv["Connected clone: the server's project over its API replaces the store and embedder.<br/>The server's task manager, issue tracker and webhooks apply"]
    srv -- "harness and pull request host are still chosen here" --> select
    select --> check{"An operation needs an adapter: is it reachable, with its credentials present?"}
    check -- yes --> run["The operation runs"]
    check -- no --> fail["Fail fast with a clear error and no silent fallback"]

    s2 --> open{"Postgres: a command opens the store.<br/>Is it usable?"}
    open -- yes --> run
    open -- "URL variable unset, server unreachable,<br/>server or pgvector too old,<br/>or database encoding not UTF8" --> fail
    open -- "schema behind" --> behind["Fail naming ralph db migrate"]
    open -- "schema ahead" --> ahead["Fail asking to upgrade ralph"]
    open -- "a command that works in a project, with the<br/>project setting empty or naming no project<br/>(ralph init creates a missing one)" --> noproject["Fail naming storage.postgres.project"]
```

## Storage and plan settings

- `storage.driver`: `sqlite`, the default, or `postgres`.
- `storage.path`: the SQLite database file. Empty means `ralph.db` in the project's `.ralph` directory; a relative path
  is taken from the project directory. `ralph serve` and `ralph server` have no default and take a relative path from
  the working directory. `ralph db copy` reads this file whatever the driver.
- `storage.allow_unsafe_path`: opens a SQLite database on a network or virtual file system, where SQLite's locks are
  not reliable. Off by default.
- `storage.postgres.url_env`: the name of the environment variable that holds the connection URL.
- `storage.postgres.project`: the slug of the checkout's project. A server does not use it.
- `storage.postgres.vector_dimensions`: the embedding lengths that `ralph db migrate` indexes.
- `plan.dir`: the directory of the tracked plan files, relative to the project directory. `.ralph/plan` by default.

The [guide to Postgres](../guide/operating/postgres.md) covers setting it up.

## Connected clone settings

The `remote` settings make a checkout a [connected clone](../architecture.md#connected-clones), and `ralph connect` writes
them. The [configuration guide](../guide/configuration/project-and-storage.md#remote) lists each with its default.

- `remote.url`: the server's address. Setting it connects the clone. The global config file cannot set it.
- `remote.project`: the slug of the project on the server.
- `remote.key_env`: the name of the environment variable that holds the API key. The key is read only once this machine
  has approved the variable together with the URL.
- `remote.repository`: the name, in the server's project, of this clone's repository.
- `remote.push_after_task`: whether the loop pushes the milestone branch after each task.
- `remote.timeout`: the longest one request may take.

## Server settings

The `server` settings are those of `ralph serve`, which does not read a project's config file.

- `server.listen`: the `host:port` the HTTP API listens on; port 0 picks a free port. An address that is not loopback is
  refused unless the command is given `--allow-non-loopback`, which no setting can replace. TLS must then be provided by
  a reverse proxy.
- `server.read_header_timeout`, `server.read_timeout`, `server.write_timeout`, `server.idle_timeout`: the HTTP server's
  timeouts.
- `server.shutdown_timeout`: how long requests, deliveries and embeddings in flight may take to finish when the server
  stops.
- `server.max_body_bytes`: the largest request body.
- `server.public_hosts`: the host names, besides loopback ones, that the MCP endpoint answers to.
- `server.processor`: whether the server delivers events, updates cards and issues, embeds queued text and runs card jobs.
  On by default.
