---
title: Git and pull requests
order: 3
---

# Git and pull requests

How ralph names branches and commits, checks your base branch, and opens pull requests.
[Branches and pull requests](../systems/pull-requests.md) covers how to work with them.

## Branches and commits

The templates are Go `text/template`. None may be blank.

| Key | Default | Meaning |
|---|---|---|
| `git.branch_template` | `ralph/{{.Milestone.Slug}}` | A milestone's branch name, from `.Initiative` and `.Milestone`. |
| `git.initiative_branch_template` | `ralph/initiative/{{.Initiative.Slug}}` | An initiative's branch name, from `.Initiative` only. |
| `git.commit_template` | `{{.Task.ID}}: {{.Task.Title}}` | A task's commit message, from `.Task`, `.Initiative` and `.Milestone`. A message that renders empty falls back to the default form. |
| `git.commit_trailer` | `true` | `true` or `false`. Adds a `Ralph-Task` trailer to loop commits, so a commit can be matched to its task after history is rewritten. Needs git 2.32 or newer. |
| `git.commit_card_trailer` | `false` | `true` or `false`. Adds a `Card` trailer to loop commits of a task that has a card key. It does not depend on `commit_trailer` or `commit_template`. |

`.Initiative` and `.Milestone` each have `.ID`, `.Slug`, `.Title`, `.CardKey` and `.CardKeyPrefix`. `.Task` has `.ID`,
`.Title`, `.CardKey` and `.CardKeyPrefix`.

`.CardKey` is the key of the [task manager](task-manager.md) card, and empty without one; a task without a card of its
own uses its milestone's. In a branch template `.CardKeyPrefix` is the key and `-`. In a commit template it is the key in
square brackets and a space. A template that uses a key has the separators that an empty key leaves removed:

```yaml
git:
  branch_template: "{{.Milestone.CardKeyPrefix}}{{.Milestone.Slug}}"
  commit_template: "{{.Task.CardKeyPrefix}}{{.Task.ID}}: {{.Task.Title}}"
```

Cards are created by the [processor](processing-and-output.md), so a key exists once it has run. A milestone or
initiative keeps the branch it already has when you change a template. A template that renders an invalid branch name
is reported when the name is needed.

## Remote and base branch

| Key | Default | Meaning |
|---|---|---|
| `git.remote` | `origin` | The git remote used for fetching and pushing. Must not be blank or contain spaces. |
| `git.stale_base` | `refuse` | `refuse` or `sync`. What the loop and `ralph pr create` do when your base branch is behind the remote's: stop, or fast-forward it. |

A base branch that has diverged from the remote's is refused with either value. `--force` skips the check.

## Pull requests

| Key | Default | Meaning |
|---|---|---|
| `pr.provider` | `""` | `github` or `bitbucket_cloud`. Empty means none is chosen, and a pull request cannot be opened. |
| `pr.draft` | `true` | `true` or `false`. Opens pull requests as drafts. An initiative's pull request that leaves out unfinished milestones is a draft either way. |
| `pr.timeout` | `30s` | The time limit of each request. A positive duration. |

## GitHub

| Key | Default | Meaning |
|---|---|---|
| `pr.github.owner` | `""` | The repository's owner. Empty reads it from the repository's remote URL. Set it together with `pr.github.repo`, or set neither. |
| `pr.github.repo` | `""` | The repository's name. Empty reads it from the remote URL. |
| `pr.github.token_env` | `RALPH_GITHUB_TOKEN` | The name of the variable holding the [token](README.md#secrets). Must not be blank when the provider is `github`. |

## Bitbucket Cloud

| Key | Default | Meaning |
|---|---|---|
| `pr.bitbucket_cloud.workspace` | `""` | The workspace. Empty reads it from the remote URL. Set it together with `pr.bitbucket_cloud.repo_slug`, or set neither. |
| `pr.bitbucket_cloud.repo_slug` | `""` | The repository slug. Empty reads it from the remote URL. |
| `pr.bitbucket_cloud.auth` | `basic` | `basic` or `bearer`. `basic` sends the account email and an API token; `bearer` sends the token alone. |
| `pr.bitbucket_cloud.email_env` | `RALPH_BITBUCKET_EMAIL` | The name of the variable holding the account email. Needed for `basic`. |
| `pr.bitbucket_cloud.token_env` | `RALPH_BITBUCKET_TOKEN` | The name of the variable holding the token. Must not be blank when the provider is `bitbucket_cloud`. |
