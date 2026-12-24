---
title: Events and processing
order: 7
---

# Events and processing

Changing your plan does not wait for the network. The change is saved, the follow-up work is queued with it, and the
processor does that work afterwards: it delivers events to other systems and prepares new text for search. A failed item
is retried and never dropped.

```mermaid
flowchart LR
    change["You or the agent<br/>change the plan"] --> events["Events"]
    change --> text["Text to embed"]
    events --> processor["Processor"]
    text --> processor
    processor --> webhooks["Webhooks"]
    processor --> jira["Jira cards"]
    processor --> issues["GitHub issue"]
    processor --> index["Search index"]
```

## What an event is

An event is the record of one change to an initiative, milestone, task or document, saved in the same transaction as the
change, so one is never stored without the other. Its type says what happened, such as `task.status_changed` or
`milestone.merged`. A [one-off task](../concepts.md#one-off-tasks) records events for the task, not for the initiative
and milestone that hold it.

## What is delivered

| Destination | Receives | Set up with |
|---|---|---|
| [Webhooks](../integrations/webhooks.md) | A signed HTTP request for each event a subscription asks for. | `ralph webhook add` |
| [Jira cards](../integrations/task-manager.md) | Changes to initiatives, milestones and tasks, and recorded pull requests, to keep their cards in step. | `task_manager.provider: jira` |
| [Issue write-back](../integrations/issue-tracker.md#write-back) | Changes to work that came from a GitHub issue, to keep a status comment on the issue current and to close it once all that work has merged. | `issue_tracker.provider: github`, with `issue_tracker.write_back` on |
| [Search index](search.md#when-text-is-indexed) | New or changed text, to be embedded. | `embeddings.provider: ollama`, the default, or `vertex` |

Turning on Jira cards or issue write-back does not replay your history. The first pass that runs with a destination
configured only notes where the history stands, and delivery starts with what comes after.

Delivery can happen more than once, for example when ralph stops between sending a request and recording that it did. A
webhook request carries an `X-Ralph-Delivery` header that stays the same when it is sent again.

With `embeddings.provider: none`, nothing is queued for embedding. Keyword search does not depend on the processor.

## When the work is done

In Claude Code you have nothing to type, but know that ralph's MCP server only queues: what the agent changes is
delivered by the next pass.

A pass happens in two ways:

- **Automatically**, before a `ralph` command that works with your plan, such as `ralph status` or `ralph loop`.
- **With `ralph process`**, which you can leave running in another terminal.

An automatic pass runs before the command, so what that command changes itself waits for the next pass. A long command
such as `ralph loop` makes one pass when it starts and none while it runs. To have things delivered as they happen, keep
`ralph process` running.

Whatever makes the pass needs the secrets the destinations use, such as a webhook's signing secret, in its environment.

### Automatic processing

An automatic pass is limited to `processor.auto_timeout`. A failure or the timeout is a warning on standard error, and
the command still runs. `ralph process`, `ralph process status` and `ralph mcp` make no automatic pass.

What the pass had not yet taken up waits for the next one. What it had taken up and did not finish is set aside for up
to five minutes, even from `--retry-now`, and is not reported as failed. If you keep seeing the timeout warning, run
`ralph process`, or raise the limit.

Set `processor.auto: false` to turn automatic processing off.

### `ralph process`

```sh
ralph process
ralph process --once
ralph process --once --retry-now
```

| Command | Behaviour |
|---|---|
| `ralph process` | Makes a pass every `processor.interval` until you interrupt it (exit code `130`), printing a line for each pass that did anything. |
| `ralph process --once` | Makes one pass, prints its line, zeros included, and returns. |

`--retry-now` ignores the wait before a failed item is tried again. Without `--once`, it applies to the first pass only.

A pass prints a line like this:

```
processed: 2 embedded, 1 delivered, 0 failed
```

`delivered` counts finished deliveries, one for each event and destination, including those with nothing to send. With
`--json`, each printed pass is one object with `embedded`, `dispatched`, `delivered` and `failed`, where `dispatched`
counts the deliveries newly queued.

A failed item stays queued and does not make the command fail. An error from the database does.

## On a server

On a [hosted server](../operating/hosted-server.md), [`ralph serve`](../reference/cli/serve.md) processes every project
in its database, so there is no `ralph process` to run. Every `processor.interval` it makes a pass for each project,
including ones created since it started, and projects are processed side by side so that a slow receiver does not hold
up the others. Archived projects are processed too. Every project uses the server's settings, and the environment of
`ralph serve` must hold the secrets they name. Failures are logged with the project's slug and retried as below.

The server also runs the [card syncs and reconciles](../integrations/task-manager.md#sync) requested through its API, one
at a time for each project and apart from the passes, so a long one holds up no delivery. A job is run once: one with a
failed item ends as failed, with its report. One interrupted by a restart is run again. A reconcile leaves the cards of
the server's other projects alone and out of its report.

`ralph serve --no-processor`, or `server.processor: false`, turns this off. Nothing is delivered or embedded and no
card job is run; the work stays queued until `ralph serve` runs with processing on again. `ralph process` cannot do it
instead, since it does not work a database with several projects.

When the server stops it starts no new delivery, embedding or card; a card job with work left is queued again. What is
in hand has [`server.shutdown_timeout`](../configuration/server.md#server-settings) to finish. Anything still running
then is cut off, `ralph serve` exits 1, and it is tried again after a restart. A cut-off delivery may already have
reached its destination, so it can arrive twice.

After you change the embedding model or the chunking settings, run
[`ralph server reindex`](../reference/cli/server.md#ralph-server-reindex) with one project's slug or `--all`. It rebuilds
the search text and leaves the embedding to the server.

## Retries

The first retry is due 30 seconds after a failure. The wait doubles with each further failure, up to one hour. A retry
happens on the first pass after it is due.

## Seeing what is stuck

In Claude Code, ask the agent whether ralph has anything queued or failed. In a shell:

```sh
ralph process status
```

```
deliveries: 1 queued, 1 failed
index: 0 queued, 0 failed
delivery 1 webhooks task.created T-13: attempt 1, next try 07:38:07 (waiting): webhooks failed: demo (context deadline exceeded)
```

It shows how many deliveries and index items are queued and how many of those have failed, then the newest failed items
with their attempts, next try and error. `waiting` marks a next try that is still ahead. It makes no pass itself, so an
event that no pass has picked up yet is not counted. It exits `0` even when items have failed. With `--json` it prints
`queued_deliveries`, `failed_deliveries`, `queued_index`, `failed_index` and `failed`.

An automatic pass in which something fails warns you and points to this command. Fix the cause, then run
`ralph process --once --retry-now`. For webhooks, `ralph webhook deliveries --failed` shows the failures for each
subscription.

If you turn Jira cards or issue write-back off, what was queued for it stays queued and is still counted. A webhook
subscription you disable is different: it misses the events delivered while it is off.

## Settings

| Key | Default | Environment variable | Meaning |
|---|---|---|---|
| `processor.interval` | `5s` | `RALPH_PROCESSOR__INTERVAL` | Wait between passes of `ralph process` and `ralph serve`; must be positive. |
| `processor.auto` | `true` | `RALPH_PROCESSOR__AUTO` | Make a pass before commands. |
| `processor.auto_timeout` | `5s` | `RALPH_PROCESSOR__AUTO_TIMEOUT` | Longest an automatic pass may take; must be positive. |

[Processing and output](../configuration/processing-and-output.md) describes these with the log and progress settings.
