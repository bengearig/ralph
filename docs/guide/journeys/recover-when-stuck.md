---
title: Recover when stuck
order: 5
---

# Recover when stuck

You left your recipe app's milestone `M-1` running over lunch, and it has not finished. Nothing here loses work: find
out what stopped, deal with that, and run the loop again. [Troubleshooting](../operating/troubleshooting.md) lists error
messages one by one.

## Find out where it stands

In Claude Code:

```
/ralph:status
```

In a shell, the last lines of the run say why it stopped, and these show the plan and the work tree:

```sh
ralph milestone show M-1
git status
git stash list
```

## A task is blocked

```text
✗ T-3 BLOCKED: <reason> · 12 turns · $0.21
```

`BLOCKED` means the task waits for something. Its notes say what:

```sh
ralph task show T-3
```

**Decide** what is in the way. If it is access, a token or a decision, provide it, leave a note so that the next session
knows, and unblock the task:

```sh
ralph task note T-3 "The store API token is in RECIPES_TOKEN"
ralph task status T-3 TODO
```

If the task itself is wrong, send it back to be detailed again, with `/ralph:articulate T-3`.

## A task stalled

```text
✗ T-3 BLOCKED: Stall Statute: 3 consecutive failed iterations; last: <why> · 12 turns · $0.21
```

Each attempt ended without the task being done, so ralph stopped trying. The notes hold each attempt's reason, and the
[transcripts](../systems/loop.md#transcripts) hold everything the sessions did. Common causes:

| The reason says | Look at |
|---|---|
| `starting claude: ...` | Claude Code is [not found](../operating/troubleshooting.md#claude-code-does-not-start). |
| The session exited with a code, or an error result | The transcript. It may show that the task is too big for the [spending cap](../configuration/loop-and-agent.md#harness). |
| The agent could not make a test or command pass | The acceptance criteria, and whether that command works on your machine. |

Change what made it fail before you unblock it. The count of failures starts again only when the task is `DONE`, so one
more failure blocks it again. Splitting the task, or rewording it with `/ralph:articulate`, often helps.

The failed attempts may have left uncommitted changes on the milestone's branch, or in a stash. **Decide** whether to
keep them before the next run: see [unfinished changes](../systems/loop.md#unfinished-changes).

## The loop cannot reach ralph's tools

```text
■ T-3 left IN_PROGRESS: ralph tools unavailable in the harness session: ...
```

The session could not connect to ralph's MCP server, for example because you rejected it in Claude Code or its command
does not start. No failure is counted. [Fix the
connection](../operating/troubleshooting.md#ralphs-tools-are-unavailable) and run the loop again. It resumes `T-3`.

## The branch has drifted

You fixed a typo by hand on the milestone's branch, or rebased it, and now something refuses:

```sh
ralph milestone reconcile M-1
```

This only reports. In Claude Code, `/ralph:reconcile M-1` explains the report and applies what you approve. The states
and what resolves each are under [drift](../systems/pull-requests.md#drift).

## Another loop holds the lock

```text
another ralph loop is running in this project (pid <n>, milestone M-1, started <time>)
```

A loop is still running, perhaps in another terminal or checkout. Wait for it, or stop it with Ctrl-C there. Its task
stays `IN_PROGRESS`, and the next run resumes it. A lock file left behind by a killed process does no harm, so never
delete it to get past this message: the message means a process still holds the lock.

## A task was left in progress

A run that was interrupted, or killed, leaves its task `IN_PROGRESS`. Run the loop again: it takes that task first. To
drop the task instead, move it to `TODO` and then cancel it.

## Webhooks, cards or search fall behind

A command warns that queued items failed, or a card or webhook never arrived. Your plan is saved either way. Ask the
agent whether anything is queued or failed, or:

```sh
ralph process status
```

It names the failed items and their errors. Fix the cause, such as a missing secret or a server that is down, then:

```sh
ralph process --once --retry-now
```

For search by meaning, `ralph index` embeds whatever is waiting. See
[events and processing](../systems/events-and-processing.md).

## When it goes differently

| What happens | Where to go |
|---|---|
| A task came back `PROPOSED` | [A task comes back](change-a-plan.md#a-task-comes-back). |
| The run stopped at `loop.max_iterations` | Run it again. |
| The loop refuses to start | [The loop refuses to start](../operating/troubleshooting.md#the-loop-refuses-to-start). |
| The work is `DONE` but wrong | [Send work back](review-agent-work.md#send-work-back). |
