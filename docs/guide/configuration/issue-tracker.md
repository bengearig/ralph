---
title: Issue tracker
order: 5
---

# Issue tracker

The tracker ralph reads issues from and writes progress back to. It is off unless you choose a provider.
[Issue tracker](../integrations/issue-tracker.md) covers setting it up.

| Key | Default | Meaning |
|---|---|---|
| `issue_tracker.provider` | `none` | `none` or `github`. With `none`, ralph cannot read an issue and writes nothing to one. |
| `issue_tracker.timeout` | `30s` | The time limit of each request. A positive duration. |
| `issue_tracker.write_back` | `true` | `true` or `false`. The one switch for everything ralph writes to a source issue. |
| `issue_tracker.github.token_env` | `RALPH_GITHUB_TOKEN` | The name of the variable holding the [token](README.md#secrets). Must not be blank when the provider is `github`. |

With `write_back: false`, ralph writes no status comment, adds no issue line to pull request bodies, closes no issue and
does not check the issue for edits as the work progresses. Receiving from an issue and the `ralph source` commands
still work, and merges are still recorded. Turning it on later writes comments from the next change on; earlier events are not
replayed.

The token needs to read issues, and to write issues and comments when write-back is on.
