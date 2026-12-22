# Cutover and rollback

This repository's work moves from the proof of concept (PoC) to the new binary in two parts. Pull requests carry what
files can carry: the rename, the harness integration files, the two scripts and the ported configuration. You do the
rest, at a keyboard, after the last of them is merged. The design is recorded in the decision "Cutover conventions" in
ralph's store.

The scripts are `scripts/cutover.sh` and `scripts/rollback-cutover.sh`. Neither installs or replaces a binary, and
neither edits a tracked file.

## What changes and what does not

Changes:

- The binary is called `ralph` again. During the migration it was called `ralph-next`, a name that now appears only in
  the parity audit and in this document.
- The project directory is `.ralph`, as it was for the PoC. The PoC's database and runs directory move to
  `.ralph-poc`; the new store takes their place.
- The `watch` commands are flags now (`--watch`, with `--interval` and `--until-done` on the `show` commands), and a few
  other commands and flags were renamed on purpose. The [parity audit](parity-audit/README.md) lists every difference:
  see [the commands and flags](parity-audit/cli.md), [the JSON shapes](parity-audit/json.md),
  [the MCP tools](parity-audit/mcp.md) and [the configuration](parity-audit/config.md).

Does not change:

- The MCP tool names, the slash commands and the managed section of `CLAUDE.md` keep their names.
- The tracked `.ralph/config.yaml` stays where it is. Its settings move to the new schema in a pull request that is
  merged before the cutover, because the preflight loads it with the new binary.
- Your plan: every ID, status, note and document is copied by `ralph migrate poc`. What it keeps and what it does not
  is in [Migrating the proof of concept's plan](guide/operating/migrating.md).

## Before you start

1. Finish what the PoC does for you, then merge the pull request that ports `.ralph/config.yaml`, in this order:
   1. Run any loop and open any pull request with the PoC, merge them, and run `ralph sync` with the PoC, so that the PoC
      records them as merged and fast-forwards the base branch.
   2. Merge the pull request that ports the configuration. The PoC cannot read the ported file: it stops with
      `invalid keys: git`. From then on do not run the PoC in this repository, and bring the base branch up to date with
      git instead: `git switch main`, then `git merge --ff-only origin/main`.
2. Back up the store to a place outside the repository:

   ```sh
   cp -a .ralph ~/ralph-backup-before-cutover
   ```

3. Copy the PoC's binary to a name that will survive the cutover, adapting the destination to a directory you use:

   ```sh
   cp "$(command -v ralph)" ~/.local/bin/ralph-poc
   ```

4. Make sure no loop is running, in this repository or from another terminal. The cutover refuses to run while
   `.ralph/loop.lock` exists. If a loop died and left the file, check that no loop is running and remove the file by hand.
   With `storage.path` set, the lock follows the database: `loop.lock` beside a database that is a `.ralph/ralph.db`,
   else `<database file>.loop.lock` beside it. The script checks only this repository's `.ralph/loop.lock`, so for a
   database elsewhere, make sure yourself that no loop holds its lock.
5. Check out the merged base branch with a clean working tree. The scripts refuse a tree with uncommitted changes, or a
   merge or rebase in progress.

## Get the new binary

Either build it from the merged commit:

```sh
go build -o /tmp/ralph-new ./cmd/ralph
```

or install a release, made by pushing a tag as [Releasing](releasing.md) describes and installed as
[Installation](guide/installation.md) describes. With the install script, choose a directory that is not on your
`PATH` (`--dir`), so that the new binary does not shadow the PoC yet.

Do not put the new binary on the `PATH` as `ralph` yet. The scripts take its path, and until the cutover has succeeded
the PoC must stay the `ralph` you run.

## Dry run

From the repository's root, or with `--repo DIR`:

```sh
scripts/cutover.sh --new /tmp/ralph-new --dry-run
```

The options are:

| Option | Meaning |
|---|---|
| `--new BINARY` | The path to the new binary. Required. |
| `--repo DIR` | The repository. The default is the current directory. |
| `--dry-run` | Run the preflight and a read-only dry run of the migration, and change nothing. |
| `-h`, `--help` | Show the usage. |

The preflight stops, with a message that names the problem and exit code 1, unless: the directory is the root of a git
work tree with a clean status and no merge or rebase in progress; `.ralph/ralph.db` exists; `.ralph-poc` does not;
`.ralph/loop.lock` does not exist (the lock of a database outside this repository's `.ralph` is not checked); the binary
you passed is the new one (it has the `migrate` command); and the configuration loads, including your global configuration. A usage error exits 2.

Reading the output: every line that starts with `==>` is an action. The dry run prints the moves and the commands the
real run would make as `==> would ...`. It then migrates a copy of the plan into a scratch project in your temporary
directory, reading your live database in place, and prints that migration's report. Read the report's warnings, such as
a task that is `IN_PROGRESS` in the source, and its differences: the result must be `ok`. A failed dry-run migration
prints its output on standard error and the script exits 1 with "nothing was changed". Fix the cause before you go on.

## Cutover

Run the same command without `--dry-run`:

```sh
scripts/cutover.sh --new /tmp/ralph-new
```

Each step is echoed after `==>` with its output, and does this:

1. `mkdir .ralph-poc`, then `mv` of the PoC's `ralph.db`, its `-wal` and `-shm` files that exist, and `runs` into it.
   The tracked `config.yaml` stays in `.ralph`.
2. `init` creates the new store in `.ralph`.
3. `migrate poc --from .ralph-poc/ralph.db --dry-run` checks the copy once more against the moved database.
4. `migrate poc --from .ralph-poc/ralph.db` copies the plan.
5. `migrate verify --from .ralph-poc/ralph.db` compares the source and the target again.

If any step after the first move fails, the script runs the rollback by itself, says so, and exits 1; the repository is
as it was. If the rollback fails too, its output says what to restore by hand. A change to the working tree during the
cutover is reported and is not rolled back.

On success it prints what to run next:

1. Build the search index. The migration does not, and search finds nothing until you do:

   ```sh
   /tmp/ralph-new --project-dir . index --rebuild
   ```

2. Check the plan:

   ```sh
   /tmp/ralph-new --project-dir . status
   ```

   The initiatives, milestones and task counts must be what they were.
3. Restart your Claude Code sessions, so that they start the new MCP server.

Look at any task that was `IN_PROGRESS` in the PoC: the loop that held it is not running, and the new store keeps the
status.

## Make it the daily binary

When the cutover succeeded, put the new binary where the PoC's `ralph` is on your `PATH`, and keep `ralph-poc`:

```sh
cp "$(command -v ralph)" ~/.local/bin/ralph-poc   # only if you have not already
mv /tmp/ralph-new "$(command -v ralph)"
```

Adapt the paths. If the PoC's `ralph` sits in a directory that needs privileges, install the new binary into your own
directory ahead of it on the `PATH` instead. Then check:

- `ralph version` reports the new binary, with the tag if it is a release.
- `type -a ralph` shows the new binary first.
- In a new Claude Code session in this repository, `ralph mcp` starts and its tools (`mcp__ralph__*`) answer, for
  example `status`.

An installed release updates itself with `ralph update`.

## Rollback

If the cutover fails, it has already rolled back. To undo a cutover that succeeded:

1. Make sure no loop is running. The rollback refuses to run while `.ralph/loop.lock` exists. With `storage.path` set,
   the lock is beside the database, as [Before you start](#before-you-start) describes, and the script checks only this
   repository's `.ralph/loop.lock`.
2. Preview it:

   ```sh
   scripts/rollback-cutover.sh --dry-run
   ```

3. Run it:

   ```sh
   scripts/rollback-cutover.sh
   ```

   The options are `--repo DIR` (the default is the current directory), `--dry-run` and `-h`/`--help`. The script moves
   the new store's `ralph.db`, its `-wal` and `-shm` files, its `ralph.db.store_id` record and `runs` into
   `.ralph-rolled-back/<UTC timestamp>`, moves everything in `.ralph-poc` back into `.ralph`, and removes the empty
   `.ralph-poc`. Nothing is deleted.
4. Revert the cutover commits (the rename, the integration files and the configuration), or check out the commit before
   them. The script edits no tracked file.
5. Put the PoC's binary back as `ralph`:

   ```sh
   cp ~/.local/bin/ralph-poc "$(command -v ralph)"
   ```

   Adapt the paths, and remove the new binary if it sits elsewhere on the `PATH`.
6. Restart your Claude Code sessions.

What is lost: the PoC's store is restored as it was at the cutover, so everything you recorded in the new store after the
cutover is not in it. That work stays in `.ralph-rolled-back/<timestamp>`, together with the new store's own files, and
you can read it with the new binary by pointing a project at it or copy it back by hand. The backup from the start is
the last resort.

## What is not part of the cutover

These are done later, by hand:

- A final release of the PoC.
- Archiving the PoC's repository.
- Any change to the repositories of other projects. Each one has its own PoC store and its own cutover.
