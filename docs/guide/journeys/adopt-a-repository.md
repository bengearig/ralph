---
title: Adopt a repository
order: 6
---

# Adopt a repository

Your recipe app has been going for two years. It has a `CLAUDE.md`, a few design notes in `docs/`, a `TODO.md` of things
to do, and its main branch is called `master`. You want ralph to take over planning without disturbing any of that.

## Look before you write

With [ralph installed](../installation.md) and a clean working tree, preview the setup:

```sh
ralph init --dry-run
```

The table says what would be created and what would be updated. In an existing repository, `ralph init` adds to
`CLAUDE.md`, `.mcp.json`, `.claude/settings.json` and `.gitignore` and keeps what they hold. See
[what it writes](../integrations/claude-code.md#set-up-a-project).

```sh
ralph init
```

## Tell ralph about your branch and remote

ralph assumes your base branch is `main`. Yours is not, so say so, using the repository's name from the first command:

```sh
ralph project show
ralph project repo update <name> --base-branch master
```

Do this before the first loop run.

The loop also fetches the base branch from your remote before it starts, `origin` unless
[`git.remote`](../configuration/git-and-pull-requests.md#remote-and-base-branch) says otherwise. A repository with no
remote needs one, even if it is a bare repository on your own disk, or `--force` on each loop run, which also skips the
dependency check.

## Commit the setup

Keep the loop's transcripts and lock file out of git, then commit:

```sh
printf '/.ralph/runs/\n/.ralph/loop.lock\n' >> .gitignore
git diff
git add .gitignore .mcp.json CLAUDE.md .claude/settings.json .claude/commands/ralph .ralph/config.yaml
git commit -m "Set up ralph"
```

Start `claude`, and [approve the MCP server](../integrations/claude-code.md#approve-the-mcp-server).

## Bring in what you already wrote

In Claude Code:

```
/ralph:import docs TODO.md
```

The agent works through the files one at a time. Design notes become [documents](../systems/knowledge-base.md). A list
of work such as `TODO.md` becomes its own initiative with milestones and tasks:

- finished items come in as `DONE`, and dropped ones as `CANCELLED`;
- blocked items come in as `BLOCKED`;
- an item is `TODO` only if it already has a description and acceptance criteria, and `PROPOSED` otherwise.

**Decide:** where a file contradicts what ralph already holds, the agent shows both and asks. To approve the new
initiative before it is created, say so in your request.

Your files stay as they are. From now on ralph's copy is the one that counts, so consider deleting the old `TODO.md`
rather than keeping two lists.

## Pick up the first piece

```
/ralph:status
/ralph:articulate <initiative ID>
```

Imported tasks that are still `PROPOSED` need their details before the loop will run them. Then carry on as in
[build a feature](build-a-feature.md#let-the-loop-build-it).

## When it goes differently

| What happens | Where to go |
|---|---|
| The repository used the earlier version of ralph | [Migrate its plan](../operating/migrating.md) before you import anything, because the target must hold no plan. |
| A clone already has a plan committed in `.ralph/plan` | [Load it](../systems/plan-sharing.md#a-new-clone) instead of importing. |
| You want the files as documents, unchanged | [Import a file as it is](../systems/knowledge-base.md#import-a-file-as-it-is). |
| `ralph init` or the first run fails | [Troubleshooting](../operating/troubleshooting.md). |
| The product spans more than one repository | [Use several repositories](use-several-repositories.md). |
