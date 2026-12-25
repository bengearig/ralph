---
title: Hosted MCP
order: 5
---

# Hosted MCP

A [hosted server](../operating/hosted-server.md) serves each project's plan to agents over MCP, the protocol Claude Code
uses for ralph's tools. The agent connects to the server with an API key, and needs no checkout and no `ralph` program
on its machine.

## Hosted endpoint or connected clone

| Use | When |
|---|---|
| The hosted endpoint, described here | You plan without a checkout, or your agent cannot run the `ralph` program. |
| A [connected clone](../operating/connected-clone.md) | You write code with [`ralph loop`](../systems/loop.md). |

Both work on the same plan, so you can plan through the endpoint and then run the loop in a clone connected to the
project. In a connected clone, do not add the endpoint: the `ralph` MCP server there already serves that plan.

## The address

Each project has its own endpoint:

```text
https://ralph.example.com/projects/recipes/mcp
```

`ralph.example.com` stands for your server and `recipes` for the project's slug. The path does not start with `/v1`,
where the server's HTTP API is. The server needs no setting to turn the endpoint on. Behind a reverse proxy it may need
[its public name](#behind-a-reverse-proxy).

## Create a key

The endpoint takes the same [API keys and grants](../operating/hosted-server.md#principals-keys-and-access) as the API.
Give the agent a principal of its own, with a grant of `write` on the project if it is to change the plan and `read` if
not. An administrator can do this from their machine, with their key in `RALPH_ADMIN_KEY`:

```sh
ralph remote principal add agent --url https://ralph.example.com
ralph remote grant set agent recipes write --url https://ralph.example.com
ralph remote key create agent --name claude-code --expires 90d --url https://ralph.example.com
```

On the server's machine, [`ralph server`](../operating/hosted-server.md#principals-keys-and-access) does the same. The
key is printed once. Keep it in your secret manager, and put it in an environment variable where you start your agent:

```sh
export RALPH_API_KEY="$(<command that prints your key>)"
```

Never write a key into a configuration file. The examples below name the variable instead.

## Add it to Claude Code

In the directory you want to plan from, which need not be a git repository:

```sh
claude mcp add --transport http ralph-hosted https://ralph.example.com/projects/recipes/mcp \
  --header 'Authorization: Bearer ${RALPH_API_KEY}'
```

Keep the single quotes. They stop your shell from putting the key in place of the variable, so that Claude Code saves
`${RALPH_API_KEY}` and reads the variable when it connects. Keep `--header` after the name and the address.

`ralph-hosted` is a name you choose. Use one other than `ralph`, which is the name of the local server that
[`ralph init`](claude-code.md#set-up-a-project) sets up. For a second project, add another server with a name of its
own, and another variable if its key differs.

`--scope` decides where the server is saved:

| Scope | Where the server is available |
|---|---|
| `local`, the default | To you, in this directory's project. |
| `user` | To you, in every directory. That includes ralph projects, where the agent then has two plans to choose from, in your sessions and in the loop's. |
| `project` | To everyone who uses the repository, through its `.mcp.json`. |

With `--scope project`, Claude Code writes this `.mcp.json`, which you can also write yourself:

```json
{
  "mcpServers": {
    "ralph-hosted": {
      "type": "http",
      "url": "https://ralph.example.com/projects/recipes/mcp",
      "headers": {
        "Authorization": "Bearer ${RALPH_API_KEY}"
      }
    }
  }
}
```

If the file already has servers, add the `ralph-hosted` entry beside them. Each person sets the variable to their own
key, and approves the server when they next start `claude`.

Check the connection from a shell that has the variable:

```sh
claude mcp list
```

A server added with `--scope project` shows as pending until you have approved it.

Then start `claude` from such a shell and ask, for example, "use ralph-hosted to show the plan's status". The
server's [workflows](#what-a-key-offers) are MCP prompts, which you run as `/mcp__ralph-hosted__status` and likewise for
the others. The `/ralph:` slash commands that `ralph init` installs are written for the local server.

## Other agent harnesses

Any MCP client that can do these can use the endpoint:

- connect with the **streamable HTTP** transport, not the older HTTP with SSE;
- send the header `Authorization: Bearer <key>` with every request, ideally reading the key from an environment variable
  or a secret store.

There is no OAuth sign-in. The server keeps no MCP session: it answers each `POST` with plain JSON, sends nothing on
its own, and answers `GET` with `405`. How you add a server and keep secrets differs from harness to harness, so see
your harness's documentation.

## What a key offers

| | `read` grant | `write` grant |
|---|---|---|
| Read and search the plan: status, initiatives, milestones, tasks, notes and documents | Yes | Yes |
| Change the plan: create, edit, archive and delete, [one-off tasks](../journeys/make-a-small-fix.md) included | No | Yes |
| Prompts | `status`, `search` | `status`, `search`, `receive`, `articulate` |

A tool the key does not allow is not listed, and calling it fails. An archived project offers what a `read` grant does,
whatever the key. The server checks the key and grant on every request, so a revoked or expired key, or a removed grant,
takes effect at once. After a change of grant, restart your agent so that it lists the tools again.

Search uses the [server's search settings](../operating/hosted-server.md#processing-and-reindexing).

## What is not offered

The server has no checkout, so it offers nothing that needs your files or git:

- importing files, and the `import` prompt;
- milestone drift and reconcile, and the `reconcile` prompt;
- the loop, pull requests, merge and sync.

`milestone_get` lists a milestone's dependencies but cannot say whether they are merged. `ralph loop` checks that in a
connected clone.

The endpoint also has no tools for issue sources, cards, events, webhooks, repositories or administration. Use a
connected clone, [`ralph remote`](../reference/cli/remote.md) or the
[HTTP API](../operating/hosted-server.md#call-the-api).

## TLS

The server speaks plain HTTP, and every request carries your key. From another machine, always connect over `https`,
through a reverse proxy that provides TLS; see [network and TLS](../operating/hosted-server.md#network-and-tls). Plain
`http` is for an agent on the server's own machine, at `http://127.0.0.1:8080/projects/recipes/mcp` unless the server
[listens elsewhere](../configuration/server.md#server-settings).

## Behind a reverse proxy

The endpoint answers only to loopback host names and those the server lists. If your proxy passes the client's `Host`
header on, add the public name to the server's settings file and restart the server:

```yaml
server:
  public_hosts: [ralph.example.com]
```

The proxy must also pass the `Authorization` header on. [Host names and
origins](../configuration/server.md#host-names-and-origins) describes what an entry may hold and which browser requests
are refused.

## When it does not connect

The server answers a refused request with an error that says why. The server's log has the same request ID.

| Status | What to check |
|---|---|
| `401` | The key. The variable may be unset where the agent started, or the key revoked or expired, or its principal disabled. |
| `403` | The host name; see [behind a reverse proxy](#behind-a-reverse-proxy). |
| `404` | The address and the project's slug, and that the key's principal has a grant on the project. Being an administrator is not one. |

If `claude mcp list` reports a missing environment variable, start `claude` from a shell that has it.
