---
title: ralph milestone
order: 13
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph milestone

The [global flags](README.md#global-flags) apply here too.

Manage milestones

```text
ralph milestone [flags]
```

Subcommands:

- [ralph milestone create](#ralph-milestone-create): Add a milestone to an initiative
- [ralph milestone delete](#ralph-milestone-delete): Delete a milestone; with --force its tasks go too
- [ralph milestone list](#ralph-milestone-list): List milestones with derived status
- [ralph milestone merge](#ralph-milestone-merge): Fast-forward a finished milestone or one-off task into its base branch
- [ralph milestone reconcile](#ralph-milestone-reconcile): Compare a milestone's or one-off task's branch with its record and resolve drift
- [ralph milestone show](#ralph-milestone-show): Show a milestone and its tasks
- [ralph milestone update](#ralph-milestone-update): Edit a milestone

## ralph milestone create

Add a milestone to an initiative

```text
ralph milestone create <initiative> <title> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--depends-on` |  | stringSlice | `[]` | milestones this one depends on, e.g. M-15,M-16 (repeatable) |
| `--description` |  | string |  | what this milestone delivers |
| `--position` |  | int | `0` | order within the initiative (default: last) |
| `--repo` |  | string |  | repository the milestone belongs to, by name (default: the primary) |
| `--slug` |  | string |  | slug (default: derived from title) |

## ralph milestone delete

Delete a milestone; with --force its tasks go too

```text
ralph milestone delete <id> [flags]
```

Delete a milestone. Without --force it must have no tasks; with --force its tasks and their notes are deleted too.

To drop work you may want back, prefer "task status \<id> CANCELLED"; delete is for mistakes.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--dry-run` |  | bool | `false` | show what would be deleted without deleting |
| `--force` |  | bool | `false` | delete even when it removes more than the target or discards progressed work |
| `--yes` | `-y` | bool | `false` | skip the confirmation prompt |

## ralph milestone list

List milestones with derived status

```text
ralph milestone list [flags]
```

List milestones with derived status.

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
| `--watch` | `-w` | bool | `false` | poll and show the output again whenever it changes |

## ralph milestone merge

Fast-forward a finished milestone or one-off task into its base branch

```text
ralph milestone merge <milestone-or-task-id> [flags]
```

Fast-forwards the base branch to the branch of a milestone (M-n) or of a one-off
task (T-n), whose pull request was not merged on the hosting service. A task
that belongs to a milestone is refused with the milestone to use instead. For a
milestone of an initiative that has its own branch, that initiative branch is
fast-forwarded instead of the repository's base branch.

The milestone or task must be DONE with no drift (see ralph milestone reconcile), and
the working tree must be clean. Merging never creates a merge commit and never
pushes. If a fast-forward is not possible, merge says why; rebase the milestone's
branch onto the branch it merges into first. It takes no action while a loop is
running, and in a connected clone it refuses (exit code 3) work another clone has
claimed.

A connected clone first fetches the milestone's recorded branch from git.remote,
creating the local branch or fast-forwarding it. It refuses (exit code 3) when
the fetch fails, when the two have diverged, when the recorded head is found
neither here nor on the remote, or when the branch is checked out with
uncommitted changes. --dry-run fetches but moves no local branch.

A repository base branch is switched to and left checked out. An initiative
branch moves without switching: your checkout is left as it is, a checked-out
initiative branch is updated in place, and one checked out in another work tree
is refused.

--delete-branch removes the milestone's branch after a successful merge. For a
repository base it uses git's safe delete only; for an initiative branch it
deletes only a branch that the initiative branch contains. If the delete is
refused, the branch is kept and a warning says so. --dry-run runs every check
and prints what would happen, changing nothing.

A milestone is recorded as merged in the plan only once it is in the repository's
base branch: by a successful merge into it, or when this command finds an already
merged milestone there that is not yet recorded. Merging into an initiative
branch records nothing; ralph sync records it once the work reaches the base
branch. A dry run records nothing.

Merging is a person's action, so there is no MCP tool for it.

Exit codes: 0 on success or when the milestone is already merged, 3 when it
needs a person, 1 on errors.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--delete-branch` |  | bool | `false` | after merging, delete the milestone's branch (only when the merge target contains it) |
| `--dry-run` |  | bool | `false` | print what would happen and change nothing |

## ralph milestone reconcile

Compare a milestone's or one-off task's branch with its record and resolve drift

```text
ralph milestone reconcile <milestone-or-task-id> [flags]
```

Checks how the branch of a milestone (M-n) or of a one-off task (T-n) differs
from its recorded git state and where each DONE task's work is now, and prints
the report. A task that belongs to a milestone is refused with the milestone to
use instead. Without flags it changes nothing.

A connected clone first fetches the recorded branch from git.remote, creating
the local branch or fast-forwarding it, never resetting it. When the two have
diverged, the recorded head is found neither here nor on the remote, or the
branch is checked out with uncommitted changes, the report is followed by the
reason (exit code 3); with flags that reason is a warning, so that they can
resolve it. A failed fetch stops the command. A record another clone changed in
the meantime is left as it is (exit code 3).

Flags apply in this order: --branch points the record at an existing local
branch; --reopen sends DONE tasks whose work was lost back to TODO (--reason
is required); --accept records the branch tip, the base and each DONE task's
matched commit. A task with no matching commit stays DONE without a commit.
Everything is validated first; if anything fails, nothing is changed.

Exit codes: 0 when the branch matches its record (state unchanged), 3 when
it still needs a person, 1 on errors.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--accept` |  | bool | `false` | record the branch tip, base and matched task commits |
| `--branch` |  | string |  | point the record at this existing local branch, e.g. after a rename |
| `--reason` |  | string |  | why the tasks are reopened (required with --reopen) |
| `--reopen` |  | stringSlice | `[]` | DONE tasks to send back to TODO, e.g. T-3,T-4 (repeatable) |

## ralph milestone show

Show a milestone and its tasks

```text
ralph milestone show <id> [flags]
```

Show a milestone and its tasks.

With --watch the milestone is polled every --interval and shown again whenever it changes.
On a terminal the view is redrawn in place, lines that just changed are highlighted for three seconds,
and a footer shows the interval and the time of the last update. Otherwise, or with --json, one compact
JSON document is written per line for the first view and for every change; notices go to standard error.

With --until-done the watch ends when the milestone is finished (DONE) and fails
when it is stuck (the milestone or any of its tasks is BLOCKED).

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

## ralph milestone update

Edit a milestone

```text
ralph milestone update <id> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--depends-on` |  | stringSlice | `[]` | replace the milestones this one depends on, e.g. M-15,M-16 (repeatable) |
| `--description` |  | string |  | new description |
| `--no-depends-on` |  | bool | `false` | remove all dependencies |
| `--position` |  | int | `0` | new position |
| `--repo` |  | string |  | repository the milestone belongs to, by name ("" returns it to the primary) |
| `--title` |  | string |  | new title |
