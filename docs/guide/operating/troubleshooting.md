---
title: Troubleshooting
order: 3
---

# Troubleshooting

Setup problems and error messages, each with its cause and fix. ralph prints an error as `ralph: <message>`, and puts
`needs a human: ` before some of them; the messages below leave both off. Words in `<angle brackets>` stand for your own
paths, names and numbers. For a run that stopped partway, see [recover when stuck](../journeys/recover-when-stuck.md).

In Claude Code, you can paste a message to the agent and ask what it means.

## Setting up

### No project here

```text
no .ralph directory found from <directory> or any parent; run "ralph init"
```

**Cause:** you are outside a project, or it was never set up. **Fix:** change into the repository, pass `--project-dir`,
or run `ralph init`.

### A file is in the way

```text
<path> exists and is not a directory
```

```text
<file> is not a JSON object; fix or remove it and rerun
```

```text
<file> has unbalanced <!-- ralph:begin --> / <!-- ralph:end --> markers; fix them and rerun
```

**Cause:** `ralph init` found a file where it needs the `.ralph` directory, a `.mcp.json` or `.claude/settings.json` it
cannot read, or a `CLAUDE.md` where one marker is missing or repeated. **Fix:** move, repair or remove what the message
names, then run `ralph init` again.

### The files are out of date or customized

```text
integration files are out of date; run "ralph init"
```

```text
<n> integration file(s) are customized; run "ralph init --force" to replace them, or list them in init.ignore
```

**Cause:** the files that connect Claude Code differ from the ones your ralph ships. These are notices, not errors.
**Fix:** see [updating the files](../integrations/claude-code.md#updating-the-files), and read about `--force` there
before you use it.

### The database is on an unsafe file system

```text
database <path> is on a <type> file system, where SQLite locking is not reliable; use a local path, or set storage.allow_unsafe_path to true at your own risk
```

**Cause:** the database would be on a network or virtual file system, such as NFS, SMB, FUSE or a WSL `/mnt` drive.
**Fix:** keep the project on a local disk, or point [`storage.path`](../configuration/project-and-storage.md) at one.
`storage.allow_unsafe_path: true` skips the check and risks a corrupted database. `ralph init` has already written
`.ralph/config.yaml` when it says this, so you can set either there.

```text
database path "<path>" must not contain '?' or '#'
```

**Cause:** the project's directory or `storage.path` has one of those characters. **Fix:** rename the directory or set
another path.

## Configuration

```text
<file>: unknown setting "<key>"
```

```text
invalid config:
<key>: <what is wrong>
```

**Cause:** a misspelled or misplaced key, or a value that is not allowed. The message names the file or key. **Fix:**
correct it, then check with `ralph config validate`. The [configuration pages](../configuration/README.md) list every
key.

## The database

### Busy

```text
the database is busy: another process is writing to it; try again
```

**Cause:** another process, such as a loop or an MCP server, held the write lock too long. **Fix:** run the command
again.

### A different database

```text
this checkout last used store <id>, but <database> holds store <other id>; if the change is intended, delete <record> and run the command again
```

**Cause:** the database at this path is not the one this checkout used before: `storage.path` changed, the file was
replaced, or it was deleted and created anew. **Fix:** if you did not mean that, restore `storage.path` or the file.
Otherwise delete the record file the message names.

### Schema and migration errors

```text
database schema version <n> is newer than this build supports (<m>); upgrade ralph
```

**Cause:** a newer ralph has already used this database. **Fix:** run `ralph update`, and restart anything still running
the old version, such as an open Claude Code session. To stay on the old version, you have to go back to the
[backup](updating.md#database-backups) taken before the upgrade, and lose what changed since.

```text
backing up database to <file>: <cause>
```

```text
applying migration <name>: <cause>
```

**Cause:** ralph could not copy the database before upgrading it, or could not apply a change to it. **Fix:** the cause
usually names it, such as a full disk or a directory you cannot write to. Fix that and run the command again. A failed
change is rolled back.

## The loop refuses to start

```text
the loop needs a git repository
```

**Cause:** the project directory is not in a git work tree. **Fix:** run `git init` and make a first commit.

```text
could not fetch <remote>/<branch>: <cause>; fix the remote, or use --force to skip this check
```

**Cause:** there is no such remote or branch, or you cannot reach it. **Fix:** add or repair the remote, set
[`git.remote`](../configuration/git-and-pull-requests.md#remote-and-base-branch) or the
[base branch](#the-base-branch-is-not-found). `--force` also skips the dependency check.

```text
local <branch> is <n> commit(s) behind <remote>/<branch>
```

**Cause:** your base branch is stale. **Fix:** `ralph sync`, or set `git.stale_base` to `sync`.

```text
local <branch> and <remote>/<branch> have diverged (<n> ahead, <m> behind)
```

**Cause:** both have commits the other lacks. **Fix:** reconcile them with git, for example
`git pull --rebase <remote> <branch>` on your base branch.

### The base branch is not found

```text
base branch "<branch>" not found locally or on <remote>
```

```text
base branch "<branch>" of the repository record exists neither locally nor as <remote>/<branch>
```

**Cause:** ralph assumes `main`, or the branch was renamed. **Fix:**
`ralph project repo update <name> --base-branch <branch>`, with the name from `ralph project show`.

### Uncommitted changes

```text
the working tree has uncommitted changes; commit or stash them, or switch to <branch> to resume
```

**Cause:** the loop will not carry your changes onto another branch. **Fix:** commit or stash them. If they are the
unfinished work of a task on that branch, switch to it instead.

### Nothing to run, or not yet

```text
nothing to loop: no IN_PROGRESS or TODO tasks
```

**Cause:** every task is finished, `BLOCKED` or `PROPOSED`. **Fix:** check `ralph milestone show <milestone ID>`, then
unblock or articulate tasks.

```text
milestone <milestone ID> depends on unfinished work
```

**Cause:** a [dependency](../systems/loop.md#dependencies) is not merged. The lines that follow say which, and what to
run.

### A loop is already running

```text
another ralph loop is running in this project
```

```text
a ralph loop holds <lock file>: <holder>; <reason>, so wait for it to finish
```

```text
cannot <action> <item> while the loop (pid <n>) is working on <milestone ID>
```

**Cause:** a loop holds the [lock](../systems/loop.md#the-lock). **Fix:** wait for it, or stop it with Ctrl-C.

## During a run

### ralph's tools are unavailable

```text
■ <task ID> left IN_PROGRESS: ralph tools unavailable in the harness session
```

**Cause:** the session could not connect to ralph's MCP server: you rejected the server in Claude Code, `.mcp.json` has
no `ralph` entry, or its command does not start. **Fix:** run `claude` in that directory and check `/mcp`.

- If you rejected the server, leave Claude Code, run `claude mcp reset-project-choices`, then start `claude` again and
  approve it.
- If the entry is missing, run `ralph init`.
- If it fails to connect, check that the command in `.mcp.json` runs. To set another, remove the `ralph` entry from that
  file and run `ralph init --ralph-command <path>`.

Then run the loop again.

### Claude Code does not start

```text
starting claude: exec: "claude": executable file not found in $PATH
```

**Cause:** Claude Code is not installed, or not on the `PATH` of the shell running the loop. The task notes show this,
and the task is blocked after repeated attempts. **Fix:** install it or set
[`harness.claude_code.binary`](../configuration/loop-and-agent.md#harness), then unblock the task with
`ralph task status <task ID> TODO`.

## Branches and pull requests

A message that names a drift state and says to run `ralph milestone reconcile` is explained under
[drift](../systems/pull-requests.md#drift).

```text
belongs to repository "<name>", which is not the project's primary repository
```

**Cause:** the milestone names another repository. **Fix:** see
[several repositories](../journeys/use-several-repositories.md#what-works-for-another-repository).

```text
belongs to repository "<name>", but this clone is of repository "<other>"
```

**Cause:** a connected clone works only on its own repository. **Fix:** run the command in a clone of the repository
the message names; see [several repositories](../journeys/use-several-repositories.md#in-a-connected-clone).

```text
remote.repository "<name>" is not a repository of the project on the server
```

**Cause:** the repository was renamed or removed on the server. **Fix:** run
[`ralph connect`](../reference/cli/connect.md) again.

```text
pr.provider is not set; set it to one of: <providers>
```

```text
no GitHub repository: the repository has no remote URL
```

```text
the environment variable named by pr.github.token_env is not set or is blank
```

**Cause:** pull requests are not fully set up. **Fix:** set the provider, the repository and the token as described
under [pull requests](../configuration/git-and-pull-requests.md#pull-requests). Bitbucket Cloud has its own settings
there.

## Search finds nothing or fails

```text
embedding provider unavailable: ollama at <url>: <cause>
```

```text
ollama model "<model>" is not installed (run `ollama pull <model>`)
```

**Cause:** search by meaning needs Ollama running with the model. **Fix:** start it and pull the model, or set
`embeddings.provider` to `none` for [keyword search](../systems/search.md).

```text
nothing is embedded for the configured model "<model>"; run "ralph index"
```

**Cause:** the index is new, or you changed the model. **Fix:** run `ralph index`.

## Background work

```text
<n> queued item(s) failed; run "ralph process status"
```

```text
stopped processing queued work after <time>; the rest stays queued
```

**Cause:** a delivery or an embedding failed, or the pass before your command ran out of time. Neither fails the
command. **Fix:** run `ralph process status`, and see
[seeing what is stuck](../systems/events-and-processing.md#seeing-what-is-stuck).

```text
environment variable <name> is not set
```

**Cause:** a webhook's signing secret is missing from the environment of whatever delivers it. **Fix:** set it there,
then run `ralph process --once --retry-now`. For Jira and GitHub tokens, see
[task manager](../integrations/task-manager.md) and [issue tracker](../integrations/issue-tracker.md).
