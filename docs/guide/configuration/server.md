---
title: Server
order: 9
---

# Server

The settings of [`ralph serve`](../reference/cli/serve.md), which serves the HTTP API. To run one, see
[Hosted server](../operating/hosted-server.md).

One server holds any number of projects, and the settings that shape a project's plan, such as `loop.stall_threshold`,
`search.limit`, `embeddings`, `task_manager` and [`issue_tracker`](issue-tracker.md), apply to every one of them.
The server reads issues with its own tracker token, from its own environment.

`ralph serve` reads no project config file, so `server` in `.ralph/config.yaml` has no effect on it. Its settings come
from the built-in defaults, the user config file (the [global file](README.md#config-files)), the `--config` file,
`RALPH_*` environment variables and flags; see [Layers](README.md#layers). For example:

```sh
export RALPH_SERVER__LISTEN=127.0.0.1:9000
```

## Server settings

| Key | Default | Meaning |
|---|---|---|
| `server.listen` | `127.0.0.1:8080` | `host:port` with a port from 0 to 65535; port 0 picks a free port, which the start-up log line names. A host other than `localhost` or a loopback IP address needs the `--allow-non-loopback` flag, which no setting replaces, and TLS from a reverse proxy. |
| `server.read_header_timeout` | `10s` | The longest reading a request's headers may take. A positive duration. |
| `server.read_timeout` | `30s` | The longest reading a whole request, body included, may take. A positive duration. |
| `server.write_timeout` | `60s` | The longest from the end of a request's headers to the end of the response. A positive duration. |
| `server.idle_timeout` | `120s` | How long an idle keep-alive connection stays open. A positive duration. |
| `server.shutdown_timeout` | `15s` | How long requests, deliveries and embeddings in flight may take to finish when the server stops. Any still running are then cut off, and `ralph serve` exits 1. A positive duration. |
| `server.max_body_bytes` | `4194304` | The largest request body, in bytes. At least 1. |
| `server.public_hosts` | `[]` | The hosts, besides loopback ones, that the MCP endpoint answers to; see [host names and origins](#host-names-and-origins). |
| `server.processor` | `true` | `true` or `false`. `false` delivers no events, embeds nothing and runs no card jobs while serving; the work stays [queued](../systems/events-and-processing.md#on-a-server). |

## Host names and origins

The [MCP endpoint](../integrations/hosted-mcp.md), `/projects/{slug}/mcp`, accepts a request only if its `Host` header
names `localhost`, a loopback IP address or an entry of `server.public_hosts`. Any other is answered `403` with the code
`forbidden`, which protects against DNS rebinding. Behind a reverse proxy that passes the client's `Host` on, list the
public name:

```yaml
server:
  public_hosts: [ralph.example.com]
```

An entry is a host name or IP address, an IPv6 one in brackets, optionally with `:port`, and no scheme, path or
wildcard. Names are compared without regard to case. An entry without a port matches any port. A client leaves the
default port of `http` or `https` out of `Host`, so give an entry that port only if the client states it. In the
environment, separate entries with commas and no spaces:

```sh
export RALPH_SERVER__PUBLIC_HOSTS=ralph.example.com,ralph.internal:8443
```

The endpoint also refuses, with `403`, a browser's cross-origin request, judged by its `Sec-Fetch-Site` header, or by
`Origin` when there is none. A client that sends neither is not affected. The setting and these checks apply to the MCP
endpoint only.

## Flags and the database

`--listen` overrides `server.listen`, and `--no-processor` turns `server.processor` off.

No flag names the database. [`storage.driver`](project-and-storage.md#storage) chooses it, from your user config file,
the `--config` file or the environment:

- With `sqlite`, the default, it is a file with no default here: `ralph serve` needs `storage.path`.
- With `postgres`, the connection URL comes from the environment variable that `storage.postgres.url_env` names, and
  the database must have been [migrated](../operating/postgres.md#run-a-server-on-postgres).

The [`ralph server`](../reference/cli/server.md) commands, which administer the same database directly, choose it the
same way. For example, with `storage.path` or the Postgres driver set in `/etc/ralph/server.yaml`:

```sh
ralph serve --config /etc/ralph/server.yaml --listen 127.0.0.1:9000
```
