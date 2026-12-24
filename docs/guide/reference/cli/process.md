---
title: ralph process
order: 17
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph process

The [global flags](README.md#global-flags) apply here too.

Embed queued text and deliver recorded events

```text
ralph process [flags]
```

Runs the processor: it embeds the owners queued for search and delivers recorded
events to their consumers, retrying failures with backoff.

With no flag it runs every processor.interval until interrupted (exit code 130),
printing a line for each pass that did anything. --once makes one pass, prints
its line and returns. --retry-now ignores the wait before a retry. A failed item
stays queued and does not fail the command; a store error does.

"process status" shows what is queued and what failed.

Other commands make a pass of their own first unless processor.auto is false.

A connected clone refuses it: the server does this work.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--once` |  | bool | `false` | make one pass and return |
| `--retry-now` |  | bool | `false` | ignore the wait before retrying failed items |

Subcommands:

- [ralph process status](#ralph-process-status): Show queued and failed deliveries and index items

## ralph process status

Show queued and failed deliveries and index items

```text
ralph process status [flags]
```

Prints how many event deliveries and index items are queued and how many of
those have failed, then one line for each failed item, newest first, up to
20\. A failed item whose next attempt is still ahead is marked waiting;
"process --once --retry-now" retries it at once. Failed items do not fail the
command. A connected clone refuses it: the server does this work.
