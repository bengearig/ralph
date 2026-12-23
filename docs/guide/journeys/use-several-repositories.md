---
title: Use several repositories
order: 10
---

# Use several repositories

Your recipe app grows a mobile app in a second repository. You would like one plan for both.

**Today ralph runs work in one repository per project.** A project can list other repositories, but ralph has no command
or tool that plans a milestone into one, and its git commands work only on the project's own work tree. So give each
repository its own project.

## One project per repository

In the mobile app's repository:

```sh
ralph init
```

Each has its own plan, documents and loop. When a feature spans both, give `/ralph:receive` each repository's part in
its own project, record the contract between them, such as the sharing API, as a document in both, and merge the side
the other relies on first. ralph does not track dependencies between projects.

## What a project knows about repositories

`ralph init` binds one repository, the **primary** one. It is named after the project, its base branch is `main` and it
has no remote URL.

```sh
ralph project show
ralph project repo list
ralph project repo add mobile --remote-url <url> --base-branch main
ralph project repo update mobile --base-branch develop
ralph project repo primary <name>
ralph project repo remove <name>
```

The agent can read this list, but has no tool that changes it; it can run the commands. The remote URL of a repository
is used to work out where to
[open its pull requests](../configuration/git-and-pull-requests.md#pull-requests). ralph does not clone it, and never
looks for another checkout.

Everyone who can read the project sees the remote URL, so ralph refuses to set one that carries credentials, a query or
a fragment. An ssh user name without a password, as in `git@github.com:owner/repo`, is allowed.

`ralph project repo remove` refuses the primary repository, and one that a milestone names.

## How a milestone's repository is chosen

A milestone that names a repository belongs to it. Every other milestone belongs to whichever repository is primary at
the time. So making another repository primary moves all those milestones to it.

Milestones made with ralph's commands, its slash commands or its MCP tools name none. The only way one comes to name a
repository is through the [plan files](../systems/plan-sharing.md): a milestone file's `repository` field, read by
`ralph plan import` or `ralph plan rebuild`. It is empty for the primary repository, and no command's output shows it.
That is why clones that share a plan must use the same repository names and the same primary.

## What works for another repository

For a milestone that names a repository other than the primary one:

| What | Works? |
|---|---|
| Planning, task statuses, documents, search, `ralph status` | Yes. |
| `ralph milestone reconcile`, `ralph milestone merge`, `ralph pr create` | No. ralph refuses it. |
| `ralph loop --initiative` with `--merge` | No. |
| `ralph sync` | It does not record the milestone as merged. |
| A milestone that depends on it, once it is finished | Its loop is refused, unless you pass `--force`. |
| `ralph loop --milestone`, or `--initiative` without `--merge` | **Do not run it.** See below. |

The refusal reads:

```text
<milestone ID> belongs to repository "<name>", which is not the project's primary repository; git commands work on the project's own work tree only
```

The first loop run of such a milestone is not refused, and neither is its dry run. It creates the branch in **this**
repository, from a branch named like the other repository's base branch, and runs the sessions and commits here. Every
later run then refuses.

If that happened, or a plan file named a repository by mistake, set `repository: ""` in the milestone's file under
`.ralph/plan/milestones/` and run `ralph plan import`. The milestone then belongs to the primary repository and the git
commands work on it again. If the commits do not belong in this repository,
[throw the work away](review-agent-work.md#throw-a-tasks-work-away) and reopen the tasks.
