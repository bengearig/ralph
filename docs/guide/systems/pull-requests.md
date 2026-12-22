---
title: Branches and pull requests
order: 5
---

# Branches and pull requests

How a milestone's branch gets reviewed and merged, and what to do when the branch and ralph's record of it disagree.
Everything here works for a [one-off task](planning.md#one-off-tasks) too, with its task ID.

```mermaid
flowchart TD
    loop["The loop creates the branch and commits each finished task"] --> how{"How do you merge?"}
    how -- "Pull request" --> create["ralph pr create"]
    create --> host["Review and merge on the hosting service"]
    host --> sync["ralph sync"]
    how -- "Locally" --> merge["ralph milestone merge"]
    sync --> done["Milestone recorded as merged"]
    merge --> done
```

Opening pull requests, merging and syncing are yours to do, in a shell. For [drift](#drift), Claude Code can help with
`/ralph:reconcile`.

## Branches and records

The [loop](loop.md) names a milestone's branch from
[`git.branch_template`](../configuration/git-and-pull-requests.md#branches-and-commits). ralph records:

- the branch;
- the base commit it started from;
- the head commit, after each session;
- each finished task's commit.

Loop commits also carry a `Ralph-Task` trailer naming the task, unless `git.commit_trailer` is off. It lets ralph find a
task's work after history is rewritten. These records live in your database and are
[not shared through the plan files](plan-sharing.md#what-is-shared).

To collect the milestones of an initiative into one pull request, use an
[initiative branch](../concepts.md#initiative-branches).

The git commands here work only on milestones of the project's primary repository.

## Drift

Drift means the branch no longer matches the record, typically after a commit by hand, a rebase, an amend, a reset or a
rename. ralph names the state:

| State | Means | The loop | `ralph pr create` and `ralph milestone merge` | To resolve |
|---|---|---|---|---|
| `unchanged` | The branch is at its recorded head. | Runs. | Go ahead. | Nothing to do. |
| `ahead` | Commits were added on top. | Lists them, records the new head and runs. | Refuse. | Review them, then [reconcile](#reconcile) with `--accept`. |
| `behind` | The branch was moved back; recorded commits are gone from it. | Refuses. | Refuse. | Restore the commits with git, or reconcile: reopen lost tasks and accept. |
| `diverged` | History was rewritten. | Refuses. | Refuse. | Reconcile with `--accept`, reopening tasks whose work is lost. |
| `unrecorded` | No head is recorded. | Runs. | Refuse. | Reconcile with `--accept`. |
| `branch_missing` | The branch does not exist locally. | Refuses. | Refuse. | Restore it with git, or reconcile with `--branch` after a rename. |
| `merged` | The work is already in the branch it merges into. | Refuses. | `pr create` refuses; `milestone merge` reports it and records it where it can. | Nothing. Plan further work in a new milestone. |

A branch with no work of its own is simply brought up to date by the loop: it is fast-forwarded when the base branch has
moved, if your working tree is clean.

A `merged` report says how ralph knows:

| Merged by | Means |
|---|---|
| `ancestry` | The branch's commits are in the history of the base. |
| `tasks` | Every finished task's work was found there, as after a [squash or rebase merge](#squash-and-rebase-merges). |
| `record` | The milestone has no commits of its own and is recorded as merged. |

## Reconcile

In Claude Code, `/ralph:reconcile <milestone ID>` explains the report, proposes what to do and applies only what you
approve. In a shell, start with the report, which changes nothing:

```sh
ralph milestone reconcile <milestone ID>
```

For each finished task, it says where the work is now:

| Match | Means |
|---|---|
| `present` | The recorded commit is still on the branch. |
| `trailer` | A commit carries the task's `Ralph-Task` trailer. |
| `patch_id` | A commit makes the same change as the recorded one. |
| `subject` | A commit has the message subject the loop would give the task. |
| `missing` | Nothing matched, so the work may be lost. |

Then apply what you decide:

```sh
ralph milestone reconcile <milestone ID> --accept
ralph milestone reconcile <milestone ID> --branch <new name> --accept
ralph milestone reconcile <milestone ID> --reopen <task ID> --reason "lost in a rebase" --accept
```

`--accept` records the branch as it is now. A task with no matching commit stays `DONE` without one, unless you reopen
it, which sends it back to `TODO` for the loop. `--accept` is refused for a `merged` branch, and for a missing one unless
`--branch` names another. The command ends with exit code 0 only when the state is `unchanged`, else 3, or 1 on an error.

## Open a pull request

Set up a [provider and its token](../configuration/git-and-pull-requests.md#pull-requests) first. Then:

```sh
ralph pr create --milestone <milestone ID> --dry-run
ralph pr create --milestone <milestone ID>
ralph pr create --task <task ID>
```

A dry run pushes nothing and calls no API. It shows the title, the description, the drift state, and warnings for what
would make the real command refuse or fail, such as a missing token.

ralph pushes the branch without force, then records and prints the pull request with one of these words:

| Printed | Means |
|---|---|
| `opened` | A new pull request was created. |
| `adopted` | An open one from this branch into the base branch already existed. |
| `exists` | One was already recorded; nothing was done. |
| `updated` | The initiative's recorded one gained commits or milestones. |

It is a draft unless [`pr.draft`](../configuration/git-and-pull-requests.md#pull-requests) is `false`. For a milestone
with a recorded pull request, the command pushes nothing: to add later commits to it, push the branch with git.

It refuses, with exit code 3, when:

| Refusal | `--force` skips it |
|---|---|
| The initiative has a branch, so use `--initiative` | No |
| The branch has [drifted](#drift) | No |
| The local base branch is behind or diverged | Yes |
| A [dependency](loop.md#dependencies) is not met | Yes |
| The milestone is not ready: it is not `DONE`, a loop is running, its branch has uncommitted changes, or a `DONE` task has no commit while `loop.commit_per_task` is on | Yes |
| The push failed | No |

Once a pull request is recorded, the readiness check is skipped but the others still apply. A task that changed no files has no commit, so
`--force` is how you open a pull request over one.

To open a new one after the old one was closed, forget the record. This changes nothing on the hosting service:

```sh
ralph pr unlink --milestone <milestone ID>
```

### For an initiative

```sh
ralph pr create --initiative <initiative ID>
ralph pr unlink --initiative <initiative ID>
```

It takes the finished milestones merged into the initiative's branch and not yet in the base branch, and records the
pull request on each. It refuses, among other things, while a milestone is unfinished or not merged into either branch.
`--force` skips that and the other readiness, dependency and staleness checks, and opens a draft when a milestone is left
out. It still needs the initiative branch, something to review, and no conflicting pull request records. Run it again
after more milestones are merged.

## Merge without a pull request

```sh
ralph milestone merge <milestone ID> --dry-run
ralph milestone merge <milestone ID>
```

This fast-forwards the base branch to the milestone's branch. It never creates a merge commit and never pushes. The
milestone must be `DONE` and `unchanged`, and the working tree clean. If the base branch has commits the milestone's
branch lacks, rebase the branch onto it, [reconcile](#reconcile), and merge again. `--delete-branch` removes the branch
afterwards.

A merge into the repository's base branch leaves you on that branch and records the milestone as merged. A merge into an
initiative's branch leaves your checkout as it is and records nothing until the work reaches the base branch.

## Sync

After a pull request is merged on the hosting service:

```sh
ralph sync --dry-run
ralph sync
```

It fetches the base branch and fast-forwards your local one to it, records the milestones it finds merged, and retires
initiative branches whose work has arrived. It never pushes, merges or switches branches. `--delete-branches` removes the
local branches it is done with, where git considers that safe.

A base branch that is ahead of the remote is left alone with a warning. One that has diverged, or cannot be fetched,
stops the command with exit code 3: reconcile it with git. The same staleness is what stops the loop and `pr create`; set
[`git.stale_base`](../configuration/git-and-pull-requests.md#remote-and-base-branch) to `sync` to have them
fast-forward a branch that is only behind.

## Squash and rebase merges

The hosting service may merge your pull request by squashing or rebasing, so the branch's commits never reach the base
branch. ralph still sees the merge when it finds every finished task there, by its `Ralph-Task` trailer or by an
identical change.

When you squash, keep the trailers in the merge message. Lines in a paragraph of their own are enough:

```text
Ralph-Task: <task ID>
Ralph-Task: <another task ID>
```

A task that changed no files has no commit to find, so add its line too.

If `ralph sync` does not record a milestone you know is merged, rebase its branch onto the updated base branch. Git drops
the commits whose changes are already there; if one conflicts for that reason, `git rebase --skip` it.

```sh
git switch <milestone branch>
git rebase <base branch>
git switch <base branch>
ralph sync
```

The branch is then part of the base branch, and ralph records the merge. Do this only when everything on the branch is
already merged.
