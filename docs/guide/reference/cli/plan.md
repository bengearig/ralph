---
title: ralph plan
order: 15
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph plan

The [global flags](README.md#global-flags) apply here too.

Share the plan between clones as files

```text
ralph plan [flags]
```

Share the plan between clones as files that you move with git.
See docs/guide/systems/plan-sharing.md.

Subcommands:

- [ralph plan export](#ralph-plan-export): Write the plan into the plan files
- [ralph plan import](#ralph-plan-import): Merge the plan files into the database
- [ralph plan rebuild](#ralph-plan-rebuild): Load the plan files into an empty database
- [ralph plan status](#ralph-plan-status): Report how the plan files and the database differ

## ralph plan export

Write the plan into the plan files

```text
ralph plan export [flags]
```

Write the plan into the plan directory, one file per resource, and record what was written as the
base for later imports. A file that holds a change the database has not imported is not replaced:
the export refuses and writes nothing, unless --force replaces those files with this clone's state.
It refuses in the same way when the files are older than the last sync, as on an older branch or
commit.

A connected clone writes the server's plan and records no base, as it does not import: files that
differ are replaced or removed, with or without --force.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--dry-run` |  | bool | `false` | report what would change without writing |
| `--force` |  | bool | `false` | replace files that hold changes the database has not imported, or are older than the last sync |

## ralph plan import

Merge the plan files into the database

```text
ralph plan import [--take theirs|ours ID]... [flags]
```

Merge the plan files into the database, one field at a time, against what was last synced. It never
writes the files. What changed on both sides is left as a conflict while everything else is applied,
and the command exits 3. Settle a conflict with --take and the side and ID, as in
"--take theirs T-3", or every conflict with --all.

Files older than the last sync, as on an older branch or commit, would undo newer work, so they are
refused as a whole with exit 3: update the checkout, or pass --allow-stale to import them anyway.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--all` |  | string |  | settle every conflict with theirs or ours |
| `--allow-stale` |  | bool | `false` | import files that are older than the last sync |
| `--dry-run` |  | bool | `false` | report what would change without writing |
| `--take` |  | stringArray | `[]` | settle the conflict of the ID that follows with theirs or ours; repeats |

## ralph plan rebuild

Load the plan files into an empty database

```text
ralph plan rebuild [flags]
```

Load the plan files into this project, which must hold no plan, keeping the display IDs the ID files
record. Bind any non-primary repository the plan uses first. A slug that two files share gets a suffix,
with a warning, and files whose dependencies form a cycle are refused. The load is compared with the
files and rolled back when they differ. The search index is not built; run "ralph index --rebuild"
afterwards.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--dry-run` |  | bool | `false` | read and check the files and the target without writing |

## ralph plan status

Report how the plan files and the database differ

```text
ralph plan status [flags]
```

Report what is to be exported to the plan files, what is to be imported from them, and what changed
on both sides since the last sync, or that the files are older than it. It writes nothing. With
--check it exits 3 unless everything is in sync and the plan directory holds a plan.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--check` |  | bool | `false` | exit 3 when the plan files and the database are not in sync |
