---
title: Processing and output
order: 8
---

# Processing and output

When queued work runs, and what ralph prints besides its results.

## Processor

The processor does the queued work: embeddings, and delivery to webhooks, cards and issues. See
[Events and processing](../systems/events-and-processing.md).

| Key | Default | Meaning |
|---|---|---|
| `processor.interval` | `5s` | How often `ralph process` and `ralph serve` look for work while they keep running. A positive duration. |
| `processor.auto` | `true` | `true` or `false`. `true` makes one pass before every command that opens the project, except `ralph process` and `ralph mcp`. A failure only warns. |
| `processor.auto_timeout` | `5s` | The longest a pass before a command may take; the rest stays queued. A positive duration. |

With `processor.auto: false`, queued work waits until you run `ralph process`.

## Log

Logs go to standard error.

| Key | Default | Meaning |
|---|---|---|
| `log.level` | `info` | `debug`, `info`, `warn` or `error`. The `--log-level` flag sets it for one command. |
| `log.format` | `text` | `text` or `json`. |

## Progress

| Key | Default | Meaning |
|---|---|---|
| `ui.progress` | `auto` | `auto` or `never`. `auto` shows the progress of long commands on standard error: live on a terminal, plain lines otherwise. `never` turns it off. |

`--json` turns progress off for one command, as does `--no-progress` where a command has it.
