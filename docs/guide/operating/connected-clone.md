---
title: Connect a clone to a hosted server
order: 6
---

# Connect a clone to a hosted server

A *connected clone* is a git checkout whose plan is a project on a [hosted server](hosted-server.md). Every clone
connected to that project reads and changes the same plan, while code, git, Claude Code and pull requests stay on your
machine.

## What an administrator does first

The server must be running, and reachable over `https`, or over plain `http` from its own machine only. Then an
administrator needs to create:

- a **project**, which holds the plan;
- a **principal** for each person, script or CI pipeline;
- a **grant** of `write` on the project for each principal that changes the plan;
- an **API key** for each principal.

On the server's machine, [`ralph server`](hosted-server.md#create-a-project) does this. From elsewhere,
[`ralph remote`](../reference/cli/remote.md) does it over the API, with an administrator's key in `RALPH_ADMIN_KEY`:

```sh
ralph remote project create Recipes --slug recipes --url https://ralph.example.com
ralph remote principal add sam --url https://ralph.example.com
ralph remote grant set sam recipes write --url https://ralph.example.com
ralph remote key create sam --name laptop --expires 90d --url https://ralph.example.com
```

The last command prints the key, once. Hand it over through your secret manager.

## Connect

You need a git checkout whose remote (`git.remote`, `origin` unless you change it) has an `https`, `http`, `ssh` or
`user@host:path` URL without credentials, and your key in an environment variable:

```sh
export RALPH_API_KEY="$(<command that prints your key>)"
ralph connect https://ralph.example.com --project recipes
```

ralph shows the server and the variable's name, and asks before it sends the key. It then:

1. binds the checkout's git remote to the project as a [repository](#repositories);
2. writes the [`remote.*` settings](../configuration/project-and-storage.md#remote) to `.ralph/config.yaml`;
3. sets up [Claude Code](../integrations/claude-code.md#set-up-a-project), as `ralph init` does;
4. adds the files that belong to this clone alone to `.gitignore`: its ID, unreported results, loop transcripts and
   loop lock.

Commit the setup. The loop needs a clean working tree, and a teammate who has these files only has to approve the
server:

```sh
git add -A
git commit -m "Connect to the hosted plan"
git push
```

Then start `claude` from a shell that has the key variable,
[approve the MCP server](../integrations/claude-code.md#approve-the-mcp-server) and ask `/ralph:status`. The same
slash commands and tools as in a local project now work on the server's plan.

To check the connection and what the loop needs, run [`ralph doctor`](doctor.md#in-a-connected-clone) from the same
shell.

`ralph connect` refuses to change a `remote.*` setting that `config.yaml` already holds; `--force` replaces it.

### Keys

The settings name the variable that holds the key, `RALPH_API_KEY` unless you say otherwise, and ralph writes the key to
no file. To use another variable, for example because you work with more than one server:

```sh
ralph connect https://ralph.example.com --project recipes --key-env RECIPES_RALPH_KEY
```

Commands that use the server's plan, Claude Code's MCP server included, read the key from their environment, so set the
variable wherever you start `ralph` or `claude`.

## Approve on another machine

Each machine approves the server's URL together with the variable's name before it sends a key, so that a committed
`config.yaml` cannot send your key to a server you did not choose. In a checkout that already has the settings, run
`ralph connect` with no arguments:

```sh
ralph connect
```

It asks for approval, then checks the server, the key and the project. Until then other commands refuse, and Claude
Code's tools report why:

```text
the server <url> with the key variable <name> is not approved on this machine; run `ralph connect`
```

A changed URL or variable needs a new approval. Approvals are kept in your user config directory, not in the project.

### In CI

A job has no terminal to answer the question, so pass `--yes`, which approves whatever the checked-out settings name.
Use it only where you trust what was checked out. With the key in the job's environment from your CI system's secrets:

```sh
ralph connect --yes
ralph loop --milestone <ID>
```

- Commit the setup files first, as above.
- The checkout's git remote URL must not carry a token. Use ssh or a credential helper.
- A fresh checkout is a new clone to the server. A job that is killed, or that cannot reach the server as it ends,
  leaves its [claim](#claims) for a person to release, and loses its [unreported results](#unreported-results) with its
  workspace.

## What works

| What | In a connected clone |
|---|---|
| Initiatives, milestones, tasks, notes, documents, `ralph status`, Claude Code's tools | The server's plan. |
| `ralph search` | The server searches, with its own embedding settings. |
| `ralph import` | Files are read from your checkout and queued on the server. |
| Starting from an issue, `ralph source` | The server reads the issue, with its own token. |
| `ralph cards sync`, `ralph cards reconcile` | The server does the work. The command waits and prints the report; with `--no-wait` it prints the job's ID instead. |
| `ralph webhook` | The server's webhooks. It needs an administrator's key with `write` on the project. |
| `ralph loop`, `ralph milestone reconcile`, `ralph milestone merge`, `ralph sync`, `ralph pr` | Git, Claude Code and the pull request host run on your machine; the records are the server's. |
| `ralph plan export` | Writes the server's plan as [plan files](../systems/plan-sharing.md). |
| `ralph project repo add`, `update`, `primary`, `remove` | Need an administrator's key. |

The server's `issue_tracker`, `task_manager`, `loop.stall_threshold`, search and embedding settings apply to every
clone; your clone's settings for them do not. Settings for git, Claude Code and pull requests are still yours, with
their tokens.

`ralph plan export` here replaces or removes every plan file that differs from the server's plan, with or without
`--force`. Keep any change to the files that you still need before you run it.

### What is refused

| Command | Why |
|---|---|
| `ralph plan import`, `ralph plan status`, `ralph plan rebuild`, `ralph migrate poc`, `ralph migrate verify` | They work on a local database, and a connected clone opens none. |
| `ralph index`, `ralph process`, `ralph process status` | The server does this itself. An administrator can [rebuild its index](hosted-server.md#processing-and-reindexing). |

### When the server cannot be reached

Commands fail; there is no local copy to fall back on. When a change fails this way, the message says that it may or may
not have been made, so look before you repeat it. A request is given up after
[`remote.timeout`](../configuration/project-and-storage.md#remote).

## Repositories

A project can span [several repositories](../journeys/use-several-repositories.md#in-a-connected-clone), each with its
own clones. `ralph connect` finds the one your git remote belongs to by the URL's host, owner and name, so the ssh and
`https` forms of a URL match. A repository the project does not have yet is added, which needs `write`; connecting to
one it has needs only `read`. The first one added is the primary repository.

A new repository is named after the last part of the URL, and its base branch is the one the remote's `HEAD` points at,
or `main`. To choose them:

```sh
ralph connect https://ralph.example.com --project recipes --repo-name mobile --base-branch develop
```

The name is saved as `remote.repository`. A clone works only the milestones and one-off tasks of that repository. A
milestone that names none belongs to the primary one, so name the repository of any other:

```sh
ralph milestone create <initiative ID> "Share recipes" --repo mobile
ralph milestone update <ID> --repo mobile
ralph task quick "Fix the icon" --repo mobile
```

The agent's tools take a `repository` field for the same.

## Claims

While `ralph loop` runs, it holds a *claim* on its milestone or one-off task on the server, so that no other clone
runs it at the same time. With `--initiative` it claims each milestone while it runs it, and a dry run claims nothing.
The loop releases the claim when it ends. Another clone is refused, with exit code `3`:

```text
<ID> is claimed by <principal> on host <host> since <time>; once no run of it is left, release the claim with `ralph loop release <ID>`
```

It also cannot merge that work, `ralph pr create` there refuses it unless forced, and `ralph sync` does not record it as
merged. The server refuses to delete, archive or convert claimed work, even with `--force`.

A claim never expires. Running the loop again in the same checkout takes it back. When that checkout is gone, or its
machine is out of reach, release the claim:

```sh
ralph loop release <ID>
```

It names the holder and asks before it releases; `--yes` skips the question. Make sure first that the run is over:
releasing does not stop a loop that is still going, and lets a second one start.

## Pushing and fetching

Clones share the plan through the server and the code through your git remote.

After each task's commit, the loop pushes the milestone's branch, never with force. If the push fails, the commit is
kept and the run stops with exit code `3` and git's reason; fix the cause and run the loop again, which pushes before it
starts a task. To push by hand instead, set [`remote.push_after_task`](../configuration/project-and-storage.md#remote)
to `false`. Another clone can then continue the milestone only after you have pushed its branch.

Before it works on a milestone that has a recorded branch, a clone fetches that branch, and creates or fast-forwards its
own. It stops for you, with exit code `3`, when the fetch fails, when the two branches have diverged, when the recorded
commit is neither in the clone nor on the remote, or when the branch is checked out with uncommitted changes. ralph
never resets or force-pushes a branch, and `--force` does not skip these checks.

## Unreported results

If the server goes away during a run, the loop keeps the work, writes what it could not report to
`.ralph/unreported.json`, and stops with exit code `1`. No failure is counted against the task. Leave the branch and any
uncommitted changes as they are, and when the server is back, run the loop again in the same checkout:

```sh
ralph loop --milestone <ID>
```

The next run of any milestone or one-off task reports the kept results before it starts new work, committing the changes
of a finished task first if need be. It stops with exit code `3`, and keeps the file, when the server now says
otherwise, for example because the task was reopened or another commit was recorded; when the changes are no longer as
the task left them; or when the file is damaged. The message says what differs. Settle it, then remove that entry from
the file.

Until then the server, and so every other clone, does not know the result.

## Versions and updating

The client and the server must be the same release. A build that is not a release must be built from the same commit as
the server. A mismatch is refused, and the message names the version to install:

```sh
ralph version
ralph update --version <tag>
```

When the administrator [updates the server](hosted-server.md#back-up-the-database), update each clone's machine and CI
to the same release.

## An existing local plan is not moved

Connecting copies nothing to the server. A local database in the checkout is neither opened nor changed, and
`ralph connect` says so. The connected clone shows the server's plan only, so finish or note what you still need from
the local one before you connect.

## Disconnect

There is no command: remove the `remote` block from `.ralph/config.yaml`. First let any
[unreported results](#unreported-results) be reported and release claims you still hold. If the file is committed,
committing the change disconnects everyone who pulls it.

The clone is then a local project again. It uses the local database it had before connecting, as it was then, or starts
an empty one. Nothing is copied back from the server, which keeps the project and its plan. Run `ralph init` so that
git ignores the database:

```sh
ralph init
```
