---
title: ralph init
order: 8
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph init

The [global flags](README.md#global-flags) apply here too.

Set up ralph in a directory

```text
ralph init [flags]
```

Creates .ralph/ with a commented config.yaml and the database, ignores the
database, loop transcripts and loop lock in .gitignore, and wires the configured agent harness into
the project (--no-harness skips that). Safe to rerun; existing config.yaml and integration files are
left alone unless --force is given. Paths in init.ignore are never touched. With --dry-run nothing
is written and the table says what would happen. A database on a network or virtual file system is
refused unless storage.allow_unsafe_path is true.

With storage.driver postgres there is no database file: storage.postgres.project names the
checkout's project, which is created in the database when it is missing. The database must have
been prepared with ralph db migrate.

In a connected clone (remote.url is set, see ralph connect) no database is made or opened, the
files of this clone are ignored in .gitignore instead, and --force keeps config.yaml.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--dry-run` |  | bool | `false` | show what would change without writing anything |
| `--force` |  | bool | `false` | overwrite an existing config.yaml and customized integration files |
| `--no-harness` |  | bool | `false` | skip wiring the agent harness into the project |
| `--ralph-command` |  | string | `ralph` | command the harness runs to start the MCP server; use an absolute path if it is not on PATH |
