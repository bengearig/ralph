---
title: ralph status
order: 24
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph status

The [global flags](README.md#global-flags) apply here too.

Summarize initiatives, milestones, and task progress

```text
ralph status [flags]
```

Summarize initiatives, milestones, and task progress. When the plan directory exists, a last line
says how the whole plan differs from the plan files; see "ralph plan status".

With --watch the overview is polled every --interval and shown again whenever it changes.
On a terminal the view is redrawn in place, lines that just changed are highlighted for three seconds,
and a footer shows the interval and the time of the last update. Otherwise, or with --json, one compact
JSON document is written per line for the first view and for every change; notices go to standard error.
The watch ends on interruption (exit 130), on an error, or when an initiative or milestone named by a
filter no longer exists (exit 1).

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--archived` |  | bool | `false` | include archived initiatives and documents, and their contents |
| `--initiative` |  | string |  | only this initiative |
| `--interval` |  | duration | `1s` | how often to poll for changes with --watch (minimum 100ms) |
| `--watch` | `-w` | bool | `false` | poll and show the output again whenever it changes |
