---
title: Look after your data
order: 12
---

# Look after your data

Your recipe app's plan now holds weeks of briefs and decisions. This page is about where all of it is, what leaves your
machine, how to back it up, and how to remove ralph.

## Where it is stored

| What | Where | In git? |
|---|---|---|
| The database: the plan, documents, queued imports with the files' contents, event history, delivery records, webhooks, card and issue links, the search index, branches and commits | `.ralph/ralph.db` and the files beside it that start with `ralph.db`, or [`storage.path`](../configuration/project-and-storage.md#storage) | No. `ralph init` ignores it at the default path. |
| With [Postgres](../operating/postgres.md), the database above instead | The `ralph` schema of your Postgres database | No. |
| Copies of the database made before an upgrade | Beside the database, ending in `.bak` | No, at the default path. |
| Loop prompts and [transcripts](#transcripts) | `.ralph/runs/` | **Add it to `.gitignore` yourself**, as the [quick start](../quick-start.md#set-up-a-project) does. |
| The loop's lock | `.ralph/loop.lock`, or beside a database elsewhere | Add `.ralph/loop.lock` to `.gitignore` too. |
| Exported plan, if you [share it](work-as-a-team.md) | `.ralph/plan`, or `plan.dir` | Yes, you commit it. |
| Project settings and Claude Code files | `.ralph/config.yaml`, `.mcp.json`, `.claude/settings.json`, `.claude/commands/ralph/`, `CLAUDE.md` | Yes. |
| Your own settings | `ralph/config.yaml` in your [user configuration directory](../configuration/README.md#config-files) | No. |

If you set `storage.path` to somewhere else inside the repository, ignore it yourself.

Settings hold the names of secret variables, never the secrets. A webhook's URL is shown as its scheme and host only,
but its path is stored, so the database holds any token in it.

**Deleting is not erasing.** The database keeps the history of changes, so text you edited or deleted stays in it, and
whatever you committed stays in git's history.

### Transcripts

A transcript holds everything a session reported, including the contents of files the agent read and the output of its
commands. A secret that was printed is in there. ralph never deletes transcripts. Claude Code also keeps its own records
of sessions, outside the project.

## What leaves your machine

ralph has no telemetry and does not check for updates by itself. It sends things to these places, most only once you set
them up.

| Where | When | What is sent |
|---|---|---|
| The model service Claude Code uses | Every loop session, and every Claude Code session you use with ralph. | The prompt, with the task and its notes, and whatever the agent reads: your code, your plan, command output. |
| [Ollama](../configuration/search-and-embeddings.md#ollama), at `localhost` unless you change it | While `embeddings.provider` is `ollama`, the default: when text is indexed and when you search. | Titles, briefs, descriptions, acceptance criteria, documents and your search queries. |
| [Google's Vertex AI](../configuration/search-and-embeddings.md#vertex-ai) | With `embeddings.provider: vertex`: when text is indexed and when you search. | Titles, briefs, descriptions, acceptance criteria, documents and your search queries. |
| [Your Postgres server](../operating/postgres.md) | With `storage.driver: postgres`: every command that opens the plan. | Everything the database holds. |
| [Your git remote](../configuration/git-and-pull-requests.md#remote-and-base-branch) | The loop, including its dry run, and `ralph sync` fetch from it. `ralph pr create` also pushes. | A push sends the branch's code and commit messages. |
| [GitHub or Bitbucket Cloud pull requests](../systems/pull-requests.md#open-a-pull-request) | `ralph pr create`, once `pr.provider` is set. | The title and description: titles, milestone descriptions or a one-off's description, task statuses and the source issue. |
| [GitHub issues](../integrations/issue-tracker.md) | With `issue_tracker.provider: github`: receiving, checking and, with write-back, as work progresses. | A comment with titles, statuses and pull request links, and closing the issue. |
| [Jira](../integrations/task-manager.md) | With `task_manager.provider: jira`. | Titles, briefs, descriptions, acceptance criteria, statuses, pull request links, and your labels, sprint and assignment settings. |
| [Webhooks](../integrations/webhooks.md) | Each webhook you add. | The changed item in full, including briefs, descriptions, document bodies and task notes. |
| [GitHub releases](../operating/updating.md) | `ralph update`. | A request naming the ralph version. Nothing about your project. |

The [install scripts](../installation.md) download from GitHub as well. What the agent itself connects to, through its
commands or other MCP servers, is governed by [its permissions](control-cost-and-permissions.md), not by this table.
What Claude Code sends and keeps is set by your Claude Code account and settings.

Tokens go to the service they are for. For Jira, that is whatever `task_manager.jira.base_url` says.

To keep your plan's text off other services, leave the integrations off, and either embed with Ollama on your machine or
search by keyword:

```yaml
embeddings:
  provider: none
```

That does not change what Claude Code, git or pull requests send.

## Back it up

git already backs up your code. It does not back up the database. With Postgres,
[backups are the database's job](../operating/postgres.md#backups), and what follows about copying files does not apply.

**Export the plan** to have a readable copy that you can commit:

```sh
ralph plan export
```

It does not hold [everything](../systems/plan-sharing.md#what-is-shared): import records, webhooks, delivery records,
the branches and commits of milestones, events and the search index stay behind.

**Copy the database** to keep all of it. First stop everything that uses it: any loop, `ralph process` and Claude Code
sessions in the project. Then copy `ralph.db` together with `ralph.db-wal` and `ralph.db-shm` where they exist.

To restore a copy, stop the same programs, remove those files and put the copied ones back. Afterwards, check
[for drifted branches](../systems/pull-requests.md#drift) and, with Jira,
[for cards left behind](../integrations/task-manager.md#reconcile).

To restore from the exported plan, move the database and `ralph.db.store_id` out of the way, check out the branch with
the current plan, and:

```sh
ralph plan rebuild
ralph index --rebuild
```

The copies ralph makes [before an upgrade](../operating/updating.md#database-backups) are not regular backups.

## Remove ralph

**From a project**, stop the loop, `ralph process` and Claude Code, and keep a copy of anything you want first. Then:

1. Delete the `.ralph` directory. This deletes the plan.
2. Delete `.claude/commands/ralph/`.
3. Remove the `ralph` server from `.mcp.json`, the `mcp__ralph` rule from `.claude/settings.json`, and the part of
   `CLAUDE.md` between `<!-- ralph:begin -->` and `<!-- ralph:end -->`.
4. Remove ralph's lines from `.gitignore`.
5. Commit.

A database that `storage.path` puts elsewhere is yours to delete, with its backups.

**From your machine**, delete your global settings, then [the program](../installation.md#uninstalling).

What ralph sent or made elsewhere stays: Jira cards, issue comments, pull requests, and the branches and commits in git.

## When it goes differently

| What happens | Where to go |
|---|---|
| ralph says the checkout used another database | [A different database](../operating/troubleshooting.md#a-different-database). |
| ralph says the database is newer than it supports | [Schema and migration errors](../operating/troubleshooting.md#schema-and-migration-errors). |
