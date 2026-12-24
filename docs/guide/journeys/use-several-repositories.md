---
title: Use several repositories
order: 10
---

# Use several repositories

Your recipe app grows a mobile app in a second repository. You would like one plan for both.

**Today ralph runs work in one repository per project.** A project can list other repositories, and you can plan a
milestone or a one-off task into one, but its git commands work only on the project's own work tree. So to have work run
in both, give each repository its own project.

A [hosted project](../operating/hosted-server.md) is the exception: there, each clone connected with
[`ralph connect`](../reference/cli/connect.md) works the milestones of its own repository, as
[below](#in-a-connected-clone). [Connect a clone to a hosted server](../operating/connected-clone.md) sets one up.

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

A milestone or one-off task made without naming one has none. Name it by the repository's name when you create it, or
move a milestone later:

```sh
ralph milestone create <initiative ID> "Share recipes" --repo mobile
ralph milestone update <ID> --repo mobile
ralph milestone update <ID> --repo ""      # back to the primary
ralph task quick "Fix the icon" --repo mobile
ralph task convert <ID> --repo mobile
```

The agent's tools for these take a `repository` field. `milestone show` and `task show` print the repository when it is
not the primary. Once a milestone has a recorded branch, commit or pull request, its repository cannot change.

[Plan files](../systems/plan-sharing.md) carry it too, in a milestone file's `repository` field, empty for the primary
repository. That is why clones that share a plan must use the same repository names and the same primary.

## What works for another repository

For a milestone or one-off task in a repository other than the primary one:

| What | Works? |
|---|---|
| Planning, task statuses, documents, search, `ralph status` | Yes. |
| `ralph loop`, `ralph milestone reconcile`, `ralph milestone merge`, `ralph pr create` | No. ralph refuses it. |
| `ralph loop --initiative` | It stops at the milestone, unless the milestone is recorded as merged. |
| `ralph loop --initiative` with `--merge`, before the initiative has a branch | No. ralph will not create the branch. |
| `ralph sync` | It skips the milestone. |
| A milestone that depends on it, once it is finished | Its loop is refused until the merge is recorded, unless you pass `--force`. |

The refusal reads:

```text
<ID> belongs to repository "<name>", which is not the project's primary repository; git commands work on the project's own work tree only
```

A refusal changes nothing in git or the plan. If a milestone names a repository by mistake, run
`ralph milestone update <ID> --repo ""`.

## In a connected clone

The table above is for a local project. A connected clone takes the repository `remote.repository` names, primary or
not, in the place of the primary one:

- `ralph loop`, `ralph milestone reconcile`, `ralph milestone merge` and `ralph pr` work on that repository's
  milestones and one-off tasks, from its base branch, and refuse others, naming the repository they need.
- `ralph sync` brings that repository's base branch up to date and records merges of its milestones only.
- `ralph loop --initiative` stops at a milestone of another repository, naming it, unless the milestone is recorded as
  merged. Run it in a clone of that repository.
- A dependency in another repository counts as merged only once its merge is recorded.
- [Initiative branches](../concepts.md#initiative-branches) are kept in the primary repository only.

The refusal reads:

```text
<ID> belongs to repository "<name>", but this clone is of repository "<other>"; run this in a clone of "<name>"
```
