---
title: ralph initiative
order: 10
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph initiative

The [global flags](README.md#global-flags) apply here too.

Manage initiatives

```text
ralph initiative [flags]
```

Subcommands:

- [ralph initiative archive](#ralph-initiative-archive): Archive an initiative, hiding it and making it and its contents read-only
- [ralph initiative create](#ralph-initiative-create): Record newly received instructions as an initiative
- [ralph initiative delete](#ralph-initiative-delete): Delete an initiative; with --force its milestones and documents go too
- [ralph initiative drop-branch](#ralph-initiative-drop-branch): Forget an initiative's branch, keeping the git branch
- [ralph initiative list](#ralph-initiative-list): List initiatives
- [ralph initiative show](#ralph-initiative-show): Show an initiative and its progress
- [ralph initiative unarchive](#ralph-initiative-unarchive): Make an archived initiative and its contents editable again
- [ralph initiative update](#ralph-initiative-update): Edit an initiative's title, brief, parent card or sprint

## ralph initiative archive

Archive an initiative, hiding it and making it and its contents read-only

```text
ralph initiative archive <id> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--promote` |  | string |  | documents to promote to project-wide: comma-separated IDs (D-1,D-2), all, or none; required when the initiative has documents |

## ralph initiative create

Record newly received instructions as an initiative

```text
ralph initiative create <title> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--brief` |  | string |  | the instructions as received |
| `--brief-file` |  | string |  | read the brief from a file, or - for stdin |
| `--parent-card` |  | string |  | key of an existing card the initiative's card goes under, such as PROJ-123 |
| `--slug` |  | string |  | slug (default: derived from title) |
| `--sprint` |  | string |  | name of the sprint its milestone cards go to |

## ralph initiative delete

Delete an initiative; with --force its milestones and documents go too

```text
ralph initiative delete <id> [flags]
```

Delete an initiative. Without --force it must have no milestones or documents; with --force they are deleted too.

To drop work you may want back, prefer "task status \<id> CANCELLED"; delete is for mistakes.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--dry-run` |  | bool | `false` | show what would be deleted without deleting |
| `--force` |  | bool | `false` | delete even when it removes more than the target or discards progressed work |
| `--yes` | `-y` | bool | `false` | skip the confirmation prompt |

## ralph initiative drop-branch

Forget an initiative's branch, keeping the git branch

```text
ralph initiative drop-branch <id> [flags]
```

Clears the record of an initiative's branch, so its milestones work from the
repository's base branch again. The git branch is kept.

Without --force, the branch is dropped only when it holds no work that the local
base branch lacks: it has not moved from where it started, the base branch
contains it, or every finished milestone that added commits to it is merged into
the base branch, squash and rebase merges included. It is also refused while a
milestone not recorded as merged has a pull request (ralph pr unlink
--initiative clears it). It takes no action while a loop is running.

A finished milestone without commits of its own (with loop.commit_per_task on)
leaves nothing a squash or rebase merge could show. When the branch holds such
milestones and the base branch has the work of the others, they are recorded as
merged before the branch is dropped, with --force too. A failure to do so keeps
the branch, or with --force is only a warning.

Initiative branches are kept in the primary repository only, so a connected clone
of another one refuses (exit code 3).

The milestones left unmerged are listed. Their branches build on one another, so
a pull request for one of them includes earlier commits.

Dropping is a person's action, so there is no MCP tool for it.

Exit codes: 0 when dropped or the initiative has no branch, 3 when it needs a
person, 1 on errors. See ralph loop --initiative --merge for how a branch is
created.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--force` |  | bool | `false` | drop the branch even when it holds work the base branch lacks |

## ralph initiative list

List initiatives

```text
ralph initiative list [flags]
```

List initiatives.

With --watch the list is polled every --interval and shown again whenever it changes.
On a terminal the view is redrawn in place, lines that just changed are highlighted for three seconds,
and a footer shows the interval and the time of the last update. Otherwise, or with --json, one compact
JSON document is written per line for the first view and for every change; notices go to standard error.
The watch ends on interruption (exit 130), on an error, or when an initiative or milestone named by a
filter no longer exists (exit 1).

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--archived` |  | bool | `false` | include archived initiatives |
| `--interval` |  | duration | `1s` | how often to poll for changes with --watch (minimum 100ms) |
| `--watch` | `-w` | bool | `false` | poll and show the output again whenever it changes |

## ralph initiative show

Show an initiative and its progress

```text
ralph initiative show <id> [flags]
```

Show an initiative and its progress.

With --watch the initiative is polled every --interval and shown again whenever it changes.
On a terminal the view is redrawn in place, lines that just changed are highlighted for three seconds,
and a footer shows the interval and the time of the last update. Otherwise, or with --json, one compact
JSON document is written per line for the first view and for every change; notices go to standard error.

With --until-done the watch ends when the initiative is finished (every milestone is DONE or CANCELLED and at least one is DONE) and fails
when it is stuck (any task of any milestone is BLOCKED).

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

## ralph initiative unarchive

Make an archived initiative and its contents editable again

```text
ralph initiative unarchive <id> [flags]
```

## ralph initiative update

Edit an initiative's title, brief, parent card or sprint

```text
ralph initiative update <id> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--brief` |  | string |  | new brief |
| `--brief-file` |  | string |  | read the new brief from a file, or - for stdin |
| `--parent-card` |  | string |  | new parent card key; an empty value removes it |
| `--sprint` |  | string |  | new sprint name; an empty value removes it |
| `--title` |  | string |  | new title |
