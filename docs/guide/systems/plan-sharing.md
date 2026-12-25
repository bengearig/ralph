---
title: Sharing a plan between clones
order: 6
---

# Sharing a plan between clones

Your plan lives in a database that git does not track, so another clone does not see it until you share it. This page
is about how to do that, and what to do when clones disagree.

There is no slash command for sharing. Run the commands in a shell, or ask the agent in Claude Code to run them.

## Pick a way

| Way | What is shared | What it needs | When it fits |
|---|---|---|---|
| [Hosted ralph](../operating/hosted-server.md) | One plan on a server that clones connect to. | A server and API keys. | A team that wants everyone on the same live plan. A connected clone plans, runs the loop and opens pull requests against the server. |
| [Committed export](#share-through-git) | Text files of the plan, committed to git. Each clone keeps its own database. | The git remote you already have. | Several people or machines, working offline, or reviewing plan changes in pull requests. |
| [Shared database path](#share-a-database-path) | One database file. | Checkouts on one machine and a local disk. | Your own git worktrees or clones, side by side. |

Do not use the committed export and a shared database path for the same database from checkouts whose plan files
differ. [Share a database path](#share-a-database-path) says why.

## Share through git

`ralph plan export` writes the plan to `.ralph/plan`, a text file per resource, and `ralph plan import` merges the files
into a database, one field at a time. You move the files with git; ralph never runs git for them.

```mermaid
flowchart LR
    a[("Your database")] -- "plan export" --> af["Your .ralph/plan"]
    af -- "commit, push, pull" --- bf["Their .ralph/plan"]
    bf -- "plan import" --> b[("Their database")]
```

The [plan sharing diagram](../../diagrams/plan-sharing.md) and the
[export and import flow](../../diagrams/plan-export-import-flow.md) show the detail.

### What is shared

| In `.ralph/plan` | Stays in your clone |
|---|---|
| Initiatives and their briefs | Import records, from `ralph import` |
| Milestones, with their dependencies, pull request records and merged state | Git state: branches, base and head commits, and each task's commit |
| Tasks, with their statuses, and task notes | Delivery state of webhooks and Jira cards |
| Documents | Events |
| Jira card records and issue links | The search index |
| A file of each clone's display IDs | The sync base: the plan as your clone last exported or imported it |
| A [counter of each clone's exports](#older-plan-files) | The highest counters your clone has seen |

Everything in these files, briefs included, can be read by anyone who can read the repository.

`plan.dir` puts the files somewhere else; use the same value in every clone.

### The clone that has the plan

1. Write the files:

   ```sh
   ralph plan export
   ```

2. Commit the whole directory and push it:

   ```sh
   git add .ralph/plan
   git commit -m "Add the plan"
   git push
   ```

### A new clone

1. Pull, or clone the repository.
2. If the plan uses [repositories](../concepts.md#milestones) other than the primary one, add each under the same name:

   ```sh
   ralph project repo add <name>
   ```

3. Load the files into the database, which must hold no plan:

   ```sh
   ralph plan rebuild
   ```

4. Build the search index, which the rebuild does not do:

   ```sh
   ralph index --rebuild
   ```

Run `ralph init` as well if the clone is not yet set up for Claude Code. It does not add anything to the plan.

The rebuild records no [events](events-and-processing.md), so it sends no webhooks and touches no Jira card or issue. It
keeps the display IDs of one of the clones, the one whose ID file covers the most of the plan.

### Every day

1. Pull.
2. Merge what arrived into your database:

   ```sh
   ralph plan import
   ```

3. Work: plan, run the loop, edit.
4. Write your changes to the files:

   ```sh
   ralph plan export
   ```

5. Commit `.ralph/plan` and push.

Import reads whatever files are checked out, so run it on the branch that holds the current plan. Files that are
[older than your clone has seen](#older-plan-files) are refused.

`ralph plan export`, `ralph plan import` and `ralph plan rebuild` each take `--dry-run` to report what they would do.

What you import is applied as ordinary edits, so webhooks, Jira cards, issue write-back and search follow it.

### Older plan files

The files of an older branch or commit differ from your database just as edited files do, and taking them in would
revert edits and delete newer work. To tell them apart, each clone that exports keeps a counter in
`.ralph/plan/counters/<store identifier>`, a number that rises when its export adds, changes or removes a file of the
plan. Your database remembers the highest number it has seen from each clone.

The files are older when a counter in them is lower than that, or gone. If a file of the plan also differs from your
database, `ralph plan import` and `ralph plan export` refuse as a whole: they apply and write nothing, name each such
clone with both numbers and exit with code `3`. `ralph plan import --dry-run` still lists what the files would change.
This is what happens on a branch or commit that lacks your latest export or import, and after you discard exported
files in git, their counter included, before committing them.

Usually the fix is to update the checkout: pull, or merge the branch that has the newer plan. If you mean to go back,
say so:

```sh
ralph plan import --allow-stale
ralph plan export --force
```

`--allow-stale` takes the older files into your database, deletes and all. `--force` replaces them with what your
database holds.

The check covers only what your database has seen. A new database, or a [copied](../operating/postgres.md) one, has
seen no counter and refuses nothing until an export, import or rebuild has shown it one.

## Display IDs

Each clone numbers its own resources, so a task that is `T-12` where it was planned can be `T-15` for you. Use your own
clone's IDs in commands.

What stays the same everywhere is a stable ID, which names the resource's file. Each clone also has a short store
identifier, and writes the display IDs it uses to `ids/<store identifier>.md` in the plan directory. Only that clone
writes its file, so these files never conflict.

Import and rebuild read the ID files and remember the numbers the other clones use. The show commands, such as
`ralph task show`, print them under the ID:

```text
ID:        T-15
also T-12 in k7q2
```

Loop commits carry a `Ralph-Task` trailer with the number used by the clone that ran the loop. When ralph looks for a
task's commit, it tries your number and then the other clones' numbers, so a commit made elsewhere is still found once
you have imported.

## Conflicts

A conflict is something import cannot decide for you: the same field changed to different values on both sides, or a
resource deleted on one side and changed on the other. Changes to different fields merge on their own. Long text, such
as a description or a document body, is a single field: ralph never merges it line by line.

Import applies everything else, leaves each conflict as it is in your database, and exits with code `3`. It reports what
is in conflict, with both values:

```text
imported from .ralph/plan: 1 added, 0 updated, 0 deleted, 1 unchanged, 1 conflict
+ task <ID> <title>
! task <ID> <title>: title (changed on both sides)
  local: <your value>
  incoming: <their value>
```

The conflict is reported again on each import until you settle it. To settle it, use your clone's ID from the report:

```sh
ralph plan import --take theirs <ID>
ralph plan import --take ours <ID>
```

`theirs` applies the incoming value. `ours` keeps yours, and your next export publishes it. Repeat `--take` to settle
several at once, or settle every conflict with one side, which is also how to settle one the report shows without an ID:

```sh
ralph plan import --all theirs
ralph plan import --all ours
```

You can also edit the resource with the usual commands until it matches the incoming value, then import again. To
combine both values, edit it to the text you want and then take `ours`.

Import also holds back a change that would delete something that cannot be deleted, make a cycle of dependencies, leave
a task without the description or acceptance criteria its status needs, or edit a note, which can only be added. A
milestone of a repository your clone does not have is held back too: add the repository and import again. The report
says which applies.

A database that already had a plan of its own, and never exported or imported, has no sync base. For a resource present
on both sides, every field that differs is then a conflict.

### When git reports the conflict

If both clones exported a change before pulling, git may find the conflict first. Resolve the plan file as you would any
text file, then run `ralph plan import`. What you leave in the file is what gets imported, with no further conflict.

Remove every conflict marker. Import refuses a file whose front matter no longer parses, but a marker left inside a
description or another long text is ordinary text and is imported.

A conflict in a file under `counters/` means one database exported on two branches that had diverged. Keep the larger
number.

## When export refuses

Export refuses [older plan files](#older-plan-files), where importing first is not the answer.

Export also replaces files with what your database holds. So that it cannot overwrite a teammate's change you have pulled
but not imported, it first checks every file against the sync base. If a file holds such a change, export writes
nothing, lists the files and exits with code `3`.

Import first, settle any conflicts, then export:

```sh
ralph plan import
ralph plan export
```

If you mean to discard the changes in those files, replace them with your clone's state:

```sh
ralph plan export --force
```

A clone connected to a [hosted ralph](../operating/hosted-server.md) does not import, so its export never refuses on
these grounds, or for older files. It writes the server's plan, replacing or removing whatever differs in the plan files,
and leaves the counters as they are.

## Check the state

```sh
ralph plan status
```

It writes nothing to the plan files or the plan. It lists what is waiting to be exported, what is waiting to be imported
and what changed on both sides, and says what to run. A resource that changed on both sides may still merge cleanly.

When the files are [older than your clone has seen](#older-plan-files), it says so in place of what to run.

With `--check` it exits with code `3` unless the files and the database are in sync and the directory holds a plan. In a
git hook, such as before a push, this catches a change you forgot to export. In CI there is no database, so load the
files first, which checks that the committed files make a sound plan:

```sh
ralph plan rebuild
ralph plan status --check
```

Once a clone has a plan directory, `ralph status` also ends with a `plan:` line that says whether it is in sync, or
that the files are older.

## Share a database path

Several checkouts on one machine can use one database. They then see each other's changes at once, with nothing to
export or import. Git worktrees suit this best, because the database also records branches and commits.

Point each of the other checkouts at the same file, with `storage.path` set in the environment:

```sh
export RALPH_STORAGE__PATH=/path/to/main-checkout/.ralph/ralph.db
```

Set it in the shell you start Claude Code from too, so that ralph's MCP server uses the same database. `storage.path`
can also go in `.ralph/config.yaml`, but that file is committed, and a path on your machine means nothing on a
teammate's.

A checkout that already used another database refuses the new one, because it records the store identifier it last
opened. The message names the record, `.ralph/ralph.db.store_id`; delete it if the change is what you want. The plan in
the old database is not merged into the shared one.

What you get:

- **One plan.** A database holds one project, whatever the checkouts' directories are called.
- **One loop at a time.** The loop's lock follows the database file, so checkouts that share it share the lock.
- **Concurrent writers.** Several processes can write. A write that waits too long fails with
  `the database is busy: another process is writing to it; try again`; run the command again.

ralph refuses a database on a network or virtual file system, such as NFS, SMB, FUSE, or WSL's `/mnt` drives, because
SQLite's locks are not reliable there. `storage.allow_unsafe_path: true` skips the check, at the risk of a corrupted
database. A synced folder on a local disk is not detected, so keep the database out of one.

A shared path is not a way to share between machines. Use the committed export for that.

### With the committed export as well

The sync base is in the database, but each checkout has its own copy of the plan files, on its own branch. Run
`ralph plan import` and `ralph plan export` from only one of the sharing checkouts. A checkout with
[older files](#older-plan-files) is refused, and `ralph plan status` and `ralph status` there say that its files are
older.

## Limits

- Text is never merged line by line; a long field comes from one side or is a conflict.
- Nothing exports or imports on its own. Run the commands, or ask the agent to.
- Import records from `ralph import` are not shared, though the documents made from them are.
- Repository bindings are per clone. Milestones name their repository, so give it the same name in every clone.
