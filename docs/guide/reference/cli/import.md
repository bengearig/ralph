---
title: ralph import
order: 4
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph import

The [global flags](README.md#global-flags) apply here too.

Queue files and directories for import as documents

```text
ralph import [flags]
```

Queues text files for integration into documents. In a git work tree, a directory contributes
its tracked and untracked files minus ignored ones. Files that are too large
(import.max_file_bytes), not UTF-8 text, symlinks, or outside the project are skipped with a
reason; skipped files do not change the exit status.

With --as-new each file becomes one new document and is marked done. Progress lines go to
standard error unless --no-progress or --json is given.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--again` |  | bool | `false` | with --as-new: create a new document even for files already imported |
| `--as-new` |  | bool | `false` | import each file as one new document and mark it done |
| `--dir` |  | stringArray | `[]` | directory to import (repeatable) |
| `--file` |  | stringArray | `[]` | file to import (repeatable) |
| `--initiative` |  | string |  | with --as-new: scope documents to this initiative (default: project-wide) |
| `--kind` |  | string | `reference` | with --as-new: document kind |
| `--no-progress` |  | bool | `false` | do not show progress on standard error |
