---
title: Receive, import and init
order: 6
---

# Receive, import and init

How `/ralph:receive` asks before creating, what `ralph import` accepts, and how ralph keeps its integration files. See
also [importing your files](../systems/knowledge-base.md#import-your-files) and [the integration
files](../integrations/claude-code.md#updating-the-files).

## Receive

| Key | Default | Meaning |
|---|---|---|
| `receive.confirm_outline` | `false` | `true` or `false`. `true` asks for your approval, in Claude Code's plan mode, before `/ralph:receive` creates a new initiative's milestones and tasks. `false` creates the outline right away and shows it. Revisions always ask. |

## Import

| Key | Default | Meaning |
|---|---|---|
| `import.max_file_bytes` | `1048576` | A whole number of bytes, at least 1. A bigger file is skipped instead of queued, by `ralph import` and by the agent. |

## Init

The integration files are what `ralph init` writes into your project so that Claude Code can use ralph.

| Key | Default | Meaning |
|---|---|---|
| `init.update` | `auto` | `auto` or `manual`. `auto` brings the integration files and ralph's `.gitignore` lines up to date by itself when a newer ralph needs it; `manual` only warns, and you run `ralph init`. Commit a changed `.gitignore`: until then the first loop run after an upgrade may stop. |
| `init.ignore` | `[]` | Files you customized on purpose, which `ralph init` never touches. Empty ignores none. |

Each `init.ignore` entry is a path relative to the project root, written with `/`. It may not be empty, start with `/`,
contain a backslash or contain `..`:

```yaml
init:
  ignore:
    - .claude/commands/ralph/status.md
```
