---
title: ralph source
order: 19
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph source

The [global flags](README.md#global-flags) apply here too.

Check and accept differences in an initiative's source issue

```text
ralph source [flags]
```

Subcommands:

- [ralph source accept](#ralph-source-accept): Accept the source issue's current text as reviewed
- [ralph source check](#ralph-source-check): Check whether a source issue has changed since it was reviewed
- [ralph source refresh](#ralph-source-refresh): Replace the brief or description with the source issue's current text

## ralph source accept

Accept the source issue's current text as reviewed

```text
ralph source accept <I-n|T-n> [flags]
```

Record the issue's current text as the reviewed text and clear the drift flag. The brief is unchanged.

## ralph source check

Check whether a source issue has changed since it was reviewed

```text
ralph source check [I-n|T-n] [flags]
```

Read the issue an initiative or one-off task was written from and compare its text with the text last reviewed. A difference flags drift and leaves the brief alone; a flagged drift clears when the text matches again.

With no argument, every initiative that has a source is checked, archived ones only with --include-archived, then every one-off task that has one. A check that finds drift still exits 0; one that could not read an issue exits 1 after the rest are checked.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--include-archived` |  | bool | `false` | also check archived initiatives when none is named |

## ralph source refresh

Replace the brief or description with the source issue's current text

```text
ralph source refresh <I-n|T-n> [flags]
```

Replace the initiative's brief with the issue's current text, keep the previous brief as a brief document on the initiative, record the new text as reviewed and clear the drift flag. The previous brief is kept, so nothing is asked.

For a one-off task the task's description is replaced instead and the previous description is kept as a note; its acceptance criteria are not changed.
