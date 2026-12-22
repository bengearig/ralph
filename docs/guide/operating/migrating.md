---
title: Migrating the proof of concept's plan
order: 2
---

# Migrating the proof of concept's plan

If you used the proof of concept (PoC), the earlier version of ralph, `ralph migrate poc` copies its plan into a new
ralph project. It keeps every display ID, status, timestamp, note, document, milestone git record, pull request record
and import record, and checks the copy against the source.

There is no slash command for this. Run the commands in a shell, or ask the agent in Claude Code to run them.

## Before you start

- Back up the PoC's `.ralph` directory.
- The source must be a PoC database at the PoC's last schema version. If it is older, ralph refuses it: open it once
  with the PoC so it upgrades. A newer schema is refused too.
- The new project must have no plan yet: no initiatives, [one-off tasks](../concepts.md#one-off-tasks), documents,
  imports, issue links or Jira card records.

## Migrate

1. Set up the new project in a directory that holds no PoC database, either a fresh one or the PoC's own after you move
   its `.ralph` directory aside:

   ```sh
   ralph init
   ```

2. Check the source and the target without copying anything:

   ```sh
   ralph migrate poc --from <PoC database file> --dry-run
   ```

3. Run the migration:

   ```sh
   ralph migrate poc --from <PoC database file>
   ```

4. Build the search index, which the migration does not do. Search finds nothing until you have, with keyword search
   too:

   ```sh
   ralph index --rebuild
   ```

   If the embedding provider cannot be reached, fix that and run `ralph index`.

5. Compare the source and the target again whenever you like:

   ```sh
   ralph migrate verify --from <PoC database file>
   ```

`--from` is required. The source file is opened read-only and is never changed.

## What is kept

Kept, with their IDs and exact times:

- initiatives: slug, title, brief and archived time;
- milestones: slug, title, description, position, branch, base and head commits, pull request record and dependencies;
- tasks: title, description, acceptance criteria, status, position, failure count, blocked reason and commit;
- task notes, with their kinds;
- documents: scope, origin initiative, kind, slug, title, body and archived time;
- import records and their links to documents;
- the store's metadata.

An ID you deleted in the PoC is not handed out again.

Not migrated:

- the configuration file; set it up by hand in the new project;
- the loop's run logs and lock file;
- the search index, which `ralph index --rebuild` builds.

The copy records no [events](../systems/events-and-processing.md), so it sends no webhooks and touches no Jira card or
issue.

## Cards are not migrated

A source that holds [Jira card](../integrations/task-manager.md) records, or an initiative with a parent card or a
sprint, is refused, so that nothing is dropped silently. The error lists what was found and nothing is written. This
applies to a dry run and to `ralph migrate verify` as well.

A source with rows that do not hold together, such as a task whose milestone is missing or a time that cannot be read,
is refused in the same way, with a list of what is wrong.

## The report

The migration, the dry run and the verification print the same report, as text or, with `--json`, as JSON. It names the
source file and its schema version, the target project, the number of rows of each table in the source and the target,
any warnings and differences, and a result. The exit code is `0` when the result is `ok` and `1` otherwise.

### Warnings

A warning does not stop the migration.

- `task is IN_PROGRESS in the source; it stays IN_PROGRESS`: the PoC loop that held the task is not running here. Look
  at the task and move it to another status if nobody is working on it.

### Differences

A difference is a value that is not the same in the source and the target. It names the table, the ID, the field and
both values. Long values are shortened, and a long list is cut off with a note of how many more there were.

- A field is usually a column. A row that exists on one side only has the field `row`, with the values `present` and
  `missing`. A difference in the metadata, or in a link between an import and a document, names it in the field.
- `depends_on`, under `milestone_dependencies`, compares what each milestone depends on.
- `task_counts` compares the number of a milestone's tasks in each status.
- `stable_id` means an item in the target lacks a valid, unique internal identifier. The PoC has none, so each item gets
  a new one.

`ralph migrate poc` compares before it commits. If there is any difference, it undoes the copy, prints the report with
the result `differences found`, and fails with `verification failed: the target was not changed`. A dry run does not
compare.

`ralph migrate verify` writes nothing. Anything you change in the new project after migrating shows up as a difference,
which is expected.

## Starting over

A migration never merges into an existing plan, and there is no `--force`. To run it again after it has succeeded, you
have to remove the new project's database, together with everything you have added to it since:

1. Stop anything using it, such as an open Claude Code session or a running loop.
2. Delete the database, `.ralph/ralph.db` unless `storage.path` says otherwise, with any `-wal` and `-shm` files beside
   it.
3. Delete `.ralph/ralph.db.store_id`. It records which database this checkout uses, and ralph refuses a different one
   while it is there.
4. Run `ralph init`.

A migration that failed changed nothing, so you can simply run it again.
