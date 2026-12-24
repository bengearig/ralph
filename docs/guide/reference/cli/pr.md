---
title: ralph pr
order: 16
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph pr

The [global flags](README.md#global-flags) apply here too.

Open pull requests for milestones, initiatives and one-off tasks

```text
ralph pr [flags]
```

Subcommands:

- [ralph pr create](#ralph-pr-create): Open the pull request for a milestone's, one-off task's or initiative's branch
- [ralph pr unlink](#ralph-pr-unlink): Forget a recorded pull request

## ralph pr create

Open the pull request for a milestone's, one-off task's or initiative's branch

```text
ralph pr create (--milestone M-n | --task T-n | --initiative I-n) [flags]
```

Pushes the milestone's branch to git.remote (never forced), opens the pull
request for it, and records it on the milestone.

If the milestone already records a pull request, pr create prints "exists" and
the link and does nothing else; use ralph pr unlink to open another. Otherwise
it pushes the branch (a failed push exits with code 3 and opens nothing), then
asks the provider for an open pull request from the branch into the base
branch: if there is one it is recorded and printed as "adopted", and if not a
new one is created, recorded, and printed as "opened". Rerunning after a
failure is safe.

--dry-run pushes nothing, calls no provider API, and shows the request that
would be sent, plus the recorded pull request when there is one.

A connected clone opens pull requests only for milestones and one-off tasks of
its own repository (remote.repository), from that repository's base branch and
on its remote URL, and refuses others, naming the repository they need.

Before judging the branch, a connected clone fetches it from git.remote,
creating the local branch or fast-forwarding it. It refuses (exit code 3) when
the fetch fails, when the two have diverged, when the recorded head is found
neither here nor on the remote, or when the branch is checked out with
uncommitted changes; --force does not skip this, and --dry-run moves no local
branch and reports it as a warning.

The milestone's branch must match its recorded git state: otherwise pr create
refuses (exit code 3) and points at ralph milestone reconcile. --dry-run
reports the drift instead of refusing.

It refuses (exit code 3) a milestone whose initiative has a branch: such
milestones are reviewed through the initiative's pull request. --force does not
skip this.

It also refuses (exit code 3) while a milestone this one depends on is not
merged, and while the local base branch is behind or diverged from its remote
(git.stale_base sync fast-forwards a behind branch instead); --force skips
both checks, and --dry-run reports them as warnings.

It also refuses (exit code 3) while the milestone is not ready: a loop is
running in the project, the milestone's branch is checked out with uncommitted
changes, a DONE task has no recorded commit (when loop.commit_per_task is on),
the milestone is not DONE, or, in a connected clone, another clone has claimed
it. Every reason is listed. Wait for the loop to finish and rerun, or pass
--force; --dry-run reports the reasons as warnings.
A milestone that already records a pull request is not checked.

With --task T-n the pull request is for a one-off task (one created without a
milestone, for example with ralph task quick) and is titled and described by
the task. A task that belongs to a milestone is refused with the milestone to
use instead. The dependency check does not apply to a one-off.

With --initiative I-n the pull request is from the initiative's branch (see
ralph loop --initiative --merge) into the base branch. It contains the DONE
milestones merged into that branch and not yet into the base branch, and is
recorded on each of them; no record is kept on the initiative. It is titled by
the initiative and has a section per milestone, shortened when it would be too
long. The branch is pushed without force, never fetched. Initiative branches are
kept in the primary repository only, so a clone of another one refuses (exit
code 3).

It refuses (exit code 3), listing every reason, unless the initiative has a
branch, it contains at least one milestone, every milestone that is not
cancelled is merged into one of the two branches, no loop is running, no other
clone has claimed one of its milestones, the initiative branch is not checked
out with uncommitted changes, the contained milestones' dependencies on other
initiatives are merged, and the base branch is not stale. --force skips all of
these except the need for a branch and a contained milestone, and opens a draft
when a milestone is unfinished.

Rerun it after more milestones are merged: it pushes the branch and records the
pull request on them, and prints "updated", or "exists" when there was nothing
new.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--dry-run` |  | bool | `false` | show what would happen without pushing or calling the provider |
| `--force` |  | bool | `false` | skip the unmerged-dependency check, the stale-base check, and the readiness check |
| `--initiative` |  | string |  | initiative ID with a branch, e.g. I-1 |
| `--milestone` |  | string |  | milestone ID, e.g. M-1 |
| `--task` |  | string |  | one-off task ID, e.g. T-12 |

## ralph pr unlink

Forget a recorded pull request

```text
ralph pr unlink (--milestone M-n | --task T-n | --initiative I-n) [flags]
```

Clears the pull request recorded for a milestone or one-off task, so pr create can open a new
one, for example after the old one was declined or closed. It changes nothing
on the hosting service and needs no provider, token, or network.

With --initiative I-n it clears the record from each of the initiative's
milestones that is not recorded as merged.

A connected clone clears records only of its own repository's work: it refuses
another's milestone or one-off task, and --initiative leaves them alone.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--initiative` |  | string |  | initiative ID, e.g. I-1 |
| `--milestone` |  | string |  | milestone ID, e.g. M-1 |
| `--task` |  | string |  | one-off task ID, e.g. T-12 |
