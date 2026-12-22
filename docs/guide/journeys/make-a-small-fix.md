---
title: Make a small fix
order: 2
---

# Make a small fix

Someone reports that the date on an exported recipe is a day off for people far from your server. It is one change, so
it needs no initiative or milestone: record it as a [one-off task](../systems/planning.md#one-off-tasks).

## Record it

Ask the agent in Claude Code:

```
Make a one-off task: the date on an exported recipe should use the reader's time zone, not the server's.
```

It asks for whatever it needs to write a description and acceptance criteria, then creates the task and shows it. A
`/ralph:receive` for something this small offers the same.

**Decide:** does a criterion prove the bug is gone? "A test exports a recipe late in the evening, west of the server,
and gets that day's date" does. "The date is right" does not.

In a shell, you write both yourself:

```sh
ralph task quick "Use the reader's time zone on exports" \
  --description "The export header prints the server's date. Use the reader's time zone." \
  --criteria "A test for an evening export west of the server gets the reader's date."
```

The new task, say `T-1`, is `TODO`, and `ralph status` lists it under `One-off tasks`.

## Run it and merge it

```sh
ralph loop --task T-1
```

[The loop](../systems/loop.md) makes a branch for the task, works it in a fresh session and commits it. [Review the
change](review-agent-work.md). With a [provider set up](../configuration/git-and-pull-requests.md#pull-requests), open a
pull request, and after merging it run `ralph sync`:

```sh
ralph pr create --task T-1
```

Or merge it locally:

```sh
ralph milestone merge T-1
```

[Branches and pull requests](../systems/pull-requests.md) covers both.

## Start from an issue

The report may already be a GitHub issue. With the [issue tracker](../integrations/issue-tracker.md) set up, ask the
agent to receive it as a one-off, or run:

```sh
ralph receive --issue acme/recipes#42 --task
```

ralph creates a `PROPOSED` task whose description is the issue's title and body. In a terminal it then starts Claude
Code on `/ralph:articulate` for the task; otherwise it prints that command for you to type. Comments on the issue are
not read, so tell the agent anything important from them.

From there it is the same loop and merge. With write-back on, ralph keeps a comment on the issue up to date and closes
the issue once the work has merged.

## When it goes differently

| What happens | Where to go |
|---|---|
| The task comes back `BLOCKED` or `PROPOSED` | `ralph task show T-1` says why. Settle it, with `/ralph:articulate T-1` if the task was wrong, then run the loop again. See [task statuses](../systems/planning.md#task-statuses). |
| The fix turns out to be bigger than one task | [Convert the one-off](change-a-plan.md#a-one-off-grows). |
| The issue is edited after you received it | See [when the issue changes](../integrations/issue-tracker.md#when-the-issue-changes). |
| The result is not what you wanted | [Send it back](review-agent-work.md#send-work-back). |
