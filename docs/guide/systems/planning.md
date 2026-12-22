---
title: Planning
order: 1
---

# Planning

How you create a plan, move work through it, and change or drop it. [Concepts](../concepts.md) introduces initiatives,
milestones and tasks; this page covers the rules they follow.

## Make a plan

In [Claude Code](../integrations/claude-code.md#slash-commands):

| Command | What it does |
|---|---|
| `/ralph:receive` | Turns your instructions into an initiative with milestones and `PROPOSED` tasks. Given an initiative's ID, it revises that plan instead. |
| `/ralph:articulate` | Details the tasks of an initiative, a milestone or a task with you, and makes them `TODO`. |
| `/ralph:status` | Reports where everything stands and suggests a next step. |

For a small change, ask the agent, for example to add a task to a milestone or to reorder the tasks.

In a shell, each kind of item has its own commands:

```sh
ralph initiative create "Add a greeting" --brief-file brief.md
ralph milestone create <initiative ID> "Add the script"
ralph task create <milestone ID> "Write greet.sh"
ralph task update <task ID> --description "..." --criteria "..."
ralph task status <task ID> TODO
ralph status
```

The [CLI reference](../reference/cli/README.md) lists the flags.

## What holds what

| Item | Belongs to | Holds |
|---|---|---|
| Initiative | The project | A title, the brief, milestones and documents. |
| Milestone | An initiative | A title, a description, tasks in order and its dependencies. |
| Task | A milestone | A title, a description, acceptance criteria, a status and notes. |

Milestones are ordered within their initiative, and tasks within their milestone. Change the order with `--position` on
`ralph milestone update` or `ralph task update`. The loop first resumes a task left `IN_PROGRESS`, then takes the
`TODO` tasks in order. `ralph task next <milestone ID>` shows which one that is.

## Task statuses

[Concepts](../concepts.md#statuses) shows the statuses and the moves between them, and the
[task state machine](../../diagrams/task-state-machine.md) shows them with the status of a milestone. `ralph task show`
lists where a task can go next.

These rules apply when a task moves or changes:

- **Promotion.** A task becomes `TODO` only with a description and acceptance criteria. After that you cannot empty
  either; move the task back to `PROPOSED` first.
- **Blocking.** Only an `IN_PROGRESS` task can become `BLOCKED`, and it needs a reason.
- **Finished tasks.** A `DONE` or `CANCELLED` task cannot be edited. You can still add notes to it.
- **Reasons.** A reason given with a move is kept as a note. A move to `BLOCKED`, or back to `PROPOSED` from anywhere
  but `TODO`, is noted as a `KICKBACK`: something for you or the next articulation to deal with.
- **Stalls.** The count of failed attempts, held to
  [`loop.stall_threshold`](../configuration/loop-and-agent.md), starts again only when the task is `DONE`. A stalled
  task that you unblock is blocked again by its next failure, so change what made it fail first.

In a shell:

```sh
ralph task status <task ID> PROPOSED --reason "the error format is undecided"
ralph task note <task ID> "The team logs errors as JSON"
```

### Reopen a finished task

No ordinary move leaves `DONE`. If a milestone's branch no longer has a task's commit, for example after a rewrite of
history, [reconciling](pull-requests.md#reconcile) the milestone can send the task back to `TODO`. It asks for a reason,
and forgets the recorded commit and the failed attempts:

```sh
ralph milestone reconcile <milestone ID>
ralph milestone reconcile <milestone ID> --reopen <task ID> --reason "the commit was lost in a rebase"
```

The first command only reports what differs.

## Dependencies

A [dependency](../concepts.md#dependencies) says that a milestone needs another one's code. Tell the agent when you
plan, or set it in a shell:

```sh
ralph milestone create <initiative ID> "Document the script" --depends-on <milestone ID>
ralph milestone update <milestone ID> --depends-on <milestone ID>,<milestone ID>
ralph milestone update <milestone ID> --no-depends-on
```

`--depends-on` replaces the whole list. A milestone cannot depend on itself, and ralph refuses a cycle. A dependency is
met when the other milestone is finished and merged, or when all of its tasks are cancelled. `ralph status` shows what a
milestone is waiting on.

## One-off tasks

A [one-off task](../concepts.md#one-off-tasks) has no initiative or milestone that you see. Ask the agent for one, or:

```sh
ralph task quick "Fix the typo in the usage message" --description "..." --criteria "..."
```

Give both `--description` and `--criteria` to create it as `TODO`, or neither to create it as `PROPOSED`. It is listed
under `One-off tasks` by `ralph status` and `ralph task list`. Run it with [the loop](loop.md), then
[open its pull request](pull-requests.md#open-a-pull-request) or
[merge it locally](pull-requests.md#merge-without-a-pull-request):

```sh
ralph loop --task <task ID>
ralph pr create --task <task ID>
ralph milestone merge <task ID>
```

With an [issue tracker](../configuration/issue-tracker.md) set up, a one-off can start from an issue:

```sh
ralph receive --issue <issue> --task
```

### Convert a one-off

When a one-off turns out to need more than one task, ask the agent to convert it, or:

```sh
ralph task convert <task ID>
```

It gains a real initiative and milestone, both named after the task. The task keeps its ID, status, notes and commit.
Rename the new items with `ralph initiative update` and `ralph milestone update`, then add work as usual. You cannot
convert back, and ralph refuses while a loop is running on the task.

## Cancel, archive or delete

| To | Use | Can you undo it? |
|---|---|---|
| Drop work you no longer want | Cancel | No, but the task and its notes stay. |
| Put away an initiative | Archive | Yes. |
| Remove a mistake, such as a duplicate | Delete | No. |

### Cancel

```sh
ralph task status <task ID> CANCELLED --reason "no longer needed"
```

You can cancel a `PROPOSED`, `TODO` or `BLOCKED` task. An `IN_PROGRESS` task has to move to one of those first, and a
`DONE` task stays done. Initiatives and milestones have no status of their own: cancel their tasks. To drop part of a
plan, `/ralph:receive` with the initiative's ID does this with you.

### Archive

Archiving an initiative hides it, and everything in it, from lists, `ralph status` and search, and stops edits to it.
Ask the agent, or:

```sh
ralph initiative archive <initiative ID> --promote all
ralph initiative list --archived
ralph initiative unarchive <initiative ID>
```

If the initiative has [documents](knowledge-base.md), say which ones to keep visible by making them project-wide:
`--promote` takes `all`, `none` or a list of document IDs. Without it, ralph changes nothing and lists the documents,
suggesting the design and decision ones. Unarchiving does not move promoted documents back.

ralph refuses to archive or unarchive while a [loop](loop.md#the-lock) is running on one of the initiative's milestones.

### Delete

Deleting is permanent, and unlike editing it works on archived items too. In a shell, preview it first:

```sh
ralph initiative delete <initiative ID> --force --dry-run
ralph milestone delete <milestone ID> --dry-run
ralph task delete <task ID> --dry-run
ralph note delete <note ID> --dry-run
```

Without `--dry-run`, ralph asks you to confirm; `--yes` skips the question. It needs `--force` as well when the delete would take more with
it or lose work:

- an initiative with milestones or documents, which are deleted with it (promoted documents stay);
- a milestone with tasks, which are deleted with it;
- an `IN_PROGRESS` or `DONE` task;
- a milestone that another one depends on, or an initiative with such a milestone. The dependency is dropped.

ralph also refuses to delete what a running loop is working on. The agent is told to delete only with your agreement,
and to cancel otherwise.
