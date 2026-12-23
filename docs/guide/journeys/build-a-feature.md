---
title: Build a feature
order: 1
---

# Build a feature

You look after a recipe app. People want to pick a few recipes and get one shopping list for them, and later send that
list to someone else. This is too much for one sitting, so you take it through the whole
[method](../concepts.md#the-method). Your project is already [set up](../integrations/claude-code.md) with `ralph init`,
its base branch is up to date and its working tree is clean.

You get a say when the work is planned, when it is detailed, when you review it and when it is merged. Merging into your
base branch is always yours.

## Say what you want

In Claude Code:

```
/ralph:receive Let people choose several recipes and get one shopping list, with the same ingredient added up.
Later they should be able to share the list with someone by a link.
```

The agent searches what ralph already knows, reads as much code as it needs and asks you questions, such as whether
people must sign in to open a shared list. Answer what you know and say what you have not decided. It records your
answers as [documents](../systems/knowledge-base.md), and your request word for word as the initiative's brief.

It then creates and shows an outline:

- initiative `I-1`, the shopping list;
  - milestone `M-1`, build the list: tasks `T-1` to `T-3`, all `PROPOSED`;
  - milestone `M-2`, share the list, which depends on `M-1`: tasks `T-4` and `T-5`.

**Decide:** is each milestone something you would review and merge on its own? Is anything missing, or there that you
did not ask for? Say what to change and the agent revises the outline.

To approve an outline before anything is created, ask for that in your request, or set
[`receive.confirm_outline`](../configuration/receive-import-and-init.md#receive).

## Detail the first milestone

```
/ralph:articulate M-1
```

The agent takes the tasks one at a time and asks about the details: are two spoons of oil and a cup of oil added up, or
listed separately? What happens to an ingredient with no quantity? For each task it writes a description and acceptance
criteria, and makes it `TODO` as soon as both are settled.

**Decide:** could someone who never saw this conversation build the task and tell that it works? Read one with
`ralph task show T-1`. If it falls short, say so, and the agent reworks it.

Leave `M-2` for later. What you learn from building the list can change how you want to share it.

## Let the loop build it

In a shell, look first, then run:

```sh
ralph loop --milestone M-1 --dry-run
ralph loop --milestone M-1
```

Each task gets a fresh session, and you watch its progress:

```text
creating ralph/build-the-list from main
▶ [1/50] T-1 Merge ingredients
✓ T-1 DONE · 12 turns · $0.21
  committed b4737d0 "T-1: Merge ingredients"
▶ [2/50] T-2 Show the list
```

When every task is done it ends with `M-1 is DONE`, names the command to run next and returns you to the branch you
started on. [The loop](../systems/loop.md) explains each way a run can end.

## Review and merge

Read the change as you would a colleague's. [Review the agent's work](review-agent-work.md) covers where to look and how
to send something back.

To have it reviewed on a hosting service, [set up a provider](../configuration/git-and-pull-requests.md#pull-requests),
then:

```sh
ralph pr create --milestone M-1 --dry-run
ralph pr create --milestone M-1
```

ralph pushes the branch and opens a draft pull request. Mark it ready, review and merge it on the service, then:

```sh
ralph sync
```

Without a hosting service, merge locally instead:

```sh
ralph milestone merge M-1
```

Either way ralph records `M-1` as merged. [Branches and pull requests](../systems/pull-requests.md) has the details,
including squash merges.

## Do the next milestone

`M-2` waited for `M-1` to be merged. Now repeat the steps for it:

```
/ralph:articulate M-2
```

```sh
ralph loop --milestone M-2
```

`/ralph:status` tells you where the whole initiative stands at any point. Once everything is merged you can
[archive it](../systems/planning.md#archive), keeping the documents later work needs.

## When it goes differently

| What happens | Where to go |
|---|---|
| A run ends with a task `BLOCKED` or `PROPOSED` | `ralph task show <task ID>` says why. See [change a plan](change-a-plan.md#a-task-comes-back). |
| The run lists suggestions | Nothing was created from them. Decide which to act on; see [suggestions](../systems/loop.md#suggestions). |
| The agent added a `PROPOSED` task the milestone requires | The milestone is not `DONE` until you articulate it and run the loop again, or cancel it. |
| The loop refuses to start | [Before the first session](../systems/loop.md#before-the-first-session) lists what it checks. |
| You want one pull request for the whole feature | Use an [initiative branch](../concepts.md#initiative-branches): `ralph loop --initiative I-1 --merge`. |
| The requirements change | [Change a plan](change-a-plan.md). |
