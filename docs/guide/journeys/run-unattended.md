---
title: Run unattended
order: 9
---

# Run unattended

Your recipe app has a milestone of well-specified tasks, and you want it run overnight by a script or a CI job, with a
pull request waiting in the morning.

## What still needs a person

| Before the run | After the run |
|---|---|
| Receiving and articulating, which ask you questions. Only `TODO` and `IN_PROGRESS` tasks are run. | Answering what left a task `BLOCKED` or `PROPOSED`. |
| [Deciding what the agent may do](control-cost-and-permissions.md), and what it may spend. | [Reviewing](review-agent-work.md) and merging. ralph never merges a pull request. |
| Signing Claude Code in on the machine that runs the loop. | Settling branch drift and plan conflicts. |

## Try it by hand first

```sh
ralph loop --milestone M-1 --dry-run
ralph loop --milestone M-1
```

A run that works at your desk has the tools, sign-in and permissions it needs. A scheduled job often has a different
`PATH` and environment, so run `claude --version` in the job itself. A Claude Code that is missing or signed out does
not end the run at once: each session fails, and after
[enough failures](../systems/loop.md#stalls-and-blocked-tasks) the task is `BLOCKED`.

## Read the result from a script

The exit code says [how the run ended](../systems/loop.md#exit-codes): `0` done, `3` a person is needed, `130`
interrupted, `1` an error. Progress goes to standard error. With `--json`, standard output holds one document about the
run:

```sh
ralph loop --milestone M-1 --json > /tmp/outcome.json
```

| Field | Holds |
|---|---|
| `stop_reason` | [Why the run stopped](../systems/loop.md#how-a-run-ends). |
| `done`, `blocked`, `proposed` | Task IDs. |
| `suggestions` | The [suggestions](../systems/loop.md#suggestions) made during the run, each with its task, note ID and text. |
| `commits` | The commits the run made. |
| `cost_usd` | What Claude Code reported spending. |
| `logs` | The prompt and transcript files. |

Write it outside the repository. An untracked file there can stop the loop, or end up in a task's commit.

A run refused before it starts, for example for an unmerged dependency, writes no document. With
`--initiative --merge`, the document has the `result` of the whole chain, its `steps` and the `suggestions` of them all.

Keep these in mind when you write the script:

- **Nothing to run is an error.** A milestone with no `TODO` or `IN_PROGRESS` task exits `1`.
- **Runs do not overlap** on one database: a second loop is refused and exits `1`.
- **There is no time limit** on a session. Set one on the job. Stopping it with `SIGINT` or `SIGTERM` leaves the task
  `IN_PROGRESS`, and the next run resumes it.
- **At `loop.max_iterations`** the run exits `3`. Run it again to continue.

## On a CI runner

A runner starts with a fresh checkout, which has the committed files and no database. So the plan must be
[shared through git](work-as-a-team.md), and the job has to put back everything it changes before the runner goes away.

The job needs:

- ralph, the same [version](../installation.md#a-particular-version-or-a-pre-release) you use, and Claude Code, signed
  in the way Claude Code allows on a machine with nobody at it;
- the full git history, a name and email for commits, and permission to push;
- the secrets of whatever it talks to, as [environment variables](../configuration/README.md#secrets).

Here is a script for it, which takes the milestone's ID and branch; `ralph loop --milestone M-1 --dry-run` on your
machine prints the branch. Commit the script or keep it outside the repository.

```sh
#!/bin/sh
milestone=$1
branch=$2
export RALPH_INIT__UPDATE=manual
export RALPH_EMBEDDINGS__PROVIDER=none

claude --version || exit 1
git switch main || exit 1
ralph plan rebuild || exit 1
if git show-ref --verify --quiet "refs/remotes/origin/$branch"; then
  git switch "$branch" || exit 1
fi

ralph loop --milestone "$milestone" --json > "${TMPDIR:-/tmp}/outcome.json"
status=$?

if git show-ref --verify --quiet "refs/heads/$branch"; then
  git push origin "$branch" || status=1
fi
if [ "$status" -eq 0 ]; then
  ralph milestone reconcile "$milestone" --accept &&
    ralph pr create --milestone "$milestone" || status=$?
fi
ralph process --once

git switch main || exit 1
ralph plan export || exit 1
git add .ralph/plan
git diff --cached --quiet || git commit -m "Update the plan"
git push origin main || exit 1
exit "$status"
```

Why it does what it does:

- **`RALPH_INIT__UPDATE=manual`** stops ralph rewriting its integration files and `.gitignore`, which would leave
  uncommitted changes and stop the loop.
- **The plan is rebuilt on `main`**, then the script switches to the milestone's branch if an earlier job pushed it.
  Without that switch the loop starts the branch again from `main`.
- **The branch is pushed whatever the outcome**, because the loop pushes nothing and finished commits would be lost with
  the runner. Changes of an unfinished task are not committed, and are lost.
- **`ralph milestone reconcile --accept`** records which commit did each task. The plan files do not carry that, so a
  job that continues an earlier one's branch would otherwise find `ralph pr create` refusing. It accepts the branch as it
  stands, which the pull request's review then covers.
- **`ralph process --once`** delivers to Jira, GitHub issues and webhooks. It succeeds even when a delivery failed, and
  whatever is still queued is lost with the database. Webhooks are kept in the database, so a job that needs one has to
  [add it](../integrations/webhooks.md#add-a-webhook).
- **The plan is exported even after a failure**, so that task statuses and notes reach you.
- **`ralph pr create`** needs the [pull request settings](../configuration/git-and-pull-requests.md#pull-requests) and a
  token.

A runner that keeps its checkout and database between jobs takes `ralph plan import` in place of `ralph plan rebuild`,
which wants an empty database.

Each fresh database adds its own file under `ids/` in the plan directory. If `main` is protected, push the plan to
another branch and merge it, before the next job runs.

The transcripts in `.ralph/runs/` disappear with the runner. Keep them as an artifact of the job if you want them, after
reading [what they can hold](look-after-your-data.md#transcripts).

## Keep the machine safe

Nobody is watching. Read [control cost and permissions](control-cost-and-permissions.md) before you schedule anything.

## When it goes differently

| What happens | Where to go |
|---|---|
| The run exits `3` | [Recover when stuck](recover-when-stuck.md). |
| Sessions cannot reach ralph's tools, and the run exits `1` | [ralph's tools are unavailable](../operating/troubleshooting.md#ralphs-tools-are-unavailable). |
| The loop refuses to start | [The loop refuses to start](../operating/troubleshooting.md#the-loop-refuses-to-start). |
