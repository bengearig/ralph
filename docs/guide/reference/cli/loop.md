---
title: ralph loop
order: 10
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph loop

The [global flags](README.md#global-flags) apply here too.

Run the RALPH loop over a milestone's tasks or a one-off task

```text
ralph loop (--milestone M-n | --initiative I-n [--merge] | --task T-n) [flags]
```

Runs one fresh, headless harness session per task on the milestone's branch,
committing each task that reaches DONE. BLOCKED and PROPOSED tasks are skipped.
The loop stops when nothing loopable remains or loop.max_iterations is reached.

Exit codes: 0 when the milestone is done, 3 when a person is needed (BLOCKED or
PROPOSED tasks, the iteration limit, an unmerged dependency or a stale base),
1 on errors, 130 when interrupted. An interrupted run leaves its task
IN_PROGRESS; rerun to resume it. Progress goes to stderr and full transcripts
to .ralph/runs/.

Sessions record optional or unrequired work as SUGGESTION notes rather than
creating tasks for it. Each is reported as it appears, and the run ends by
listing those it made, for any stop reason; with --json they are in the
suggestions field. Nothing is created from them.

The loop refuses while a milestone this one depends on is not merged, and
while the local base branch is behind or diverged from its remote (git.stale_base
sync fast-forwards a behind branch instead). --force skips both checks.

The loop works only on milestones and one-off tasks of the project's primary
repository and refuses one of another repository. --initiative stops at such a
milestone (exit code 3) unless it is recorded as merged.

In an initiative that has a branch, milestone branches start from it. Before
starting a milestone with no work of its own, the loop fast-forwards that
branch to the base branch, and refuses (exit code 3) when the two have
diverged; --force does not skip this.

--dry-run prints the plan and changes nothing; with --show-prompt it includes
the first iteration's prompt.

With --initiative I-n the loop runs the initiative's next ready milestone, one
per invocation, after checking that earlier milestones are merged or cancelled.
--dry-run shows the ordered milestones and what would happen next. It stops
(exit code 3) at the first milestone that needs a person, including a DONE one
that still needs a merge (ralph milestone merge).

With --initiative I-n --merge the loop carries on: it runs each ready milestone,
merges each finished one into the initiative's own branch, and repeats until the
initiative is complete or a milestone needs a person. It creates that branch
(git.initiative_branch_template) from the local base branch before its first
run or merge, without checking it out, or adopts an unrecorded branch of that
name that has no commits of its own. Creating it is refused (exit code 3) when
a milestone belongs to a repository other than the primary one, or records a
pull request that is not merged into the base branch. Nothing is pushed, the
base branch is not merged into, and the starting branch stays checked out.
loop.max_iterations applies to each milestone. --force never skips a merge
refusal. With --json one document describes every step and the result;
progress goes to stderr. --dry-run creates and records nothing. It exits 0 when
the initiative is complete, 3 when a person is needed, 130 when interrupted and
1 on other errors.

With --task T-n the loop runs a one-off task (one created without a milestone,
for example with ralph task quick) on its own branch. A task that belongs to a
milestone is refused with the milestone to run instead.

Examples:

```sh
ralph loop --milestone M-1
ralph loop --initiative I-1 --merge --dry-run
ralph loop --initiative I-1 --merge
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--dry-run` |  | bool | `false` | print the plan without running anything |
| `--force` |  | bool | `false` | ignore unmerged milestone dependencies and the stale-base check |
| `--initiative` |  | string |  | initiative to advance by its next ready milestone, e.g. I-1 |
| `--merge` |  | bool | `false` | with --initiative, run and merge milestones into the initiative branch until it is complete |
| `--milestone` |  | string |  | milestone to run, e.g. M-1 |
| `--show-prompt` |  | bool | `false` | with --dry-run, include the first iteration's prompt |
| `--task` |  | string |  | one-off task to run, e.g. T-12 |
