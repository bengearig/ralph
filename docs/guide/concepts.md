---
title: Concepts
order: 3
---

# Concepts

The words ralph uses, and how they fit together. The [quick start](quick-start.md) shows them in action.

## The method

RALPH stands for the order work goes through:

1. **Receive** instructions: capture what is being asked, question it, and split it into milestones and tasks.
2. **Articulate** a solution: detail each task until someone with no other context could do it and check it.
3. **Loop**: an agent works the tasks one at a time, each in a fresh session.
4. **Pull request**: the finished work arrives as a change to review.
5. **Human review**: a person decides what gets merged.

Work can go backwards. A task that turns out to be wrong goes back to be articulated, and a plan that turns out to be
wrong goes back to be received. The [manifesto](../../MANIFESTO.md) says why.

In Claude Code, you receive with `/ralph:receive` and articulate with `/ralph:articulate`. The loop runs in a shell, as
`ralph loop`; see [the loop](systems/loop.md).

## Initiatives

An initiative is one set of instructions you gave, and the plan that came from it. Its **brief** is your instructions
word for word, so you can always compare the work with what you asked for. It holds milestones and documents.

An initiative you are finished with can be [archived](systems/planning.md#archive), which hides it and makes it
read-only until you unarchive it.

## Documents

A document records what the tasks should not have to repeat: architecture, design, decisions and reference material.
It belongs to one initiative or to the whole project. The agent searches them before it plans or builds, so a decision
written down once carries into later work. The [knowledge base](systems/knowledge-base.md) covers writing and importing
them.

## Milestones

A milestone is an ordered group of tasks that becomes one branch and, by default, one [pull
request](systems/pull-requests.md). Make each one something you can review on its own and that leaves the project
working. To review a whole initiative as one pull request instead, use an [initiative branch](#initiative-branches).

You do not set a milestone's status: it follows from its tasks.

| Status | When |
|---|---|
| `EMPTY` | It has no tasks. |
| `CANCELLED` | Every task is cancelled. |
| `DONE` | Every task is done or cancelled, and at least one is done. |
| `BLOCKED` | A task is blocked. |
| `IN_PROGRESS` | A task is in progress, or some are done and others remain. |
| `ARTICULATING` | A task is still proposed. |
| `READY` | Every task still to do is `TODO`. |

The first row that applies wins.

## Tasks

A task is a piece of work small enough for one agent session. It has a title, a description, acceptance criteria that
say how to tell it is done, and notes that carry what happened from one session to the next.

### Statuses

```mermaid
stateDiagram-v2
    [*] --> PROPOSED
    PROPOSED --> TODO
    PROPOSED --> CANCELLED
    TODO --> IN_PROGRESS
    TODO --> PROPOSED
    TODO --> CANCELLED
    IN_PROGRESS --> DONE
    IN_PROGRESS --> TODO
    IN_PROGRESS --> BLOCKED
    IN_PROGRESS --> PROPOSED
    BLOCKED --> TODO
    BLOCKED --> PROPOSED
    BLOCKED --> CANCELLED
    DONE --> [*]
    CANCELLED --> [*]
```

| Status | Means | What moves it on |
|---|---|---|
| `PROPOSED` | Planned, not yet detailed. | Articulating it makes it `TODO`, which needs a description and acceptance criteria. |
| `TODO` | Ready for the loop. | The loop picks it up. You can send it back to `PROPOSED` to rework it. |
| `IN_PROGRESS` | A session is working on it. | The agent marks it `DONE`, hands it back as `TODO`, `BLOCKED` or `PROPOSED`, or ends without finishing, which returns it to `TODO`. |
| `BLOCKED` | It needs a person. The reason is recorded. | Once you have dealt with the reason, move it to `TODO` or `PROPOSED`. |
| `DONE` | Finished and checked. | Nothing. |
| `CANCELLED` | Dropped. | Nothing. |

Each time a task goes from `IN_PROGRESS` back to `TODO` counts as a failure. When the count reaches
[`loop.stall_threshold`](configuration/loop-and-agent.md#loop), the task becomes `BLOCKED` instead, so the loop does not
keep spending on it.

The one way out of `DONE` is [reconciling](systems/planning.md#reopen-a-finished-task) a milestone whose branch has
lost the task's commit: it can reopen the task as `TODO`.

To move a task yourself, ask the agent, or use `ralph task status`. Cancel work you no longer want rather than deleting
it, which you can do while a task is `PROPOSED`, `TODO` or `BLOCKED`; deleting is for mistakes such as duplicates.

## One-off tasks

A small job, such as a quick bug fix, does not need an initiative. Ask the agent for a one-off task, or create one with
`ralph task quick`. With a description and acceptance criteria it starts as `TODO`; with neither it starts as
`PROPOSED`. It gets its own branch and pull request:

```sh
ralph loop --task <ID>
```

If it grows, `ralph task convert` turns it into an initiative. See
[one-off tasks in planning](systems/planning.md#one-off-tasks).

## IDs

Initiatives are numbered `I-1`, `I-2` and so on, milestones `M-`, tasks `T-` and documents `D-`. Use these IDs in slash
commands, on the command line and when you talk to the agent.

An ID belongs to the database that issued it. Where clones share a plan through files, the same item can have a
different number in another clone.

## Dependencies

A milestone can depend on others, in the same initiative or another, when it needs their code. Until those are merged
into the base branch, the loop and `ralph pr create` refuse to run it. The order of milestones alone does not make one
depend on another. Within an initiative that has a [branch](#initiative-branches), being merged into that branch is
enough; milestones of other initiatives still wait for the base branch.

Record a [dependency](systems/planning.md#dependencies) when you plan, by telling the agent, or later with
`ralph milestone update` and `--depends-on`.

## Initiative branches

An initiative branch collects the milestones of one initiative, so they are reviewed as a single pull request. Create it
by running the loop with `--merge`, in a shell:

```sh
ralph loop --initiative <ID> --merge
```

ralph creates the branch from your local base branch (usually `main`), then runs each ready milestone, merges it into the
branch and goes on to the next, until the initiative is complete or something needs you. Deal with what it reports and run
it again. Add `--dry-run` to see the next step first. Your checkout stays on the branch you started on, and nothing is
pushed. ralph names the branch from the `git.initiative_branch_template` setting.

It will not create the branch while a milestone belongs to a repository other than the primary one, or records a pull
request that is not merged into the base branch. `ralph pr unlink --milestone <ID>` forgets such a record.

While the initiative has its branch:

- its milestone branches start from it, and `ralph milestone merge` merges into it;
- `ralph pr create --milestone` is refused for its milestones;
- a milestone merged into it is not yet merged as far as the rest of the plan is concerned. That waits until the work
  reaches the base branch, and so does anything that follows from a merge, such as closing an issue;
- the record of the branch stays in your clone, and is not shared with [the plan files](#where-the-plan-is-stored).

### Open the pull request

```sh
ralph pr create --initiative <ID>
```

ralph pushes the initiative branch and opens one pull request into the base branch, using the same
[settings](quick-start.md#open-a-pull-request) as a milestone's. It refuses while a milestone is unfinished; `--force`
opens a draft without it. After merging further milestones, run the command again to push them to the same pull request.
`ralph pr unlink --initiative <ID>` forgets the pull request, so that a new one can be opened.

After the pull request is merged, run `ralph sync`. It records the milestones as merged and retires the initiative
branch, keeping the git branch unless you pass `--delete-branches`. Without a hosting service, merge the initiative
branch into the base branch with git, then run `ralph sync`.

### When the base branch moves

Before starting a milestone, the loop brings the initiative branch up to date. If the branch has no commits of its own,
ralph fast-forwards it. If both have new commits, the loop stops, and `--force` does not skip this: ralph never creates a
merge commit, so merge the base branch in yourself, then run the loop again:

```sh
git switch <initiative branch>
git merge <base branch>
```

### Drop the branch

```sh
ralph initiative drop-branch <ID>
```

The initiative works from the base branch again, and the git branch is kept. ralph refuses while the branch holds work
the local base branch lacks, or a pull request is still recorded; `--force` drops it anyway. It also refuses while a loop
is running, which `--force` does not change. The milestones it lists as
unmerged build on one another, so a pull request for one of them includes earlier commits. To start an initiative branch
again, first delete or rename a kept git branch that has commits the base branch lacks.

## Where the plan is stored

The plan lives in a database, `.ralph/ralph.db` in the project's directory unless `storage.path` says otherwise, or in
[Postgres](operating/postgres.md). It is not committed to git, so a fresh clone starts without it, and it is yours to
[back up](operating/updating.md#database-backups). The agent reaches it through ralph's MCP server, and you through the
`ralph` command.

To share a plan between clones, `ralph plan` writes it to files under `.ralph/plan` that you commit, and merges other
people's changes back in. See [plan sharing](systems/plan-sharing.md).
