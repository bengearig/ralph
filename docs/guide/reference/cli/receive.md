---
title: ralph receive
order: 18
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph receive

The [global flags](README.md#global-flags) apply here too.

Create an initiative, or with --task a one-off, from an issue

```text
ralph receive [flags]
```

Read an issue from the issue tracker and create an initiative from it, its brief the issue's title and body, linked to the issue.

The issue is a URL or namespace/repository#number. issue_tracker.provider names the tracker.

--task creates a one-off task instead, a PROPOSED task whose description is the issue's title and body, linked to the issue.

When the harness supports interactive sessions and standard input and output are terminals, the Receive session then starts for the new initiative, or the Articulate session for the new task, and the command exits with the session's exit code. --no-session prints the next step instead.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--issue` |  | string |  | issue to receive: its URL or namespace/repository#number |
| `--no-session` |  | bool | `false` | do not start the session; print the next step |
| `--task` |  | bool | `false` | create a one-off task from the issue instead of an initiative; needs --issue |
