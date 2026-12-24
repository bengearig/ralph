---
title: ralph cards
order: 1
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph cards

The [global flags](README.md#global-flags) apply here too.

Work with the cards that mirror the plan in the task manager

```text
ralph cards [flags]
```

Subcommands:

- [ralph cards id](#ralph-cards-id): Show the store identifier that stamps this clone's cards
- [ralph cards reconcile](#ralph-cards-reconcile): Find open cards that nothing in ralph owns and cancel them on request
- [ralph cards sync](#ralph-cards-sync): Create and update the cards of existing work

## ralph cards id

Show the store identifier that stamps this clone's cards

```text
ralph cards id [flags]
```

Show the store identifier that tells this clone's cards apart from other clones' in a shared tracker
project, and where it comes from. In a connected clone it is the server's, which every clone of the
server's projects shares.

## ralph cards reconcile

Find open cards that nothing in ralph owns and cancel them on request

```text
ralph cards reconcile [flags]
```

Search the tracker for open cards that carry every configured label and classify each one. A card is an
orphan when no ralph work owns it. Without --apply nothing changes. --apply moves each orphan to the
cancelled status and needs --created-after and task_manager.jira.canceled_status; it never deletes a card
and exits with code 3 after printing the report when any card failed.

In a connected clone the server does the work: the command queues a job there, waits for it to end
and prints the report. Ctrl-C stops the wait (exit code 130), not the job.
The server's canceled_status applies there, and with --apply the line for each card is written
once the job has ended.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--apply` |  | bool | `false` | cancel the orphans instead of only listing them |
| `--created-after` |  | string |  | only cards created on or after this date, as YYYY-MM-DD |
| `--no-wait` |  | bool | `false` | in a connected clone, print the queued job's ID instead of waiting for it |

## ralph cards sync

Create and update the cards of existing work

```text
ralph cards sync [flags]
```

Create the cards that existing work is missing, retry failed ones and update stale ones, whatever the
processor is doing. It exits with code 3 after printing the report when any item failed.

In a connected clone the server does the work: the command queues a job there, waits for it to end
and prints the report. Ctrl-C stops the wait (exit code 130), not the job.
There --verbose writes its lines once the job has ended.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--include-archived` |  | bool | `false` | include archived initiatives and documents |
| `--initiative` |  | string |  | sync only this initiative, such as I-1 |
| `--no-wait` |  | bool | `false` | in a connected clone, print the queued job's ID instead of waiting for it |
| `--verbose` |  | bool | `false` | list the work already in sync and show progress on standard error |
