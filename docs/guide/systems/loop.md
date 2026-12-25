---
title: The loop
order: 4
---

# The loop

The loop works through `TODO` tasks, one fresh, headless Claude Code session each, on a branch of their own. This page
covers what a run does, why it stops and where to look afterwards. You run it in a shell; `/ralph:articulate` and
`/ralph:status` in Claude Code tell you what to run.

## What to run

```sh
ralph loop --milestone <milestone ID>
ralph loop --task <task ID>
ralph loop --initiative <initiative ID>
ralph loop --initiative <initiative ID> --merge
```

| Target | What runs |
|---|---|
| `--milestone` | The milestone's tasks, on its branch. |
| `--task` | A [one-off task](planning.md#one-off-tasks), on its own branch. For a task in a milestone, ralph names the milestone to run instead. |
| `--initiative` | The next milestone that is ready, one per run. It stops at the first one that needs you, including a finished one that is not merged. |
| `--initiative` with `--merge` | Every milestone in order, merging each into the [initiative's branch](../concepts.md#initiative-branches), until the initiative is complete or needs you. The initiative branch is not pushed. |

To see what a run would do without changing anything, add `--dry-run`, and `--show-prompt` for the first session's
prompt. A dry run reports unmerged dependencies and a stale base as warnings. It does not check the lock, your working
tree or the branch for [drift](pull-requests.md#drift). Like a real run, it fetches the base branch.

## Before the first session

The loop checks, and prepares, in this order. A failed check ends the run.

1. Your local base branch is not behind or diverged from the remote's. ralph fetches it to find out. See
   [`git.stale_base`](../configuration/git-and-pull-requests.md#remote-and-base-branch).
2. Every [dependency](#dependencies) of the milestone is merged.
3. There is an `IN_PROGRESS` or `TODO` task, or a commit still to [push](#pushing).
4. No other loop holds the [lock](#the-lock).
5. The milestone's branch is ready. A new one is created from the base branch, or from the initiative's branch when
   there is one. An existing one must pass the [drift](pull-requests.md#drift) check. Uncommitted changes are accepted
   only when you are already on that branch.

`--force` skips the first two checks and no others.

The `.ralph` directory is never counted as a change, and never committed or stashed by the loop.

## One iteration

```mermaid
flowchart TD
    pick["Take the next task and mark it IN_PROGRESS"] --> session["Fresh Claude Code session"]
    session --> suggest["Report any new suggestions"]
    suggest --> status{"Status afterwards?"}
    status -- DONE --> commit["ralph commits the changes"]
    status -- "TODO, or still IN_PROGRESS" --> retry["A failure: TODO, or BLOCKED at the stall threshold"]
    status -- "BLOCKED or PROPOSED" --> keep["Left as the agent set it"]
    commit --> head["Record the branch head"]
    retry --> head
    keep --> head
```

The next task is one left `IN_PROGRESS`, else the first `TODO` task in order. The session gets a prompt with the task's
description, acceptance criteria and notes, and reads the rest of the plan through ralph's MCP server. It ends by
setting the task's status. You can replace the prompt with
[`loop.prompt_template`](../configuration/loop-and-agent.md#loop).

For a `DONE` task, ralph commits everything changed outside `.ralph`, including new files that git does not ignore, and
records the commit. The message follows
[`git.commit_template`](../configuration/git-and-pull-requests.md#branches-and-commits). With `loop.commit_per_task`
off, nothing is committed.

If the commit fails, for example in a commit hook, the run ends and the task stays `DONE` without a commit. Fix the
cause, commit the changes on the milestone's branch yourself, then
[reconcile](pull-requests.md#reconcile) with `--accept`, before you run the loop again.

### Pushing

In a [connected clone](../operating/hosted-server.md), the loop pushes the milestone's or one-off's branch to
[`git.remote`](../configuration/git-and-pull-requests.md#remote-and-base-branch) after each task commit, so another clone
can carry on from it. It never forces, sets the branch's upstream and never prompts for credentials.
[`remote.push_after_task`](../configuration/project-and-storage.md#remote) set to `false` turns this off. A local
project's loop never pushes.

A failed push keeps the commit and its record and ends the run needing you, with git's reason. Fix the cause and run the
same milestone or task again: before any session it pushes what is left, even when there is nothing left to run.

When the run ends, ralph switches back to the branch you started on. If there are uncommitted changes, it leaves you
where they are and says so.

## Work a session finds

A session often notices more than its task asks for. Its prompt tells it to take the first of these that fits:

| What it found | What the session does |
|---|---|
| A requirement or a real bug that needs no discussion or approval, and fits in this iteration | Fixes and verifies it, and says so in a note on its task. |
| Work the milestone requires that needs no discussion, but does not fit | Adds a `PROPOSED` task to the milestone, and blocks its task if it cannot finish without the work. For a [one-off task](planning.md#one-off-tasks), it blocks the task instead. |
| Something that needs discussion or approval, without which its task cannot be finished | Blocks its task, saying what has to be decided. |
| Anything else: ideas, improvements, optional work, a large bug the milestone does not require, a decision that blocks nothing | Adds a `SUGGESTION` note to its task, saying what, where and why. |

A `PROPOSED` task added this way keeps the milestone from being `DONE`. The run then ends needing you:
[articulate](planning.md#make-a-plan) the task, or cancel it.

With your own [`loop.prompt_template`](../configuration/loop-and-agent.md#loop), these are the sessions' rules only if
your template states them.

### Suggestions

The loop reports each new suggestion as soon as its session ends, on a line starting with `◇`. When the run ends, however
it ends, it lists the suggestions made during that run with their task IDs. With `--initiative --merge` there is one list
for all the milestones it ran. With `--json`, the `suggestions` field holds them instead.

Nothing is created from a suggestion. Go through the list and decide what, if anything, becomes work. The `CLAUDE.md`
section that [`ralph init`](../integrations/claude-code.md#set-up-a-project) writes tells an agent that runs or checks a
loop for you to bring these to you, with the reasons of any blocked tasks. Run `ralph init` again to get that in a project
set up earlier. A later run does not repeat a suggestion; `ralph task show <task ID>` still shows it.

If the loop cannot read a task's notes, it warns and carries on.

## What a session may create

ralph limits what a session creates, whatever its prompt says:

| Run | The agent may add |
|---|---|
| A milestone | Tasks in that milestone, and notes. |
| A [one-off task](planning.md#one-off-tasks) | Notes. |

ralph enforces this for its MCP tools and its commands alike. In a session it refuses to create initiatives,
milestones and one-off tasks, to [convert a one-off](planning.md#convert-a-one-off), to receive an issue, and to create
or import a task anywhere but the milestone being run. Documents, notes, task edits and status changes are allowed.

The loop marks each session with the `RALPH_LOOP_SESSION` environment variable, which limits only the database the loop
is running on. So a session can still try ralph out in a temporary repository, and your own shell and Claude Code
sessions are not limited.

## Stalls and blocked tasks

A session counts as a failure when the agent hands the task back as `TODO`, or when it ends without setting a status,
whether it gave up, ran out of budget, crashed or could not start. The task goes back to `TODO` with the reason in a
note. At [`loop.stall_threshold`](../configuration/loop-and-agent.md#loop) failures it becomes `BLOCKED` instead.

A `BLOCKED` or `PROPOSED` task does not end the run. The loop carries on with the other tasks and reports these at the
end. `ralph task show <task ID>` gives the notes. See [task statuses](planning.md#task-statuses) for unblocking.

### Unfinished changes

A retry of the same task finds its earlier changes still in the working tree. Before a different task starts in the same
run, ralph stashes them, with a message naming the task and milestone. Find them with `git stash list`.

A run that ends with unfinished changes leaves them uncommitted on the milestone's branch. The next run does not stash
them, so if it starts with a different task, they end up in that task's commit. Check `git status` there before you run
again.

## How a run ends

The summary and `--json` give a stop reason for a run that got as far as the lock. The summary line is printed only
when a session ran.

| Stop reason | When | Exit code |
|---|---|---|
| `completed` | The milestone is `DONE`. | 0 |
| `needs_human` | The milestone is not `DONE` and nothing is left to run, or its branch could not be prepared or pushed without you. | 3 |
| `iteration_limit` | [`loop.max_iterations`](../configuration/loop-and-agent.md#loop) sessions ran and a task is still waiting. Run again to continue. | 3 |
| `interrupted` | You pressed Ctrl-C, or the process was told to stop. The task stays `IN_PROGRESS`, and the next run resumes it. | 130 |
| `error` | Anything else: another loop holds the lock, git or the database failed, or a session could not reach ralph's tools. | 1 |

A session that cannot reach ralph's tools ends the run at once. The task stays `IN_PROGRESS` and no failure is counted.
[Fix the connection](../operating/troubleshooting.md#ralphs-tools-are-unavailable), then run the loop again.
[Recover when stuck](../journeys/recover-when-stuck.md) walks through the other ways a run stops.

Some refusals come before the run starts, so they have no stop reason:

| Refusal | Exit code |
|---|---|
| Unmerged dependency | 3 |
| Stale or diverged base, or a base that cannot be fetched | 3 |
| Nothing to run or [push](#pushing): no `IN_PROGRESS` or `TODO` task, even if tasks are `BLOCKED` or `PROPOSED` | 1 |

### Exit codes

| Code | Means |
|---|---|
| 0 | Done. |
| 1 | An error. |
| 2 | Reserved for a feature that is not implemented. |
| 3 | A person is needed. |
| 130 | Interrupted. |

These hold for `ralph` commands generally. A command that starts an interactive session, as `ralph receive` does, can
also end with that session's exit code.

### Initiative runs

With `--initiative`, ralph sorts the milestones in order. `--dry-run` shows the result:

| Disposition | Means | What the run does |
|---|---|---|
| `merged` | Finished and merged. | Skips it. |
| `cancelled` | Every task is cancelled. | Skips it. |
| `ready` | It has work to run. | Runs it. |
| `done_unmerged` | Finished, not merged. | With `--merge`, merges it into the initiative's branch. Otherwise stops and asks for a merge. |
| `waiting` | A dependency is not met. | Stops. |
| `blocked` | It has a `BLOCKED` task. | Stops. |
| `not_ready` | It has no tasks to run, or some are `PROPOSED`. | Stops. |

The first milestone that is neither `merged` nor `cancelled` decides. A finished milestone with no commits, possible
with `loop.commit_per_task` off, cannot be merged: commit its work, then reconcile it with `--accept`.

A run ends with exit code 0 when the initiative is complete, or after finishing its one milestone, 3 when it needs you,
130 when interrupted and 1 on an error. With `--merge` and `--json`, the `result` field is `complete`, `stopped`,
`interrupted` or `error`.

## Dependencies

A milestone runs only when what it [depends on](planning.md#dependencies) is merged into the base branch. Within an
initiative that has a branch, being merged into that branch is enough. The refusal says what to do:

| State of the dependency | Met? | What to do |
|---|---|---|
| `satisfied`: finished and merged | Yes | |
| `cancelled` | Yes | |
| `not_done` | No | Run its loop. |
| `not_merged` | No | [Merge it](pull-requests.md#merge-without-a-pull-request). One from another initiative that is only on its initiative's branch needs that branch merged into the base branch. |
| `base_stale`: merged on the remote, your base branch is behind | No | `ralph sync` |
| `unknown`: no git record, or its branch is missing | No | [Reconcile it](pull-requests.md#reconcile), or use `--force`. |

## The lock

One loop runs per project at a time. The lock is `.ralph/loop.lock`. When `storage.path` points elsewhere, it is a file
beside that database, shared by every checkout that uses it. The file names the process and what it is working on.

While a loop holds it:

- a second loop is refused;
- `ralph milestone merge`, `ralph sync` and `ralph initiative drop-branch` are refused;
- `ralph pr create` refuses, unless you pass `--force`;
- ralph refuses to delete or archive what the loop is working on, and during a one-off task's run, anything.

The operating system releases the lock when the process ends, even if it is killed, so a leftover file does no harm.

## Transcripts

Progress goes to standard error as the session works. Each session also leaves two files in
`.ralph/runs/<milestone ID>/`, or `.ralph/runs/<task ID>/` for a one-off:

| File ending | Holds |
|---|---|
| `.prompt.md` | The prompt the session was given. |
| `.jsonl` | Everything the session reported, as Claude Code's stream of JSON lines. |

The names start with the date and time, then the iteration number and the task ID. They stay on your machine:
`ralph init` and `ralph connect` add `.ralph/runs/` and `.ralph/loop.lock` to `.gitignore`, and ralph
[keeps those lines there](../integrations/claude-code.md#updating-the-files). A transcript can hold anything the session
read; see [look after your data](../journeys/look-after-your-data.md#transcripts).

## Permissions and budget

Nobody can answer a permission prompt in a loop session, so a prompt is denied. The permission mode defaults to `auto`.
`bypassPermissions` lets the agent run anything unprompted: ralph warns, and you should use it only in a sandbox.

A spending cap, when set, applies to each session, not to the whole run. A session that hits it without setting a status
counts as a failure. Both settings, and the model, are under
[loop and agent](../configuration/loop-and-agent.md#harness).
[Control cost and permissions](../journeys/control-cost-and-permissions.md) helps you choose them.

## Next

[Branches and pull requests](pull-requests.md) covers what happens to the branch.
