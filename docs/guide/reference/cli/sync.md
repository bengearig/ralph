---
title: ralph sync
order: 26
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph sync

The [global flags](README.md#global-flags) apply here too.

Fast-forward the base branch to its remote

```text
ralph sync [flags]
```

Brings the local base branch up to date with its remote (git.remote) by
fast-forward only. It is the base branch of the project's primary repository, or
in a connected clone of the repository remote.repository names.

Sync fetches only that one branch from that one remote, then fast-forwards the
local branch to it. It never pushes, never creates a merge commit, never
rewrites history, never deletes anything unless --delete-branches says so, and
never switches branches. A local base branch that is ahead of the remote is
left alone with a warning. If the branches have diverged, or the base branch is
checked out with uncommitted changes, sync says why and changes nothing. It
takes no action while a loop is running. In a connected clone, a milestone
another clone has claimed is not recorded as merged, nor is its initiative's
branch retired, and a warning names the claim.

--dry-run makes every check, the fetch included (which updates only the
remote-tracking branch), and prints what would happen without moving the base
branch.

Sync also retires initiative branches: once the base branch holds the work of an
initiative's branch, whether by a merge commit, a fast-forward, a squash or a
rebase, sync forgets the record, so the initiative works from the base branch
again. A finished milestone without commits of its own (with
loop.commit_per_task on) leaves nothing a squash or rebase merge could show, so
sync records it as merged when it retires the branch on the strength of the
other milestones. Pull request records on milestones are kept. A recorded branch
that does not exist locally is left alone with a warning. --dry-run reports the
branches that would be retired and records nothing.

--delete-branches removes the local branches of the milestones this sync
merged and of the initiatives it retires. Only those branches are considered,
with git's safe delete, locally only; a branch git refuses to delete (for
example a squash-merged branch git does not see as merged) is kept with a
warning.

Unless --dry-run is set, sync also records every finished milestone it finds
merged into the local base branch, so the plan knows the milestone merged.
Milestones of other repositories are skipped. Initiative branches are kept in the
primary repository only, so a clone of another one retires none.

Syncing is a person's action, so there is no MCP tool for it.

Exit codes: 0 when synced or already current, 3 when it needs a person, 1 on
errors.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--delete-branches` |  | bool | `false` | remove the local branches of the milestones this sync brought in and the initiatives it retires, with git's safe delete |
| `--dry-run` |  | bool | `false` | fetch and check, then print what would happen without moving the branch |
