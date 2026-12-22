---
title: Task manager
order: 4
---

# Task manager

The task tracker ralph creates and updates cards in. It is off unless you choose a provider.
[Task manager](../integrations/task-manager.md) covers setting it up.

## Provider and cards

| Key | Default | Meaning |
|---|---|---|
| `task_manager.provider` | `none` | `none` or `jira`. `none` creates no cards. |
| `task_manager.timeout` | `30s` | The time limit of each request. A positive duration. |
| `task_manager.card_kinds` | `[initiative, milestone]` | The kinds that get a card: any of `initiative`, `milestone` and `task`, each once. `milestone` needs `initiative` listed, and `task` needs `milestone`. Empty creates no new cards. |
| `task_manager.store_id` | `""` | 2 to 6 letters or digits, lower-cased for you. It marks this clone's cards. Empty uses an identifier that ralph generates and keeps in the database. |

Cards that already exist keep following their resource whatever `card_kinds` says. `store_id` is per clone: set it in
your global file or the environment, not in the committed project file. To see the one in use:

```sh
ralph cards id
```

## Jira

The `jira` settings are checked when the provider is `jira`.

| Key | Default | Meaning |
|---|---|---|
| `task_manager.jira.base_url` | `""` | Your site, such as `https://example.atlassian.net`: an `http` or `https` URL. Required. |
| `task_manager.jira.project_key` | `""` | The key of the Jira project that holds the cards. Required. |
| `task_manager.jira.email_env` | `RALPH_JIRA_EMAIL` | The name of the variable holding the [account email](README.md#secrets). Must not be blank. |
| `task_manager.jira.token_env` | `RALPH_JIRA_TOKEN` | The name of the variable holding the API token. Must not be blank. |
| `task_manager.jira.issue_types.initiative` | `Epic` | The issue type of an initiative's card. Must not be empty. |
| `task_manager.jira.issue_types.milestone` | `Task` | The issue type of a milestone's card. Must not be empty. |
| `task_manager.jira.issue_types.task` | `Sub-task` | The issue type of a task's card. Must not be empty. |
| `task_manager.jira.labels` | `[]` | Labels put on a card when it is created, none with spaces or empty. Empty adds none of your own. |
| `task_manager.jira.assign_on_start` | `false` | `true` or `false`. `true` assigns a card to the token's user when it moves to in progress. A card someone else holds is not reassigned; that is an error, retried until you reassign or unassign it. |

Each issue type must sit one hierarchy level below its parent kind's type in the project.

## Status map

The status map says which Jira statuses a card moves to for each ralph status.

| Key | Default | Meaning |
|---|---|---|
| `task_manager.jira.status_map.TODO` | `[To Do]` | A status name, or a list to pass through in order. Empty leaves the card where it is. |
| `task_manager.jira.status_map.IN_PROGRESS` | `[In Progress]` | The same, for work in progress. |
| `task_manager.jira.status_map.DONE` | `[Done]` | The same, for finished work. |
| `task_manager.jira.canceled_status` | `""` | The status that cancelled and deleted work moves its card to. Empty leaves the card where it is. |

You can also set `PROPOSED` and `BLOCKED` under `status_map`; they have no default, so their cards do not move.
`CANCELLED` is not allowed there; use `canceled_status`. Use a list for a workflow that only allows some transitions. A
list may not mix names and blanks.

Entries you set merge with the defaults key by key, so to stop a status from moving cards give it an empty list:

```yaml
task_manager:
  jira:
    status_map:
      DONE: [In Progress, In Review, Done]
      IN_PROGRESS: []
```

## Estimates and sprints

| Key | Default | Meaning |
|---|---|---|
| `task_manager.jira.original_estimate.initiative` | `""` | A placeholder original estimate for an initiative's card, as a Jira duration such as `5m`, `2h` or `1d 4h`. Empty sets nothing. |
| `task_manager.jira.original_estimate.milestone` | `""` | The same, for a milestone's card. |
| `task_manager.jira.original_estimate.task` | `""` | The same, for a task's card. |
| `task_manager.jira.sprint.board` | `0` | The ID of a Jira Software board, the number in its URL. A milestone's card is added to a sprint of it. 0 turns sprints off. Not negative. |
| `task_manager.jira.sprint.when` | `created` | `created` or `started`. Add the card as it is created, or when its status first moves to in progress. |

An estimate is given to a card that has none before ralph moves it, for workflows that require one. An estimate that is
there is never replaced.

The card goes to the open sprint of the board named after the initiative's sprint, and otherwise to the board's active
sprint. A failure is logged and not retried.
