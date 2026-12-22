---
title: ralph migrate
order: 10
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph migrate

The [global flags](README.md#global-flags) apply here too.

Migrate a plan from another version

```text
ralph migrate [flags]
```

Subcommands:

- [ralph migrate poc](#ralph-migrate-poc): Copy the proof of concept's plan into this project
- [ralph migrate verify](#ralph-migrate-verify): Compare the proof of concept's plan with this project

## ralph migrate poc

Copy the proof of concept's plan into this project

```text
ralph migrate poc [flags]
```

Copy the proof of concept's plan into this project, keeping its display IDs, statuses, times, notes,
documents, milestone git records, pull request records and imports.

The project must be initialised and hold no initiatives, documents or imports. The source database is
opened read-only. A source that holds card data is refused. The search index is not built; run "ralph index --rebuild" afterwards.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--dry-run` |  | bool | `false` | read, map and check the target, then print the report without writing |
| `--from` |  | string |  | the proof of concept database file (required) |

## ralph migrate verify

Compare the proof of concept's plan with this project

```text
ralph migrate verify [flags]
```

Compare the proof of concept's plan with this project, field by field, and print the differences. It
writes nothing and exits with an error when the plans differ; edits made in this project after the
migration show up as differences. A source that holds card data is refused.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--from` |  | string |  | the proof of concept database file (required) |
