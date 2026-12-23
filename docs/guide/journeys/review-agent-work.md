---
title: Review the agent's work
order: 4
---

# Review the agent's work

The loop has finished the milestone `M-1` of your recipe app, the one that builds the shopping list. A task marked
`DONE` means the agent says its criteria pass. Whether the change is good is for you to judge.

## See what happened

```sh
ralph milestone show M-1
```

This gives the branch and each task's status. Look for tasks that are not `DONE`, and for `PROPOSED` tasks the agent
added because the milestone requires them. Until you articulate or cancel those, the milestone is not finished. Go
through the run's [suggestions](../systems/loop.md#suggestions) too; they are optional work that the agent left to you.

## Read the commits

Put the branch's name, from the command above, in place of this one:

```sh
git log --oneline main..ralph/build-the-list
git diff main...ralph/build-the-list
```

There is one commit for each task that changed files, named for the task and carrying a
[`Ralph-Task` trailer](../systems/pull-requests.md#branches-and-records). To see one task's change:

```sh
git log -p --grep "Ralph-Task: T-2" ralph/build-the-list
```

Run the tests and try the feature yourself. Also check `git status` and `git stash list` for
[unfinished changes](../systems/loop.md#unfinished-changes) a run may have left behind.

## Read the notes and transcripts

Notes are the short story of a task: each attempt, and why it was handed back or blocked.

```sh
ralph task show T-2
```

The transcripts are the long one. Each session left its prompt and everything it reported in `.ralph/runs/M-1/`, on the
machine that ran the loop. The file names carry the date, the iteration and the task, so a retried task has several. To
read a session's closing message, if you have `jq`:

```sh
jq -r 'select(.type == "result") | .result' .ralph/runs/M-1/*-T-2.jsonl
```

Or ask the agent in Claude Code to read the transcript and tell you how a criterion was checked. See
[transcripts](../systems/loop.md#transcripts).

## Review it as a pull request

With a [provider set up](../configuration/git-and-pull-requests.md#pull-requests):

```sh
ralph pr create --milestone M-1 --dry-run
ralph pr create --milestone M-1
```

The dry run shows the title and description, which lists the tasks. The pull request is a
[draft](../systems/pull-requests.md#open-a-pull-request): mark it ready on the hosting service when you are satisfied,
and merge it there. ralph does not read review comments, so pass on to the agent what you want changed.

## Send work back

**Decide** which of these fits. Each leaves the milestone unmerged until you are happy.

### Fix it yourself

Commit on the milestone's branch, switch back, and have ralph record the new commits:

```sh
ralph milestone reconcile M-1 --accept
```

Until you do, `ralph pr create` and `ralph milestone merge` refuse, because the branch has
[drifted](../systems/pull-requests.md#drift).

### Have the agent fix it

A `DONE` task cannot be edited, so plan a task for the correction. Ask the agent:

```
Add a task to M-1: quantities of eggs must be rounded up, not to the nearest whole number.
```

Then detail it and run the loop again, which continues on the same branch:

```
/ralph:articulate M-1
```

```sh
ralph loop --milestone M-1
```

If the pull request is already open, push the new commits yourself; `ralph pr create` does not push again:

```sh
git push origin ralph/build-the-list
```

### Throw a task's work away

When the approach is wrong, remove the commit and have the task done again. Here `T-3` made the latest commit; resetting
to before an earlier one also drops the tasks after it, which you then reopen too. Check that `git status` is clean
first, because `git reset --hard` discards uncommitted changes.

```sh
git switch ralph/build-the-list
git reset --hard HEAD~1
git switch main
ralph milestone reconcile M-1
ralph milestone reconcile M-1 --reopen T-3 --reason "rounding eggs down loses an egg" --accept
```

The first `reconcile` only reports, and should show `T-3` as `missing`. The second makes it `TODO` again, and the next
session sees your reason in the task's notes. If the task itself needs rewording, send it to `PROPOSED` and articulate
it before you run the loop. A branch you had already pushed needs `git push --force-with-lease`.

In Claude Code, `/ralph:reconcile M-1` walks through the same choices and applies what you approve.

## When it goes differently

| What happens | Where to go |
|---|---|
| The work is a one-off task, which takes no further tasks | [Convert it](change-a-plan.md#a-one-off-grows), then add the task to its new milestone. |
| The milestone is already merged | Plan the correction as a new milestone or one-off task. See [change a plan](change-a-plan.md). |
| The review shows the plan was wrong | `/ralph:receive` with the initiative's ID. |
