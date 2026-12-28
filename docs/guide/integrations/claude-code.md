---
title: Claude Code
order: 1
---

# Claude Code

Claude Code is where you plan with ralph, and what [the loop](../systems/loop.md) runs to work each task. ralph connects
to it through files in your project: an MCP server, a permission rule, a section of `CLAUDE.md` and slash commands.

## Set up a project

In Claude Code, ask the agent to run `ralph init` in your project. In a shell:

```sh
ralph init --dry-run
ralph init
```

`--dry-run` prints what would change and writes nothing. It is safe to run `ralph init` again.

| What it writes | What it is for |
|---|---|
| `.ralph/config.yaml` | The project's [settings](../configuration/README.md), all commented out. |
| `.ralph/ralph.db` | The database that holds your plan, unless [`storage.path`](../configuration/project-and-storage.md) says otherwise. |
| `.gitignore` | Lines that keep the database, loop transcripts and loop lock in `.ralph` out of git. |
| `.mcp.json` | The `ralph` MCP server, started as `ralph mcp`. |
| `.claude/settings.json` | The permission rule `mcp__ralph`, which lets the agent use every tool of that server without asking, including the ones that change your plan. |
| `CLAUDE.md` | A section that tells the agent how to work with the method, between `<!-- ralph:begin -->` and `<!-- ralph:end -->`. |
| `.claude/commands/ralph/` | The slash commands. |

What you already have is kept. Other MCP servers and permissions stay, though the two JSON files are written out again
with ralph's own formatting. Text in `CLAUDE.md` outside the markers is left alone; text between them belongs to ralph.

Commit these files, apart from the database, so that every clone of the repository is set up.

| Flag | Use |
|---|---|
| `--no-harness` | Set up `.ralph` only, and write nothing for Claude Code. |
| `--ralph-command <command>` | What Claude Code runs to start the MCP server. Give an absolute path when `ralph` is not on its `PATH`. An entry that is already there is kept, so remove it first. |
| `--force` | Replace integration files you changed. An existing `.ralph/config.yaml` is kept; to reset it, delete it and run `ralph init`. |

## Approve the MCP server

Start Claude Code in the project:

```sh
claude
```

It asks whether you trust the folder, and whether to use the MCP server named `ralph` that the project declares. Approve
both. Type `/mcp` to check that `ralph` is connected.

A loop session does not ask: Claude Code connects the project's server there unless you have rejected it, and a rejected
server ends the run. To forget that choice, run this in the project, then start `claude` and approve the server:

```sh
claude mcp reset-project-choices
```

[Troubleshooting](../operating/troubleshooting.md#ralphs-tools-are-unavailable) covers the other reasons a session can
miss ralph's tools.

The server only records changes. Webhooks, cards and issue comments are sent by the next
[processing pass](../systems/events-and-processing.md#when-the-work-is-done).

## Slash commands

| Command | What it does |
|---|---|
| `/ralph:receive` | Takes your instructions, or an initiative ID to continue or revise, and plans milestones and tasks. |
| `/ralph:articulate` | Works out the details of the tasks of an initiative, milestone or task, and promotes them to `TODO`. |
| `/ralph:status` | Summarizes progress, of everything or of one initiative. |
| `/ralph:search` | Finds what the plan says about a question. |
| `/ralph:import` | Works files into ralph's [documents](../systems/knowledge-base.md). |
| `/ralph:reconcile` | Explains how a milestone's branch [drifted](../systems/pull-requests.md) and resolves it with your approval. |

You can also ask in your own words; the agent has the same tools either way. The MCP server offers the same workflows as
MCP prompts.

## Updating the files

A newer ralph may ship different integration files. It checks them when `ralph mcp` starts and before commands that
open your project, and `init.update` decides what happens:

- `auto`, the default: ralph brings the files up to date and says how many it updated. A file or entry of its own that
  you removed comes back.
- `manual`: ralph only says they are out of date, and you run `ralph init`.

The check also covers ralph's lines in `.gitignore`. With `auto`, ralph adds the missing ones and says to commit the
file; with `manual`, they count as out of date. The loop will not start on uncommitted changes, so the first loop run
after an upgrade may stop until you commit the changed `.gitignore`. Listing `.gitignore` in `init.ignore` turns this
off.

A project with none of these files, as after `ralph init --no-harness`, is left alone. An update also keeps an MCP server
entry that runs `mcp` under a command of your own, such as an absolute path. `ralph init` without `--ralph-command`
reports such an entry as skipped.

### Files you changed

A slash command file you edited is not overwritten, and neither is a `ralph` MCP server entry you rewrote. ralph
reports them as customized on each check. A command file that an earlier release wrote and you never edited does not
count as changed: ralph updates it like any other out-of-date file. One that differs only in line endings is left as it
is.

- To take ralph's version of one command file, delete it and run `ralph init`.
- To keep your own, list its path in [`init.ignore`](../configuration/receive-import-and-init.md#init). ralph then never
  touches it and stops reporting it.
- `ralph init --force`, which the message suggests, replaces every customized file that `init.ignore` does not list.
  Your changes to those files are lost, so copy any you want first. It keeps your `.ralph/config.yaml`.

`init.ignore` also protects `CLAUDE.md`, `.mcp.json` and `.claude/settings.json`:

```yaml
init:
  update: manual
  ignore:
    - CLAUDE.md
```

## Related

- [Loop and agent settings](../configuration/loop-and-agent.md): the model, permission mode and budget of loop sessions.
- [`ralph init`](../reference/cli/init.md)
