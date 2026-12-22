---
title: Task manager
order: 2
---

# Task manager

ralph can keep a card in Jira for your initiatives, milestones and tasks. The plan lives in ralph, and cards follow it:
ralph overwrites a card's summary and description when it pushes a change, and reads nothing back into the plan. Jira
Cloud is the supported tracker.

## Set up

Put the site and project in `.ralph/config.yaml`, or ask the agent to:

```yaml
task_manager:
  provider: jira
  jira:
    base_url: https://example.atlassian.net
    project_key: PROJ
```

ralph signs in with your Atlassian account email and an API token, read from environment variables. Set them in your
shell, never in a committed file:

| Variable | Holds |
|---|---|
| `RALPH_JIRA_EMAIL` | The email of your Jira account. |
| `RALPH_JIRA_TOKEN` | A Jira API token. |

To use variables with other names, set `task_manager.jira.email_env` and `task_manager.jira.token_env` to the names.
Claude Code, `ralph loop` and `ralph process` need the variables in their environment if they are to send anything.

Then check that the issue types and status names suit your project. The defaults are `Epic` for an initiative, `Task`
for a milestone and `Sub-task` for a task, and each must sit one level below its parent's type. All settings are in
[Task manager configuration](../configuration/task-manager.md).

```sh
ralph config validate
```

## When cards are created

| Work | Card |
|---|---|
| Initiative, milestone | Created when the item is, by default. |
| Task | Only when `task_manager.card_kinds` includes `task`. |
| Document | None. |
| [One-off task](../concepts.md#one-off-tasks) | None. With `task` in `card_kinds`, each delivery for it fails with `the resource no longer exists` and stays queued. |

Cards are sent by a [processing pass](../systems/events-and-processing.md), not at the moment you change the plan. Work
that already existed when you set up Jira gets its cards from [`ralph cards sync`](#sync). A card for new work brings any
missing parent card with it.

A card's summary is the ralph ID and title, after a short identifier of your clone, such as `[k7f] M-4: Title`. The
card also gets the label `ralph-store-` followed by that identifier, and your `task_manager.jira.labels`. Its description
is the brief, the milestone description, or the task's description and acceptance criteria.

- To put an initiative's card under a card you already have, or to name its sprint, say so when you receive it ("under
  PROJ-123", "in Sprint 42"), or pass `--parent-card` and `--sprint` to `ralph initiative create` or
  `ralph initiative update`.
- Milestone and task cards move along your [status map](../configuration/task-manager.md#status-map). Initiative cards
  do not move.
- Cancelled and deleted work moves its card to `task_manager.jira.canceled_status`, when set. ralph never deletes a card.
- A milestone's recorded pull request appears as a link on its card.
- Card keys can appear in [branch names and commits](../configuration/git-and-pull-requests.md).

## Sync

Ask the agent to sync the cards, or:

```sh
ralph cards sync
ralph cards sync --initiative <ID> --verbose
```

`sync` checks the issue types against the project, then creates missing cards, retries failed ones and updates cards
whose work changed since ralph last sent it. It does not notice edits made in Jira. Archived work is left out unless you
pass `--include-archived`. A card that `sync` creates for older work is not added to a sprint.

It prints a count of each outcome and a line for each item that was not already in sync, and exits with code `3` when
any item failed.

## Reconcile

A card can be left behind, for example after a database was restored from a backup. `reconcile` searches for open cards
that carry every label in `task_manager.jira.labels`, so at least one label is required, and reports those that no work
in ralph owns:

```sh
ralph cards reconcile
ralph cards reconcile --apply --created-after <YYYY-MM-DD>
```

Without `--apply` nothing changes. With it, each orphan moves to `task_manager.jira.canceled_status`, which must be set.
Cards stamped with another clone's identifier are skipped. A card without a stamp can be taken for an orphan when its
work is only in someone else's database, so read the list before you apply.

```sh
ralph cards id
```

prints your clone's identifier.

## Failures

A failed card change stays queued and is [retried](../systems/events-and-processing.md#retries). It does not stop your
work. To see the error, ask the agent what ralph has failed to deliver, or:

```sh
ralph process status
```

Fix the cause, then retry at once with `ralph process --once --retry-now`, or run `ralph cards sync`.

| What you see | What to do |
|---|---|
| `environment variable ... is not set` | Export the email or token variable where ralph runs. |
| `401` or `403` | Check the email, the token and the user's permissions in the project. |
| `404` | Check `base_url` and `project_key`. |
| `no transition to status` | The message lists the reachable statuses. Fix the status map; a list of statuses passes through them in order. |
| An error about the issue type or parent | Fix `task_manager.jira.issue_types`. |
| `is already assigned to` | With `assign_on_start`, someone else holds the card. Reassign or unassign it. |

Adding a card to a sprint is tried once: a failure is logged and not retried.

## Related

- [`ralph cards`](../reference/cli/cards.md)
