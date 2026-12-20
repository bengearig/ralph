# Migrating the proof of concept's plan

`ralph-next migrate poc` copies the plan of a proof of concept (PoC) project into an empty ralph-next project, keeping
every display ID, status, timestamp, note, document, milestone git record, pull request record and import record. It
then proves the copy against the source. The design is recorded in the decision "PoC plan migration conventions" in
ralph's store.

The source must be a PoC database at its last schema version (13). An older database is refused with the instruction to
open it once with the PoC so it upgrades; a newer one is refused as unknown.

## Order of use

1. Back up the PoC's `.ralph` directory.
2. In a fresh project directory, run `ralph-next init`.
3. Check the source and the target without writing anything:

   ```sh
   ralph-next migrate poc --from <PoC database file> --dry-run
   ```

4. Run the migration:

   ```sh
   ralph-next migrate poc --from <PoC database file>
   ```

5. Compare the source and the target again whenever you like:

   ```sh
   ralph-next migrate verify --from <PoC database file>
   ```

6. Build the search index, which the migration does not do:

   ```sh
   ralph-next index --rebuild
   ```

All three commands print the same report as text, or as JSON with the root `--json` flag. The source file is opened
read-only and is never changed. `--from` is required.

## What is kept and what is not

Kept, with their IDs and exact times:

- initiatives (slug, title, brief, archived time);
- milestones (slug, title, description, position, branch, base and head commits, pull request record) and their
  dependencies;
- tasks (title, description, acceptance criteria, status, position, failure count, blocked reason, commit) and their
  notes with their kinds;
- documents (scope, origin initiative, kind, slug, title, body, archived time);
- import records and their links to documents;
- the store metadata.

An ID deleted in the PoC is never reused: each table's counter is restored to the source's. The PoC has no stable IDs,
so each initiative, milestone, task, note and document gets a new one. Milestones use the project's primary repository.

Not migrated:

- the configuration file; set it up by hand in the new project;
- the loop's run logs and its lock file;
- chunks and embeddings; run `ralph-next index --rebuild` afterwards, and search finds nothing until then.

## Cards are not migrated

The new store has no card records, and an initiative has no parent card or sprint. A source that holds card records, an
initiative with a parent card, or an initiative with a sprint is refused, in a dry run and in `migrate verify` too, with
an error that lists what was found, so nothing is dropped silently. Nothing is written.

## Starting over

Nothing is merged and there is no `--force`. The target project must hold no initiatives, no documents and no import
records; otherwise the command stops with an error that names what it found. To start over, remove the target database
file and run `ralph-next init` again.

## The report

The report names the source file and its schema version, the target project, the row count of each table in the source
and in the target, the warnings, the differences and a result. The exit code is 0 when the result is `ok` and 1
otherwise.

### Warnings

A warning does not stop the migration.

- `task is IN_PROGRESS in the source; it stays IN_PROGRESS`: the PoC loop that held the task is not running here. Look
  at the task and move it to another status if it is not being worked on.

### Differences

A difference is a field whose value differs between the source and the target, with the table, the ID, the field and
both values; values over 80 characters are shortened with an ellipsis.

- A field name is a column of the row. A row that exists on one side only has the field `row` and the values `present`
  and `missing`; a metadata key, or a link between an import and a document, is named in the field instead.
- `milestone_dependencies` compares the set of milestones each milestone depends on, in the field `depends_on`.
- `task_counts` is the count of a milestone's tasks per status computed from the source against the same count computed
  from the target.
- `stable_id` means the target's stable ID is not a valid, unique UUIDv7. It is never compared with the source, which
  has none.
- Only the first 200 differences are listed, followed by an entry saying how many more there were.

`migrate poc` verifies inside the transaction that copies the plan. When any difference is found the transaction is
rolled back, the report is printed with the result `differences found`, and the command fails with `verification failed:
the target was not changed`; the target stays empty. A dry run does not verify.

`migrate verify` runs without a transaction and writes nothing. Edits made in the target after the migration show up as
differences; that is expected.

## Events and webhooks

The copy never goes through the service, so it produces no event, sends no webhook and writes no search chunk.
