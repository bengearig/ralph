---
title: ralph task
order: 25
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph task

The [global flags](README.md#global-flags) apply here too.

Manage tasks

```text
ralph task [flags]
```

Subcommands:

- [ralph task convert](#ralph-task-convert): Turn a one-off task into an initiative
- [ralph task create](#ralph-task-create): Add a task to a milestone
- [ralph task delete](#ralph-task-delete): Delete a task and its notes
- [ralph task list](#ralph-task-list): List tasks in loop order
- [ralph task next](#ralph-task-next): Show the task the loop would pick next in a milestone
- [ralph task note](#ralph-task-note): Add a note to a task
- [ralph task quick](#ralph-task-quick): Create a one-off task
- [ralph task show](#ralph-task-show): Show a task with its notes and allowed next statuses
- [ralph task status](#ralph-task-status): Move a task through the lifecycle
- [ralph task update](#ralph-task-update): Edit a task

## ralph task convert

Turn a one-off task into an initiative

```text
ralph task convert <id> [flags]
```

Turn a one-off task into an initiative. The one-off's hidden initiative and milestone become real and keep their titles and slugs, which copy the task's, so rename them afterwards with "initiative update" and "milestone update". The task, its notes, status and git record are unchanged. Conversion is one way, and is refused for a task that is not a one-off or while a loop is running on it.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--repo` |  | string |  | repository the milestone belongs to, by name ("" means the primary; default: the task's) |

## ralph task create

Add a task to a milestone

```text
ralph task create <milestone> <title> [flags]
```

Add a task to a milestone. Tasks start PROPOSED. Promote one to TODO with "task status \<id> TODO" once it has a description and acceptance criteria.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--criteria` |  | string |  | acceptance criteria: how to tell it is done |
| `--description` |  | string |  | what to do and how |
| `--position` |  | int | `0` | order within the milestone (default: last) |

## ralph task delete

Delete a task and its notes

```text
ralph task delete <id> [flags]
```

Delete a task and its notes. A task that was worked on (IN_PROGRESS or DONE) needs --force.

To drop work you may want back, prefer "task status \<id> CANCELLED"; delete is for mistakes.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--dry-run` |  | bool | `false` | show what would be deleted without deleting |
| `--force` |  | bool | `false` | delete even when it removes more than the target or discards progressed work |
| `--yes` | `-y` | bool | `false` | skip the confirmation prompt |

## ralph task list

List tasks in loop order

```text
ralph task list [flags]
```

List tasks in loop order.

With --watch the list is polled every --interval and shown again whenever it changes.
On a terminal the view is redrawn in place, lines that just changed are highlighted for three seconds,
and a footer shows the interval and the time of the last update. Otherwise, or with --json, one compact
JSON document is written per line for the first view and for every change; notices go to standard error.
The watch ends on interruption (exit 130), on an error, or when an initiative or milestone named by a
filter no longer exists (exit 1).

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--archived` |  | bool | `false` | include archived initiatives and documents, and their contents |
| `--initiative` |  | string |  | only this initiative |
| `--interval` |  | duration | `1s` | how often to poll for changes with --watch (minimum 100ms) |
| `--milestone` |  | string |  | only this milestone |
| `--status` |  | stringSlice | `[]` | only these statuses, e.g. TODO,IN_PROGRESS |
| `--watch` | `-w` | bool | `false` | poll and show the output again whenever it changes |

## ralph task next

Show the task the loop would pick next in a milestone

```text
ralph task next <milestone> [flags]
```

## ralph task note

Add a note to a task

```text
ralph task note <id> <text> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--kind` |  | string | `NOTE` | NOTE, KICKBACK, ITERATION, or SUGGESTION |

## ralph task quick

Create a one-off task

```text
ralph task quick <title> [flags]
```

Create a one-off task, for work that does not need an initiative, such as a quick bugfix. With both --description and --criteria the task is created TODO, ready for the loop; with neither it is created PROPOSED. One flag alone is refused. Only the task ID is shown.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--criteria` |  | string |  | acceptance criteria: how to tell it is done |
| `--description` |  | string |  | what to do and how |
| `--repo` |  | string |  | repository the task belongs to, by name (default: the primary) |

## ralph task show

Show a task with its notes and allowed next statuses

```text
ralph task show <id> [flags]
```

Show a task with its notes and allowed next statuses.

With --watch the task is polled every --interval and shown again whenever it changes.
On a terminal the view is redrawn in place, lines that just changed are highlighted for three seconds,
and a footer shows the interval and the time of the last update. Otherwise, or with --json, one compact
JSON document is written per line for the first view and for every change; notices go to standard error.

With --until-done the watch ends when the task is finished (DONE or CANCELLED) and fails
when it is stuck (BLOCKED).

Exit codes:

```text
0    the item finished with --until-done, or the output was closed
3    the item is stuck and needs a person (with --until-done)
130  interrupted
1    any other error, including an item that no longer exists
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--interval` |  | duration | `1s` | how often to poll for changes with --watch (minimum 100ms) |
| `--until-done` |  | bool | `false` | with --watch, exit when the item is finished; exit 3 when it is stuck |
| `--watch` | `-w` | bool | `false` | poll and show the output again whenever it changes |

## ralph task status

Move a task through the lifecycle

```text
ralph task status <id> <status> [flags]
```

Move a task through the lifecycle. Allowed moves:

```text
PROPOSED     → TODO, CANCELLED
TODO         → IN_PROGRESS, PROPOSED, CANCELLED
IN_PROGRESS  → DONE, TODO, BLOCKED, PROPOSED
BLOCKED      → TODO, PROPOSED, CANCELLED
CANCELLED    → none
DONE         → none
```

TODO requires a description and acceptance criteria; BLOCKED requires --reason.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--reason` |  | string |  | why; recorded as a note |

## ralph task update

Edit a task

```text
ralph task update <id> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--criteria` |  | string |  | new acceptance criteria |
| `--description` |  | string |  | new description |
| `--position` |  | int | `0` | new position |
| `--title` |  | string |  | new title |
