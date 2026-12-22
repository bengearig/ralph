---
title: Change a plan
order: 3
---

# Change a plan

Your recipe app's shopping list is half built. Then several things happen at once: people want to tick items off, nobody
wants the printable version any more, and a task turns out to contradict another decision. The plan is meant to change.
[Planning](../systems/planning.md) has the rules; this is how it goes in practice.

Make changes between loop runs, because a running loop takes its next task from the plan as it is at that moment.

## New requirements

In Claude Code, give the initiative's ID on its own:

```
/ralph:receive I-1
```

Then say what changed: "people need to tick items off, and we are dropping printing". The agent reads the current plan,
talks it through with you, and shows the revised outline for your approval in plan mode. Nothing changes until you
approve it.

The brief keeps your original words. What you decide now is recorded in [documents](../systems/knowledge-base.md), which
later sessions read. A task that is `TODO` and whose scope changed goes back to `PROPOSED`, so finish with
`/ralph:articulate`.

**Decide:** where does the new work go? A finished task cannot be edited, so changing what it built is a new task. A
merged milestone takes no more work, so plan a new milestone.

For a small change you do not need a whole revision. Ask the agent to add, reword or reorder a task, or to record that
one milestone depends on another.

## A task comes back

A loop run ends like this:

```text
⤺ T-4 sent back to PROPOSED · 12 turns · $0.21
■ T-4 needs articulation (PROPOSED)
```

The agent decided the task was wrong or unclear instead of guessing. That is a **kickback**, and its reason is a note:

```sh
ralph task show T-4
```

**Decide** what is wrong:

| The problem is | Do this |
|---|---|
| The task's details | `/ralph:articulate T-4`, then run the loop again. |
| The split into milestones, or what you asked for | `/ralph:receive I-1`, as above. |

A `BLOCKED` task is different: it waits for something from you, such as access or a decision. Provide it, note it with
`ralph task note`, and move the task to `TODO` with `ralph task status`.
[Stalls](../systems/loop.md#stalls-and-blocked-tasks) also end in `BLOCKED`; change what made the task fail before you
unblock it.

You can send back a `TODO` task yourself:

```sh
ralph task status T-5 PROPOSED --reason "the link format is undecided"
```

## Drop work: cancel or delete

The printing task is no longer wanted. Cancel it, so that the plan still says it was considered and why:

```sh
ralph task status T-6 CANCELLED --reason "nobody prints the list"
```

The agent does the same when you revise the initiative. A `DONE` task cannot be cancelled; to undo its work, plan a task
that does so.

Delete only what should never have existed, such as a task created twice. Deleting cannot be undone, so preview it:

```sh
ralph task delete T-7 --dry-run
ralph task delete T-7
```

See [cancel, archive or delete](../systems/planning.md#cancel-archive-or-delete).

## A one-off grows

You started [a small fix](make-a-small-fix.md) as the one-off `T-8`, and it now needs more than one task. Ask the agent
to convert it, or:

```sh
ralph task convert T-8
```

The task gets a real initiative and milestone, and ralph prints their IDs. It keeps its ID, status, notes and commit,
and a finished one-off can be converted too. Then rename them and add work, or run `/ralph:receive` with the new
initiative's ID. Converting cannot be undone.

## When it goes differently

| What happens | Where to go |
|---|---|
| The initiative came from an issue that has since changed | [When the issue changes](../integrations/issue-tracker.md#when-the-issue-changes). |
| You changed commits by hand and ralph reports drift | [Reconcile](../systems/pull-requests.md#reconcile). |
| The whole initiative is no longer wanted | Cancel its remaining tasks, then [archive it](../systems/planning.md#archive). |
