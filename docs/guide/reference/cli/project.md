---
title: ralph project
order: 16
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph project

The [global flags](README.md#global-flags) apply here too.

Show the project and manage its repositories

```text
ralph project [flags]
```

Subcommands:

- [ralph project repo](#ralph-project-repo): Manage the project's repositories
- [ralph project repo add](#ralph-project-repo-add): Add a repository
- [ralph project repo list](#ralph-project-repo-list): List the project's repositories
- [ralph project repo primary](#ralph-project-repo-primary): Make a repository the primary one
- [ralph project repo remove](#ralph-project-repo-remove): Remove a repository
- [ralph project repo update](#ralph-project-repo-update): Update a repository
- [ralph project show](#ralph-project-show): Show the project and its repositories

## ralph project repo

Manage the project's repositories

```text
ralph project repo [flags]
```

## ralph project repo add

Add a repository

```text
ralph project repo add <name> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--base-branch` |  | string |  | base branch (default: main) |
| `--primary` |  | bool | `false` | make it the primary repository |
| `--remote-url` |  | string |  | remote URL |

## ralph project repo list

List the project's repositories

```text
ralph project repo list [flags]
```

## ralph project repo primary

Make a repository the primary one

```text
ralph project repo primary <id or name> [flags]
```

## ralph project repo remove

Remove a repository

```text
ralph project repo remove <id or name> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--yes` | `-y` | bool | `false` | skip the confirmation prompt |

## ralph project repo update

Update a repository

```text
ralph project repo update <id or name> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--base-branch` |  | string |  | base branch |
| `--name` |  | string |  | new name |
| `--remote-url` |  | string |  | remote URL |

## ralph project show

Show the project and its repositories

```text
ralph project show [flags]
```
