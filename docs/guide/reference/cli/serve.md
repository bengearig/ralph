---
title: ralph serve
order: 23
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph serve

The [global flags](README.md#global-flags) apply here too.

Serve the HTTP API, and MCP at /projects/\<slug>/mcp

```text
ralph serve [flags]
```

Serves the HTTP API from a database until interrupted, and MCP for each
of its projects at /projects/\<slug>/mcp.

It needs no project: it reads no project config file, and --project-dir has no
effect. Settings come from the user config file, --config, RALPH\_\* environment
variables and flags.

storage.driver chooses the database: sqlite, the default, or postgres.

With sqlite it is the file at storage.path, set in the user config file, a
--config file or RALPH_STORAGE\_\_PATH, and has no default. A relative
path is taken from the working directory. It is created or migrated as needed.

With postgres the connection URL is read from the environment variable that
storage.postgres.url_env names, RALPH_POSTGRES_URL unless set otherwise. Every
project in the database is served, and storage.path and storage.postgres.project
are not used. serve never migrates the database: run "ralph db migrate" with
the server's settings before the first start, and again after an upgrade that
asks for it.

Every request but GET /v1/health and GET /v1/openapi.yaml needs an API key,
those for MCP included, sent as "Authorization: Bearer \<key>".

While it serves, it also does the work of "ralph process" for every
project: every processor.interval it delivers recorded events to webhooks, Jira
cards and issue write-back and embeds queued text, as the server's configuration
says. It also runs the card syncs and reconciles requested through the API. Every
project shares those settings, and the environment of serve must hold the
secrets they name. With --no-processor or server.processor false it does none of
that work, which stays queued.

The server listens on server.listen. An address that is not loopback is refused
without --allow-non-loopback; TLS must then be provided by a reverse proxy.

On SIGINT or SIGTERM it stops accepting requests and starting deliveries,
embeddings and cards, gives those in flight up to server.shutdown_timeout to
finish and exits 0. If any had to be cut off, it exits 1; a delivery or embedding
cut off is tried again after a restart. A card sync or reconcile that did not
finish is queued again.

Examples:

```sh
ralph serve --config /etc/ralph/server.yaml
RALPH_STORAGE__PATH=/var/lib/ralph/server.db ralph serve
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--allow-non-loopback` |  | bool | `false` | allow listening on an address that is not loopback |
| `--listen` |  | string |  | host:port to listen on (overrides server.listen) |
| `--no-processor` |  | bool | `false` | do no delivery or embedding, leaving the work queued ("ralph process" cannot do it for a database with several projects) |
