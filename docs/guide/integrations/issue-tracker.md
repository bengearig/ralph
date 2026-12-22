---
title: Issue tracker
order: 3
---

# Issue tracker

ralph can start work from a GitHub issue, tell you when the issue changes, and report progress back on it. Issues on
github.com are supported.

## Set up

```yaml
issue_tracker:
  provider: github
```

Put a GitHub token in `RALPH_GITHUB_TOKEN`, or name another variable in `issue_tracker.github.token_env`. The token
needs to read issues, and to write issues and comments while `issue_tracker.write_back` is on, as it is by default.
Claude Code, `ralph loop` and `ralph process` need the variable in their environment if they are to reach GitHub. All
settings are in [Issue tracker configuration](../configuration/issue-tracker.md).

## Receive from an issue

In Claude Code, ask the agent to receive the issue. It runs `ralph receive`, which you can also run yourself:

```sh
ralph receive --issue <owner>/<repo>#<number>
ralph receive --issue <issue-url> --task
```

The first creates an initiative whose brief is the issue's title and body. With `--task` it creates a
[one-off task](../concepts.md#one-off-tasks) whose description is that text, still `PROPOSED`. Comments on the issue are
not read, and a pull request is refused.

In a terminal, a Claude Code session then starts: `/ralph:receive` for the initiative, or `/ralph:articulate` for the
task. With `--no-session`, or without a terminal, ralph prints the command to type instead.

`ralph initiative show` and `ralph task show` print the source issue.

## When the issue changes

ralph compares the issue's title and body with the text you last reviewed. A difference flags **drift**. The brief does
not change by itself.

```sh
ralph source check
ralph source check <ID>
```

`<ID>` is an initiative or a one-off task. With write-back on, ralph also checks as your work progresses. Finding drift
is not a failure of the command; an issue it cannot read is.

`ralph initiative show` and `ralph task show` say when drift is flagged. For an initiative that has milestones,
`/ralph:receive` with its ID also explains the difference. Then choose:

| You want | Command | Effect |
|---|---|---|
| To keep your brief | `ralph source accept <ID>` | Records the issue's current text as reviewed. |
| The new text | `ralph source refresh <ID>` | Replaces the brief, keeping the old one as a `brief` document. |

For a one-off, `refresh` replaces the description and keeps the old one as a note. It does not change the acceptance
criteria; if they no longer fit, send the task back to `PROPOSED` and articulate it again. A drift flag also clears when
the issue's text goes back to what you reviewed.

## Write-back

With `issue_tracker.write_back` on, ralph:

- keeps one comment on the issue, listing each milestone, or the one-off task, with its status and pull request. It is
  rewritten as the work changes, so edits to it are lost;
- adds a `Source issue` line to the pull requests it opens;
- closes the issue once all the work that came from it has merged into the base branch: every initiative from the issue
  has milestones, all merged, and every one-off task from it has merged. Archived initiatives do not count.

These are sent by a [processing pass](../systems/events-and-processing.md), and a failure is retried. Turning write-back
on later does not replay earlier changes. An archived initiative gets no further updates.

Anyone who can read the issue can read the comment, including the titles of your work. To write nothing, set:

```yaml
issue_tracker:
  write_back: false
```

Receiving and the `ralph source` commands still work.

For more detail, see the diagrams of [receiving from an issue](../../diagrams/receive-from-issue.md),
[issue drift](../../diagrams/issue-drift.md) and [write-back](../../diagrams/issue-write-back.md).

## Related

- [`ralph receive`](../reference/cli/receive.md) and [`ralph source`](../reference/cli/source.md)
