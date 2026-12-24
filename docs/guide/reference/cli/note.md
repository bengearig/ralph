---
title: ralph note
order: 14
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph note

The [global flags](README.md#global-flags) apply here too.

Manage task notes

```text
ralph note [flags]
```

Subcommands:

- [ralph note delete](#ralph-note-delete): Delete a task note by its N-n ID

## ralph note delete

Delete a task note by its N-n ID

```text
ralph note delete <id> [flags]
```

Delete a task note by its N-n ID.

To drop work you may want back, prefer "task status \<id> CANCELLED"; delete is for mistakes.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--dry-run` |  | bool | `false` | show what would be deleted without deleting |
| `--force` |  | bool | `false` | delete even when it removes more than the target or discards progressed work |
| `--yes` | `-y` | bool | `false` | skip the confirmation prompt |
