---
title: ralph search
order: 21
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph search

The [global flags](README.md#global-flags) apply here too.

Search initiatives, milestones, tasks and documents

```text
ralph search <query> [flags]
```

Search by meaning when embeddings are on, or by keyword when embeddings.provider is none.
Archived items are left out unless --archived is given.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--archived` |  | bool | `false` | include archived items |
| `--initiative` |  | string |  | only this initiative's items |
| `--kind` |  | stringSlice | `[]` | only these kinds: initiative, milestone, task, document |
| `--limit` |  | int | `0` | most hits to return (default: search.limit) |
