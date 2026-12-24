---
title: ralph doc
order: 5
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph doc

The [global flags](README.md#global-flags) apply here too.

Manage documents

```text
ralph doc [flags]
```

Subcommands:

- [ralph doc archive](#ralph-doc-archive): Archive a document, hiding it and making it read-only
- [ralph doc create](#ralph-doc-create): Create a document
- [ralph doc delete](#ralph-doc-delete): Delete a document and its search index entries
- [ralph doc list](#ralph-doc-list): List documents
- [ralph doc promote](#ralph-doc-promote): Make an initiative's document project-wide, keeping a link to its origin
- [ralph doc return](#ralph-doc-return): Return a promoted document to its origin initiative
- [ralph doc show](#ralph-doc-show): Print a document
- [ralph doc unarchive](#ralph-doc-unarchive): Make an archived document editable again
- [ralph doc update](#ralph-doc-update): Edit a document's title, kind or body

## ralph doc archive

Archive a document, hiding it and making it read-only

```text
ralph doc archive <id> [flags]
```

## ralph doc create

Create a document

```text
ralph doc create <title> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--body` |  | string |  | markdown body |
| `--body-file` |  | string |  | read the body from a file, or - for stdin |
| `--initiative` |  | string |  | scope to an initiative (default: project-wide) |
| `--kind` |  | string |  | document kind: brief, architecture, design, decision, reference, note (required) |
| `--slug` |  | string |  | slug (default: derived from title) |

## ralph doc delete

Delete a document and its search index entries

```text
ralph doc delete <id> [flags]
```

Delete a document and its search index entries.

To drop work you may want back, prefer archiving; delete is for mistakes.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--dry-run` |  | bool | `false` | show what would be deleted without deleting |
| `--force` |  | bool | `false` | delete even when it removes more than the target or discards progressed work |
| `--yes` | `-y` | bool | `false` | skip the confirmation prompt |

## ralph doc list

List documents

```text
ralph doc list [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--archived` |  | bool | `false` | include archived documents and those of archived initiatives |
| `--initiative` |  | string |  | only this initiative's documents |
| `--kind` |  | string |  | only this kind |
| `--project` |  | bool | `false` | only project-wide documents |

## ralph doc promote

Make an initiative's document project-wide, keeping a link to its origin

```text
ralph doc promote <id> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--slug` |  | string |  | new slug to apply with the move, to resolve a slug clash |

## ralph doc return

Return a promoted document to its origin initiative

```text
ralph doc return <id> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--slug` |  | string |  | new slug to apply with the move, to resolve a slug clash |

## ralph doc show

Print a document

```text
ralph doc show <id> [flags]
```

## ralph doc unarchive

Make an archived document editable again

```text
ralph doc unarchive <id> [flags]
```

## ralph doc update

Edit a document's title, kind or body

```text
ralph doc update <id> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--body` |  | string |  | new body |
| `--body-file` |  | string |  | read the new body from a file, or - for stdin |
| `--kind` |  | string |  | new kind: brief, architecture, design, decision, reference, note |
| `--title` |  | string |  | new title |
