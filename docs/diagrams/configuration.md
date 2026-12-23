# Configuration

The configuration layers, how each feature selects its adapter, and what happens when a selected adapter is unavailable.

```mermaid
flowchart TD
    subgraph layers["Layers, lowest to highest precedence"]
        g1["Built-in defaults"] --> g2["Global config"] --> g3["Project config"] --> g4["Explicit --config file"] --> g5["RALPH_* environment variables"] --> g6["Command-line flags"]
    end

    g6 --> eff["Effective configuration, strictly decoded and validated"]
    secrets["Environment variables named by configuration: tokens and API keys"] --> comp
    eff --> comp["Composition root builds the application from the adapters it names"]

    subgraph select["Each feature selects its adapter by name"]
        st{"Store"}
        st -- sqlite --> a1["SQLite store"]
        st -- postgres --> a2["Postgres store"]
        em{"Embedder"}
        em -- local model --> a3["Local embedding model"]
        em -- gcp --> a4["GCP embeddings"]
        em -- none --> a5["No embeddings: keyword search only"]
        hs{"Harness"}
        hs -- claude_code --> a6["Claude Code"]
        ex{"Loop executor"}
        ex -- local process --> a7["Local process executor"]
        pr{"Pull request host"}
        pr -- github --> a8["GitHub"]
        pr -- bitbucket_cloud --> a9["Bitbucket Cloud"]
        tm{"Task manager"}
        tm -- jira --> a10["Jira Cloud"]
        it{"Issue tracker"}
        it -- github --> a12["GitHub Issues"]
        nt{"Notifier"}
        nt -- webhooks --> a11["Webhooks"]
    end

    comp --> select
    select --> check{"Every selected adapter reachable, with its credentials present?"}
    check -- yes --> run["The application runs"]
    check -- no --> fail["Fail fast with a clear error and no silent fallback"]
```

## Storage and plan settings

- `storage.path`: the database file. Empty means `ralph.db` in the project's `.ralph` directory; a relative path is taken
  from the project directory. `ralph serve` and `ralph server` have no default and take a relative path from the
  working directory.
- `storage.allow_unsafe_path`: opens a database on a network or virtual file system, where SQLite's locks are not
  reliable. Off by default.
- `plan.dir`: the directory of the tracked plan files, relative to the project directory. `.ralph/plan` by default.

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
- `server.processor`: whether the server delivers events and embeds queued text. On by default.
